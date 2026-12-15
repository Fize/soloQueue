package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/errand"
)

// dispatchErrandsTool is the Dispatcher's only way to act on errands. It is
// registered on the headless Dispatcher session alone, bound to one pass, and
// records every change as a Dispatcher action. The store's transition table
// limits it to inbox and blocked errands.
type dispatchErrandsTool struct {
	store *errand.Store
	dir   *errand.Directory
	runID string
}

// NewDispatchErrandsTool returns dispatch_errands for one Dispatcher pass.
func NewDispatchErrandsTool(store *errand.Store, dir *errand.Directory, runID string) Tool {
	return &dispatchErrandsTool{store: store, dir: dir, runID: runID}
}

func (dispatchErrandsTool) Name() string { return "dispatch_errands" }

func (dispatchErrandsTool) Description() string {
	return "Decide errands as the dispatcher. " +
		"get: an errand with its full history. " +
		"triage: assign an inbox errand to a project and team and queue it. " +
		"split: replace an inbox errand by several independent parts, which are triaged later. " +
		"answer: answer the question of a blocked errand so its agent continues. " +
		"escalate: hand an inbox or blocked errand to the user with one clear question."
}

func (dispatchErrandsTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {"type": "string", "enum": ["get", "triage", "split", "answer", "escalate"]},
    "id": {"type": "string", "description": "Errand id."},
    "project": {"type": "string", "description": "triage: project id or exact name."},
    "team": {"type": "string", "description": "triage: team name."},
    "parts": {
      "type": "array",
      "description": "split: 2 to 8 independent parts.",
      "items": {
        "type": "object",
        "properties": {"title": {"type": "string"}, "notes": {"type": "string"}},
        "required": ["title"]
      }
    },
    "text": {"type": "string", "description": "answer: the answer. escalate: the question for the user."}
  },
  "required": ["action", "id"]
}`)
}

type dispatchErrandsArgs struct {
	Action  string `json:"action"`
	ID      string `json:"id"`
	Project string `json:"project"`
	Team    string `json:"team"`
	Parts   []struct {
		Title string `json:"title"`
		Notes string `json:"notes"`
	} `json:"parts"`
	Text string `json:"text"`
}

const maxSplitParts = 8

func (t *dispatchErrandsTool) Execute(ctx context.Context, raw string) (string, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return "", err
	}
	var a dispatchErrandsArgs
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	a.ID = strings.TrimSpace(a.ID)
	if a.ID == "" {
		return "", fmt.Errorf("%w: id is required", ErrInvalidArgs)
	}
	e, err := t.store.Get(ctx, a.ID)
	if err != nil {
		return "", t.invalid(err)
	}
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "get":
		return t.get(ctx, e)
	case "triage":
		return t.triage(ctx, e, a.Project, a.Team)
	case "split":
		return t.split(ctx, e, a)
	case "answer":
		if _, err := t.store.Answer(ctx, e.ID, errand.ActorDispatcher, a.Text, t.runID); err != nil {
			return "", t.invalid(err)
		}
		return "Answered; the agent continues with your answer.", nil
	case "escalate":
		if _, err := t.store.Escalate(ctx, e.ID, errand.ActorDispatcher, a.Text, t.runID); err != nil {
			return "", t.invalid(err)
		}
		return "Escalated; the user has been asked.", nil
	default:
		return "", fmt.Errorf("%w: unknown action %q", ErrInvalidArgs, a.Action)
	}
}

func (t *dispatchErrandsTool) get(ctx context.Context, e *errand.Errand) (string, error) {
	events, err := t.store.ListEvents(ctx, e.ID, 0)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(map[string]any{"errand": e, "events": events})
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (t *dispatchErrandsTool) triage(ctx context.Context, e *errand.Errand, projectRef, teamRef string) (string, error) {
	if e.Status != errand.StatusInbox {
		return "", fmt.Errorf("%w: only inbox errands are triaged (it is %s)", ErrInvalidArgs, e.Status)
	}
	project, err := t.dir.Project(ctx, projectRef)
	if err != nil {
		return "", t.invalid(err)
	}
	team, err := t.dir.Team(ctx, teamRef)
	if err != nil {
		return "", t.invalid(err)
	}
	if _, err := t.store.Update(ctx, e.ID, errand.UpdateInput{ProjectID: &project.ID, TargetTeam: &team}, errand.ActorDispatcher); err != nil {
		return "", t.invalid(err)
	}
	if _, err := t.store.Transition(ctx, e.ID, errand.StatusTodo, errand.ActorDispatcher, fmt.Sprintf("triaged to %s / %s", project.Name, team)); err != nil {
		return "", t.invalid(err)
	}
	return fmt.Sprintf("Queued for team %s in project %s.", team, project.Name), nil
}

func (t *dispatchErrandsTool) split(ctx context.Context, e *errand.Errand, a dispatchErrandsArgs) (string, error) {
	if e.Status != errand.StatusInbox {
		return "", fmt.Errorf("%w: only inbox errands are split (it is %s)", ErrInvalidArgs, e.Status)
	}
	// One level only: a model that keeps splitting the parts would grow
	// the list without bound.
	if e.ParentID != "" {
		return "", fmt.Errorf("%w: this errand is already a part of a split; triage or escalate it", ErrInvalidArgs)
	}
	if len(a.Parts) < 2 || len(a.Parts) > maxSplitParts {
		return "", fmt.Errorf("%w: split needs 2 to %d parts", ErrInvalidArgs, maxSplitParts)
	}
	for _, p := range a.Parts {
		if strings.TrimSpace(p.Title) == "" {
			return "", fmt.Errorf("%w: every part needs a title", ErrInvalidArgs)
		}
	}
	titles := make([]string, 0, len(a.Parts))
	for _, p := range a.Parts {
		notes := strings.TrimSpace(p.Notes)
		if e.Notes != "" {
			notes = strings.TrimSpace(notes + "\n\nPart of \"" + e.Title + "\":\n" + e.Notes)
		}
		child, err := t.store.Create(ctx, errand.CreateInput{
			Title:      strings.TrimSpace(p.Title),
			Notes:      notes,
			Priority:   e.Priority,
			DueAt:      e.DueAt,
			ProjectID:  e.ProjectID,
			TargetTeam: e.TargetTeam,
			ParentID:   e.ID,
			Origin:     errand.OriginAgent,
		})
		if err != nil {
			return "", t.invalid(err)
		}
		titles = append(titles, child.Title)
	}
	note := "split into " + strings.Join(titles, "; ")
	if _, err := t.store.Transition(ctx, e.ID, errand.StatusCancelled, errand.ActorDispatcher, note); err != nil {
		return "", t.invalid(err)
	}
	return fmt.Sprintf("Split into %d errands in the inbox; triage them next.", len(titles)), nil
}

// invalid turns a store rejection into an error the model can act on.
func (t *dispatchErrandsTool) invalid(err error) error {
	if errors.Is(err, errand.ErrInvalid) || errors.Is(err, errand.ErrTransition) || errors.Is(err, errand.ErrNotFound) {
		return fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	return err
}
