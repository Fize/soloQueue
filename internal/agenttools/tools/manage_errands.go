package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/errand"
)

// ErrandSettings reads and writes errand working hours. It is satisfied by
// the config service; the tools package cannot import config directly.
type ErrandSettings interface {
	ErrandWorkHours() (enabled bool, hours, days []string)
	// SetErrandWorkHours replaces the non-nil lists after validation.
	SetErrandWorkHours(hours, days *[]string) error
}

// manageErrandsTool lets the interactive L1 manage errands on the user's
// behalf. It is registered only for the interactive L1 session; every change
// it makes is recorded as a user action.
type manageErrandsTool struct {
	store    *errand.Store
	dir      *errand.Directory
	settings ErrandSettings
}

// NewManageErrandsTool returns the manage_errands tool, or nil when the
// errand store is not configured.
func NewManageErrandsTool(cfg Config) Tool {
	if cfg.ErrandStore == nil {
		return nil
	}
	return &manageErrandsTool{store: cfg.ErrandStore, dir: cfg.ErrandDirectory, settings: cfg.ErrandSettings}
}

func (manageErrandsTool) Name() string { return "manage_errands" }

func (manageErrandsTool) Description() string {
	return "Manage errands: work the user hands to agents to finish autonomously, each in its own project worktree. " +
		"Use it when the user asks to record, assign, pause, resume, finish, cancel or comment on an errand, or to change errand working hours. " +
		"New errands start in inbox; an errand needs a project and a team before it can move to todo. " +
		"Statuses: inbox, todo, doing, blocked, waiting_user, takeover, paused, done, cancelled. " +
		"Commenting on a waiting_user errand counts as the user's reply."
}

func (manageErrandsTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["add", "list", "get", "update", "set_status", "comment", "get_work_hours", "set_work_hours"],
      "description": "add: create an errand. list: list errands. get: one errand with recent events. update: change title/notes/priority/due/project/team. set_status: change status. comment: add a user comment (replies to waiting_user). get_work_hours / set_work_hours: read or change when errands may run."
    },
    "id": {"type": "string", "description": "Errand id (get, update, set_status, comment)."},
    "title": {"type": "string", "description": "Short title (add, update)."},
    "notes": {"type": "string", "description": "Details, acceptance criteria and context (add, update)."},
    "priority": {"type": "integer", "description": "Higher runs first; default 0 (add, update)."},
    "due": {"type": "string", "description": "Due date as YYYY-MM-DD or RFC3339; 'none' clears it (add, update)."},
    "project": {"type": "string", "description": "Project id or exact name (add, update)."},
    "team": {"type": "string", "description": "Team that executes the errand (add, update)."},
    "status": {"type": "string", "description": "set_status: target status (split is set by the dispatcher only; cancelling a split errand cancels its open parts). list: optional filter.",
      "enum": ["inbox", "todo", "doing", "blocked", "waiting_user", "takeover", "paused", "split", "done", "cancelled"]},
    "note": {"type": "string", "description": "Reason recorded with a status change (set_status)."},
    "comment": {"type": "string", "description": "Comment text (comment)."},
    "work_hours": {"type": "array", "items": {"type": "string"}, "description": "set_work_hours: windows like \"09:00-18:00\"; empty means all day."},
    "work_days": {"type": "array", "items": {"type": "string"}, "description": "set_work_hours: days mon..sun; empty means every day."}
  },
  "required": ["action"]
}`)
}

type manageErrandsArgs struct {
	Action    string    `json:"action"`
	ID        string    `json:"id"`
	Title     *string   `json:"title"`
	Notes     *string   `json:"notes"`
	Priority  *int      `json:"priority"`
	Due       *string   `json:"due"`
	Project   *string   `json:"project"`
	Team      *string   `json:"team"`
	Status    string    `json:"status"`
	Note      string    `json:"note"`
	Comment   string    `json:"comment"`
	WorkHours *[]string `json:"work_hours"`
	WorkDays  *[]string `json:"work_days"`
}

// errandSummary is the compact form returned to the model.
type errandSummary struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Priority   int    `json:"priority,omitempty"`
	Due        string `json:"due,omitempty"`
	Project    string `json:"project,omitempty"`
	Team       string `json:"team,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	Notes      string `json:"notes,omitempty"`
	Source     string `json:"source,omitempty"`
	UpdatedAt  string `json:"updated_at"`
	NeedsInput bool   `json:"needs_user_input,omitempty"`
}

func summarizeErrand(e *errand.Errand, withNotes bool) errandSummary {
	s := errandSummary{
		ID: e.ID, Title: e.Title, Status: string(e.Status), Priority: e.Priority,
		Project: e.ProjectID, Team: e.TargetTeam, SessionID: e.SessionID,
		UpdatedAt:  e.UpdatedAt.Local().Format(time.DateTime),
		NeedsInput: e.Status == errand.StatusWaitingUser,
	}
	if e.Source != "local" {
		s.Source = e.Source
	}
	if e.DueAt != nil {
		s.Due = e.DueAt.Local().Format(time.DateOnly)
	}
	if withNotes {
		s.Notes = e.Notes
	}
	return s
}

func (t *manageErrandsTool) Execute(ctx context.Context, raw string) (string, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return "", err
	}
	var a manageErrandsArgs
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	var (
		result any
		err    error
	)
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "add":
		result, err = t.add(ctx, a)
	case "list":
		result, err = t.list(ctx, a)
	case "get":
		result, err = t.get(ctx, a)
	case "update":
		result, err = t.update(ctx, a)
	case "set_status":
		result, err = t.setStatus(ctx, a)
	case "comment":
		result, err = t.comment(ctx, a)
	case "get_work_hours":
		result, err = t.workHours()
	case "set_work_hours":
		result, err = t.setWorkHours(a)
	default:
		return "", fmt.Errorf("%w: unknown action %q", ErrInvalidArgs, a.Action)
	}
	if err != nil {
		if errors.Is(err, errand.ErrInvalid) || errors.Is(err, errand.ErrTransition) || errors.Is(err, errand.ErrNotFound) {
			return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
		}
		return "", err
	}
	b, _ := json.Marshal(result)
	return string(b), nil
}

func parseDue(text string) (*time.Time, error) {
	text = strings.TrimSpace(text)
	if text == "" || strings.EqualFold(text, "none") {
		return nil, nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, text, time.Local); err == nil {
		// A date means the end of that day.
		end := t.Add(24*time.Hour - time.Second)
		return &end, nil
	}
	if t, err := time.Parse(time.RFC3339, text); err == nil {
		return &t, nil
	}
	return nil, fmt.Errorf("%w: due %q must be YYYY-MM-DD or RFC3339", errand.ErrInvalid, text)
}

func (t *manageErrandsTool) resolveProject(ctx context.Context, ref string) (string, error) {
	if strings.TrimSpace(ref) == "" {
		return "", nil
	}
	p, err := t.dir.Project(ctx, ref)
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

func (t *manageErrandsTool) resolveTeam(ctx context.Context, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", nil
	}
	return t.dir.Team(ctx, name)
}

func (t *manageErrandsTool) add(ctx context.Context, a manageErrandsArgs) (any, error) {
	in := errand.CreateInput{Origin: errand.OriginUser, Source: "chat"}
	if a.Title != nil {
		in.Title = *a.Title
	}
	if a.Notes != nil {
		in.Notes = *a.Notes
	}
	if a.Priority != nil {
		in.Priority = *a.Priority
	}
	if a.Due != nil {
		due, err := parseDue(*a.Due)
		if err != nil {
			return nil, err
		}
		in.DueAt = due
	}
	var err error
	if a.Project != nil {
		if in.ProjectID, err = t.resolveProject(ctx, *a.Project); err != nil {
			return nil, err
		}
	}
	if a.Team != nil {
		if in.TargetTeam, err = t.resolveTeam(ctx, *a.Team); err != nil {
			return nil, err
		}
	}
	e, err := t.store.Create(ctx, in)
	if err != nil {
		return nil, err
	}
	return summarizeErrand(e, false), nil
}

func (t *manageErrandsTool) list(ctx context.Context, a manageErrandsArgs) (any, error) {
	var f errand.ListFilter
	if a.Status != "" {
		f.Statuses = []errand.Status{errand.Status(a.Status)}
	} else {
		// Finished work is noise unless asked for.
		for _, st := range errand.AllStatuses {
			if !st.Terminal() {
				f.Statuses = append(f.Statuses, st)
			}
		}
	}
	f.Limit = 100
	items, err := t.store.List(ctx, f)
	if err != nil {
		return nil, err
	}
	out := make([]errandSummary, 0, len(items))
	for i := range items {
		out = append(out, summarizeErrand(&items[i], false))
	}
	return map[string]any{"errands": out}, nil
}

func (t *manageErrandsTool) get(ctx context.Context, a manageErrandsArgs) (any, error) {
	if a.ID == "" {
		return nil, fmt.Errorf("%w: id is required", errand.ErrInvalid)
	}
	e, err := t.store.Get(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	events, err := t.store.ListEvents(ctx, a.ID, 20)
	if err != nil {
		return nil, err
	}
	type eventLine struct {
		At    string `json:"at"`
		Actor string `json:"actor"`
		Kind  string `json:"kind"`
		Body  string `json:"body"`
	}
	lines := make([]eventLine, 0, len(events))
	for _, ev := range events {
		lines = append(lines, eventLine{At: ev.At.Local().Format(time.DateTime), Actor: string(ev.Actor), Kind: ev.Kind, Body: ev.Body})
	}
	out := map[string]any{"errand": summarizeErrand(e, true), "events": lines}
	if parts, err := t.store.Parts(ctx, e.ID); err == nil && len(parts) > 0 {
		summaries := make([]any, 0, len(parts))
		for i := range parts {
			summaries = append(summaries, summarizeErrand(&parts[i], false))
		}
		out["parts"] = summaries
	}
	return out, nil
}

func (t *manageErrandsTool) update(ctx context.Context, a manageErrandsArgs) (any, error) {
	if a.ID == "" {
		return nil, fmt.Errorf("%w: id is required", errand.ErrInvalid)
	}
	in := errand.UpdateInput{Title: a.Title, Notes: a.Notes, Priority: a.Priority}
	if a.Due != nil {
		due, err := parseDue(*a.Due)
		if err != nil {
			return nil, err
		}
		in.DueAt = &due
	}
	if a.Project != nil {
		id, err := t.resolveProject(ctx, *a.Project)
		if err != nil {
			return nil, err
		}
		in.ProjectID = &id
	}
	if a.Team != nil {
		team, err := t.resolveTeam(ctx, *a.Team)
		if err != nil {
			return nil, err
		}
		in.TargetTeam = &team
	}
	e, err := t.store.Update(ctx, a.ID, in, errand.ActorUser)
	if err != nil {
		return nil, err
	}
	return summarizeErrand(e, false), nil
}

func (t *manageErrandsTool) setStatus(ctx context.Context, a manageErrandsArgs) (any, error) {
	if a.ID == "" || a.Status == "" {
		return nil, fmt.Errorf("%w: id and status are required", errand.ErrInvalid)
	}
	e, err := t.store.Transition(ctx, a.ID, errand.Status(a.Status), errand.ActorUser, a.Note)
	if err != nil {
		return nil, err
	}
	return summarizeErrand(e, false), nil
}

func (t *manageErrandsTool) comment(ctx context.Context, a manageErrandsArgs) (any, error) {
	if a.ID == "" {
		return nil, fmt.Errorf("%w: id is required", errand.ErrInvalid)
	}
	e, err := t.store.Comment(ctx, a.ID, errand.ActorUser, a.Comment)
	if err != nil {
		return nil, err
	}
	return summarizeErrand(e, false), nil
}

type workHoursResult struct {
	Enabled   bool     `json:"enabled"`
	WorkHours []string `json:"work_hours"`
	WorkDays  []string `json:"work_days"`
}

func (t *manageErrandsTool) workHours() (any, error) {
	if t.settings == nil {
		return nil, errors.New("errand settings are not available")
	}
	enabled, hours, days := t.settings.ErrandWorkHours()
	return workHoursResult{Enabled: enabled, WorkHours: hours, WorkDays: days}, nil
}

func (t *manageErrandsTool) setWorkHours(a manageErrandsArgs) (any, error) {
	if t.settings == nil {
		return nil, errors.New("errand settings are not available")
	}
	if a.WorkHours == nil && a.WorkDays == nil {
		return nil, fmt.Errorf("%w: give work_hours, work_days or both", errand.ErrInvalid)
	}
	if err := t.settings.SetErrandWorkHours(a.WorkHours, a.WorkDays); err != nil {
		return nil, fmt.Errorf("%w: %v", errand.ErrInvalid, err)
	}
	return t.workHours()
}
