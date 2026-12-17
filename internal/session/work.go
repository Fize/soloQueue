package session

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/dispatch"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/slashcmd"
)

// runInfo describes a live top-level turn for /cancel listings.
type runInfo struct {
	owner     string
	requestID string
	preview   string
	startedAt time.Time
}

const runPreviewRunes = 40

// RunOwner identifies who started a request: the channel route for channel
// messages (the same key channel adapters pass to CancelRunOwned), otherwise
// the Web client owner carried in telemetry metadata.
func RunOwner(ctx context.Context) string {
	if _, ok := channel.ChatMetaFromContext(ctx); ok {
		return ChannelRequestOwner(ctx)
	}
	return telemetry.MetadataFromContext(ctx).OwnerID
}

// describeActiveRun attaches listing metadata to a registered turn.
func (s *Session) describeActiveRun(ctx context.Context, runID, prompt string) {
	info := runInfo{
		owner:     RunOwner(ctx),
		requestID: telemetry.MetadataFromContext(ctx).RequestID,
		preview:   previewText(prompt),
		startedAt: time.Now(),
	}
	s.cancelMu.Lock()
	defer s.cancelMu.Unlock()
	if turn, ok := s.activeCancels[runID]; ok {
		turn.info = info
		s.activeCancels[runID] = turn
	}
}

func previewText(prompt string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) <= runPreviewRunes {
		return line
	}
	return string([]rune(line)[:runPreviewRunes]) + "…"
}

// Work lists the live turns that owns accepts, each followed depth-first by
// its running delegations. Turns that owns rejects are only counted.
func (s *Session) Work(owns func(runID, owner string) bool) slashcmd.Work {
	type turn struct {
		runID string
		info  runInfo
	}
	s.cancelMu.Lock()
	turns := make([]turn, 0, len(s.activeCancels))
	for id, t := range s.activeCancels {
		turns = append(turns, turn{runID: id, info: t.info})
	}
	s.cancelMu.Unlock()
	sort.Slice(turns, func(i, j int) bool {
		if !turns[i].info.startedAt.Equal(turns[j].info.startedAt) {
			return turns[i].info.startedAt.Before(turns[j].info.startedAt)
		}
		return turns[i].runID < turns[j].runID
	})

	var running []dispatch.Record
	if s.dispatchManager != nil {
		for _, rec := range s.dispatchManager.List() {
			if rec.Status == dispatch.StatusRunning {
				running = append(running, rec)
			}
		}
	}
	children := make(map[string][]dispatch.Record)
	var roots []dispatch.Record
	for _, rec := range running {
		if rec.ParentID == "" {
			roots = append(roots, rec)
		} else {
			children[rec.ParentID] = append(children[rec.ParentID], rec)
		}
	}

	var out slashcmd.Work
	var walk func(rec dispatch.Record, depth int)
	walk = func(rec dispatch.Record, depth int) {
		kind := slashcmd.WorkDelegate
		if rec.Kind == dispatch.KindPeerHelp {
			kind = slashcmd.WorkPeerHelp
		}
		out.Items = append(out.Items, slashcmd.WorkItem{
			Kind: kind, ID: rec.ID, RequestID: rec.RequestID, Depth: depth,
			Executor: rec.Executor, TaskName: rec.TaskName, StartedAt: rec.CreatedAt,
			Cancelling: rec.Phase == "cancelling",
		})
		for _, child := range children[rec.ID] {
			walk(child, depth+1)
		}
	}
	for _, t := range turns {
		if owns == nil || !owns(t.runID, t.info.owner) {
			out.Others++
			continue
		}
		out.Items = append(out.Items, slashcmd.WorkItem{
			Kind: slashcmd.WorkRun, ID: t.runID, RequestID: t.info.requestID,
			Preview: t.info.preview, StartedAt: t.info.startedAt,
		})
		for _, rec := range roots {
			if rec.RequestID != "" && (rec.RequestID == t.runID || rec.RequestID == t.info.requestID) {
				walk(rec, 1)
			}
		}
	}
	return out
}

// CancelDispatch cancels one delegation and its descendants; sibling
// delegations and the owning turn keep running. Callers must have obtained
// the ID from Work with their own ownership filter.
func (s *Session) CancelDispatch(id, reason string) error {
	if s.dispatchManager == nil {
		return errors.New("delegation tracking is not available for this session")
	}
	return s.dispatchManager.Cancel(id, reason)
}

// InitPrompt returns the /init prompt for a session whose agent has a
// project directory.
func (s *Session) InitPrompt() (string, error) {
	a := s.CurrentAgent()
	if a == nil || a.WorkDir == "" {
		return "", errors.New("/init is only available in L2 sessions with a project directory.")
	}
	return BuildInitPrompt(a.WorkDir), nil
}
