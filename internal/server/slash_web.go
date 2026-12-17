package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/runwatch"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/slashcmd"
)

const webCancelReason = "user requested cancellation"

// webSlashTarget binds slash command capabilities to one browser client.
// Clear and compact are left nil: the dispatcher returns a Control result and
// handleChatSend runs them through AskStream with the request lifecycle.
func (h *Hub) webSlashTarget(client *Client, sessionID string, sess *session.Session) slashcmd.Target {
	owner := client.ownerID
	return slashcmd.Target{
		Version:    session.Version,
		Model:      sess.ModelCommand,
		InitPrompt: func() (string, error) { return h.webInitPrompt(sessionID) },
		Work: func() slashcmd.Work {
			return sess.Work(func(_, runOwner string) bool { return runOwner != "" && runOwner == owner })
		},
		Cancel: func(ctx context.Context, item slashcmd.WorkItem) error {
			if item.Kind != slashcmd.WorkRun {
				return sess.CancelDispatch(item.ID, webCancelReason)
			}
			if item.RequestID != "" && h.requests != nil {
				if _, err := h.requests.Validate(sessionID, item.RequestID); err == nil {
					_, isOwner, err := h.requests.CancelAndWaitOwned(ctx, sessionID, item.RequestID, owner)
					if err != nil {
						return err
					}
					if !isOwner {
						return ErrRequestOwnerMismatch
					}
					h.refreshRequestWatchdog(sessionID, item.RequestID, runwatch.CodeCancelledByUser)
					h.finalizeRequest(sessionID, item.RequestID)
					return nil
				}
			}
			err := sess.CancelRunOwned(item.ID, owner, webCancelReason)
			if errors.Is(err, session.ErrNoActiveTask) {
				return errors.New("already finished")
			}
			return err
		},
	}
}

// webInitPrompt resolves the project directory of an L2 session for /init.
func (h *Hub) webInitPrompt(sessionID string) (string, error) {
	workDir := ""
	if id, ok := strings.CutPrefix(sessionID, "l2:"); ok && h.mux.l2Store != nil {
		if entry := h.mux.l2Store.GetEntry(id); entry != nil && entry.WorkDir != "" {
			workDir = filepath.Clean(expandTilde(entry.WorkDir))
		}
	}
	if workDir == "" {
		return "", errors.New("/init is only available in L2 sessions with a project directory. Create an L2 session first.")
	}
	return session.BuildInitPrompt(workDir), nil
}

type commandInfo struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	Usage   string   `json:"usage"`
	Summary string   `json:"summary"`
}

// GET /api/commands?channel=web — the slash commands enabled on a channel,
// generated from the internal/slashcmd registry.
func (m *Mux) handleListCommands(w http.ResponseWriter, r *http.Request) {
	ch := slashcmd.Channel(r.URL.Query().Get("channel"))
	if ch == "" {
		ch = slashcmd.ChannelWeb
	}
	specs := slashcmd.Commands(ch)
	out := make([]commandInfo, 0, len(specs))
	for _, s := range specs {
		out = append(out, commandInfo{Name: s.Name, Aliases: s.Aliases, Usage: s.Usage, Summary: s.Summary})
	}
	m.writeJSON(w, http.StatusOK, map[string]any{"commands": out})
}
