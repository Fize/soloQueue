package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/errand"
)

// reportErrandTool lets the L2 working in an errand session report on that
// errand. The errand id is bound when the session is built, so the model can
// never address another errand.
type reportErrandTool struct {
	store    *errand.Store
	errandID string
	// delivered checks that finished work is committed; tests replace it.
	delivered func(ctx context.Context, path, baseCommit string) error
}

// NewReportErrandTool returns report_errand bound to one errand.
func NewReportErrandTool(store *errand.Store, errandID string) Tool {
	return &reportErrandTool{store: store, errandID: errandID, delivered: errand.CheckDelivered}
}

func (reportErrandTool) Name() string { return "report_errand" }

func (reportErrandTool) Description() string {
	return "Report on the errand this session works on. " +
		"progress: record what you achieved after a meaningful step. " +
		"done: the work is finished and committed on the errand branch; rejected while changes are uncommitted or nothing was committed. " +
		"blocked: you need information or a decision you cannot get yourself; ask one precise question, then stop working."
}

func (reportErrandTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {"type": "string", "enum": ["progress", "done", "blocked"]},
    "summary": {"type": "string", "description": "progress / done: what was achieved. blocked: the question to answer, with the options you see."}
  },
  "required": ["action", "summary"]
}`)
}

type reportErrandArgs struct {
	Action  string `json:"action"`
	Summary string `json:"summary"`
}

const maxReportBytes = 16 << 10

func (t *reportErrandTool) Execute(ctx context.Context, raw string) (string, error) {
	if err := ctxErrOrNil(ctx); err != nil {
		return "", err
	}
	var a reportErrandArgs
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
	}
	summary := strings.TrimSpace(a.Summary)
	if summary == "" {
		return "", fmt.Errorf("%w: summary is required", ErrInvalidArgs)
	}
	if len(summary) > maxReportBytes {
		return "", fmt.Errorf("%w: summary must be at most %d bytes", ErrInvalidArgs, maxReportBytes)
	}
	e, err := t.store.Get(ctx, t.errandID)
	if err != nil {
		return "", err
	}
	var msg string
	switch strings.ToLower(strings.TrimSpace(a.Action)) {
	case "progress":
		if e.Status.Terminal() {
			return "", fmt.Errorf("%w: the errand is already %s", ErrInvalidArgs, e.Status)
		}
		_, err = t.store.AppendEvent(ctx, e.ID, errand.ActorAgent, errand.EventProgress, summary, "")
		msg = "Progress recorded."
	case "done":
		if err = t.requireDoing(e); err != nil {
			break
		}
		if e.WorktreePath != "" {
			if derr := t.delivered(ctx, e.WorktreePath, e.BaseCommit); derr != nil {
				// Recorded so the timeline shows it and the Runner's stall
				// guard does not count the turn as progress.
				_, _ = t.store.AppendEvent(ctx, e.ID, errand.ActorAgent, errand.EventGit, errand.DoneRejectedPrefix+derr.Error(), "")
				return "", fmt.Errorf("%w: not accepted: %v", ErrInvalidArgs, derr)
			}
		}
		if _, err = t.store.AppendEvent(ctx, e.ID, errand.ActorAgent, errand.EventProgress, summary, ""); err != nil {
			break
		}
		_, err = t.store.Transition(ctx, e.ID, errand.StatusDone, errand.ActorAgent, "reported done")
		msg = fmt.Sprintf("The errand is done. The work stays on branch %s for the user to review and merge. Stop working now.", e.Branch)
	case "blocked":
		if err = t.requireDoing(e); err != nil {
			break
		}
		if _, err = t.store.AppendEvent(ctx, e.ID, errand.ActorAgent, errand.EventQuestion, summary, ""); err != nil {
			break
		}
		_, err = t.store.Transition(ctx, e.ID, errand.StatusBlocked, errand.ActorAgent, "waiting for an answer")
		msg = "The question was recorded and the errand is blocked. Stop working now; the answer will arrive as a new message."
	default:
		return "", fmt.Errorf("%w: unknown action %q", ErrInvalidArgs, a.Action)
	}
	if err != nil {
		if errors.Is(err, errand.ErrInvalid) || errors.Is(err, errand.ErrTransition) {
			return "", fmt.Errorf("%w: %v", ErrInvalidArgs, err)
		}
		return "", err
	}
	return msg, nil
}

// requireDoing explains why done/blocked cannot apply outside automatic work,
// for example while the user has taken over the session.
func (t *reportErrandTool) requireDoing(e *errand.Errand) error {
	if e.Status == errand.StatusDoing {
		return nil
	}
	return fmt.Errorf("%w: the errand is %s, not doing; only the user changes its status now", errand.ErrTransition, e.Status)
}
