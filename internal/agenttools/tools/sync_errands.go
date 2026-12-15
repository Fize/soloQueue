package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/errand"
)

// syncErrandsTool imports todos from an external list into the errand inbox.
// It is registered only on scheduled-task sessions. It never changes an
// errand's execution status beyond closing unstarted errands whose todo was
// completed or removed at the source, and it only sees errands of the source
// it is called for.
type syncErrandsTool struct {
	store *errand.Store
}

// NewSyncErrandsTool returns sync_errands, or nil without an errand store.
func NewSyncErrandsTool(store *errand.Store) Tool {
	if store == nil {
		return nil
	}
	return &syncErrandsTool{store: store}
}

func (syncErrandsTool) Name() string { return "sync_errands" }

func (syncErrandsTool) Description() string {
	return "Sync todos from an external list (read with a skill, MCP server or any other tool) into the errand inbox. " +
		"Name the source with a short fixed slug such as \"google_tasks\" and use the same one on every run. " +
		"upsert: write the todos you read, keyed by their id at the source; repeating it never duplicates errands. " +
		"reconcile: after reading the complete list, pass every id the source still has; errands whose todo disappeared are closed if they have not started. Only reconcile when the read was complete and successful. " +
		"list: the errands already synced from this source."
}

func (syncErrandsTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {"type": "string", "enum": ["upsert", "reconcile", "list"]},
    "source": {"type": "string", "description": "Fixed slug of the external list, e.g. google_tasks. Lowercase letters, digits, '.', '_' or '-'."},
    "items": {
      "type": "array",
      "description": "upsert: the todos, at most 200 per call.",
      "items": {
        "type": "object",
        "properties": {
          "id": {"type": "string", "description": "The todo's stable id at the source."},
          "title": {"type": "string"},
          "notes": {"type": "string"},
          "url": {"type": "string", "description": "Link to the todo at the source."},
          "due": {"type": "string", "description": "YYYY-MM-DD or RFC3339."},
          "completed": {"type": "boolean", "description": "The todo is done at the source."}
        },
        "required": ["id", "title"]
      }
    },
    "seen_ids": {"type": "array", "items": {"type": "string"}, "description": "reconcile: every id the source still has."}
  },
  "required": ["action", "source"]
}`)
}

type syncItemArgs struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Notes     string `json:"notes"`
	URL       string `json:"url"`
	Due       string `json:"due"`
	Completed bool   `json:"completed"`
}

type syncErrandsArgs struct {
	Action  string         `json:"action"`
	Source  string         `json:"source"`
	Items   []syncItemArgs `json:"items"`
	SeenIDs []string       `json:"seen_ids"`
}

const maxSyncItems = 200

func (t *syncErrandsTool) Execute(ctx context.Context, raw string) (string, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return "", err
	}
	var a syncErrandsArgs
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	a.Source = strings.TrimSpace(a.Source)
	if err := errand.ValidateSource(a.Source); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	const runID = ""
	var result any
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "upsert":
		if len(a.Items) == 0 || len(a.Items) > maxSyncItems {
			return "", fmt.Errorf("%w: upsert needs 1 to %d items", ErrInvalidArgs, maxSyncItems)
		}
		counts := map[errand.SyncOutcome]int{}
		var failed []string
		for _, it := range a.Items {
			due, err := parseDue(it.Due)
			if err == nil {
				_, outcome, uerr := t.store.Upsert(ctx, a.Source, errand.SyncItem{
					ExternalID: it.ID, Title: it.Title, Notes: it.Notes, URL: it.URL, DueAt: due, Completed: it.Completed,
				}, runID)
				err = uerr
				counts[outcome]++
			}
			if err != nil {
				if !errors.Is(err, errand.ErrInvalid) && !errors.Is(err, errand.ErrTransition) {
					return "", err
				}
				failed = append(failed, fmt.Sprintf("%s: %v", it.ID, err))
			}
		}
		result = map[string]any{
			"created": counts[errand.SyncCreated], "updated": counts[errand.SyncUpdated],
			"unchanged": counts[errand.SyncUnchanged], "skipped_completed": counts[errand.SyncSkipped],
			"failed": failed,
		}
	case "reconcile":
		gone, err := t.store.Reconcile(ctx, a.Source, a.SeenIDs, runID)
		if err != nil {
			if errors.Is(err, errand.ErrInvalid) {
				return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
			}
			return "", err
		}
		closed := []string{}
		for _, e := range gone {
			closed = append(closed, fmt.Sprintf("%s (%s, now %s)", e.Title, e.ExternalID, e.Status))
		}
		result = map[string]any{"removed": closed}
	case "list":
		all, err := t.store.List(ctx, errand.ListFilter{Source: a.Source})
		if err != nil {
			return "", err
		}
		out := make([]map[string]string, 0, len(all))
		for _, e := range all {
			out = append(out, map[string]string{"id": e.ExternalID, "title": e.Title, "status": string(e.Status), "source_state": e.SourceState})
		}
		result = map[string]any{"errands": out}
	default:
		return "", fmt.Errorf("%w: unknown action %q", ErrInvalidArgs, a.Action)
	}
	b, err := json.Marshal(result)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
