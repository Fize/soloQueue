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
		"triage: break an inbox errand down and queue it: with no parts the errand is queued as one piece of work for the project and team; " +
		"with 2 to 8 parts it is split into that many queued errands, written all at once, and itself only tracks them. " +
		"Repeating a triage of an errand that is already split changes nothing and returns its parts. " +
		"answer: answer the question of a blocked errand so its agent continues. " +
		"escalate: hand an inbox or blocked errand to the user with one clear question."
}

func (dispatchErrandsTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {"type": "string", "enum": ["get", "triage", "answer", "escalate"]},
    "id": {"type": "string", "description": "Errand id."},
    "project": {"type": "string", "description": "triage: project id or exact name; the default for every part."},
    "team": {"type": "string", "description": "triage: team name; the default for every part."},
    "parts": {
      "type": "array",
      "description": "triage: 2 to 8 independent pieces of work, each done in its own worktree and session at the same time as the others. Leave out for work that is one piece, however many steps it has.",
      "items": {
        "type": "object",
        "properties": {
          "title": {"type": "string", "description": "What this part delivers; distinct from the other parts."},
          "notes": {"type": "string", "description": "What exactly to do and when it is finished."},
          "project": {"type": "string", "description": "Only when this part belongs to another project."},
          "team": {"type": "string", "description": "Only when another team should do this part."}
        },
        "required": ["title", "notes"]
      }
    },
    "text": {"type": "string", "description": "answer: the answer. escalate: the question for the user."}
  },
  "required": ["action", "id"]
}`)
}

type dispatchPart struct {
	Title   string `json:"title"`
	Notes   string `json:"notes"`
	Project string `json:"project"`
	Team    string `json:"team"`
}

type dispatchErrandsArgs struct {
	Action  string         `json:"action"`
	ID      string         `json:"id"`
	Project string         `json:"project"`
	Team    string         `json:"team"`
	Parts   []dispatchPart `json:"parts"`
	Text    string         `json:"text"`
}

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
	// "split" is the name earlier passes used for a triage with parts.
	case "triage", "split":
		return t.triage(ctx, e, a)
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

func (t *dispatchErrandsTool) triage(ctx context.Context, e *errand.Errand, a dispatchErrandsArgs) (string, error) {
	// A repeated call, for example after a pass was retried, reports the
	// split that already happened instead of failing or splitting again.
	if parts, err := t.store.Parts(ctx, e.ID); err != nil {
		return "", err
	} else if len(parts) > 0 && e.ParentID == "" && e.Status != errand.StatusInbox {
		return splitSummary("Already split; nothing changed", parts), nil
	}
	if e.Status != errand.StatusInbox {
		return "", fmt.Errorf("%w: only inbox errands are triaged (it is %s)", ErrInvalidArgs, e.Status)
	}
	project, err := t.dir.Project(ctx, a.Project)
	if err != nil {
		return "", t.invalid(err)
	}
	team, err := t.dir.Team(ctx, a.Team)
	if err != nil {
		return "", t.invalid(err)
	}
	switch len(a.Parts) {
	case 0:
	case 1:
		return "", fmt.Errorf("%w: one part is the errand itself; leave parts out to queue it as it is", ErrInvalidArgs)
	default:
		return t.decompose(ctx, e, project.ID, team, a.Parts)
	}
	if _, err := t.store.Update(ctx, e.ID, errand.UpdateInput{ProjectID: &project.ID, TargetTeam: &team}, errand.ActorDispatcher); err != nil {
		return "", t.invalid(err)
	}
	if _, err := t.store.Transition(ctx, e.ID, errand.StatusTodo, errand.ActorDispatcher, fmt.Sprintf("triaged to %s / %s", project.Name, team)); err != nil {
		return "", t.invalid(err)
	}
	return fmt.Sprintf("Queued for team %s in project %s.", team, project.Name), nil
}

func (t *dispatchErrandsTool) decompose(ctx context.Context, e *errand.Errand, projectID, team string, in []dispatchPart) (string, error) {
	if e.ParentID != "" {
		// One level only: a model that keeps splitting the parts would grow
		// the list without bound.
		return "", fmt.Errorf("%w: this errand is already a part of a split; queue it without parts or escalate it", ErrInvalidArgs)
	}
	if len(in) > errand.MaxParts {
		return "", fmt.Errorf("%w: split into at most %d parts", ErrInvalidArgs, errand.MaxParts)
	}
	parts := make([]errand.Part, len(in))
	for i, p := range in {
		if strings.TrimSpace(p.Title) == "" {
			return "", fmt.Errorf("%w: every part needs a title", ErrInvalidArgs)
		}
		parts[i] = errand.Part{Title: p.Title, Notes: p.Notes}
		if strings.TrimSpace(p.Project) != "" {
			pp, err := t.dir.Project(ctx, p.Project)
			if err != nil {
				return "", t.invalid(fmt.Errorf("part %q: %w", p.Title, err))
			}
			parts[i].ProjectID = pp.ID
		}
		if strings.TrimSpace(p.Team) != "" {
			tt, err := t.dir.Team(ctx, p.Team)
			if err != nil {
				return "", t.invalid(fmt.Errorf("part %q: %w", p.Title, err))
			}
			parts[i].TargetTeam = tt
		}
	}
	_, written, created, err := t.store.Decompose(ctx, e.ID, errand.DecomposeInput{
		ProjectID: projectID, TargetTeam: team, Parts: parts, RunID: t.runID,
	})
	if err != nil {
		return "", t.invalid(err)
	}
	if !created {
		return splitSummary("Already split; nothing changed", written), nil
	}
	return splitSummary(fmt.Sprintf("Split into %d queued errands", len(written)), written), nil
}

func splitSummary(head string, parts []errand.Errand) string {
	var b strings.Builder
	b.WriteString(head)
	b.WriteString(":\n")
	for _, p := range parts {
		fmt.Fprintf(&b, "- %s (id %s, %s, team %s)\n", p.Title, p.ID, p.Status, p.TargetTeam)
	}
	return strings.TrimRight(b.String(), "\n")
}

// invalid turns a store rejection into an error the model can act on.
func (t *dispatchErrandsTool) invalid(err error) error {
	if errors.Is(err, errand.ErrInvalid) || errors.Is(err, errand.ErrTransition) || errors.Is(err, errand.ErrNotFound) {
		return fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	return err
}
