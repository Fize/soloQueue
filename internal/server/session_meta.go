package server

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/transcript"
)

// observeSessionInput handles an accepted user prompt for an L2 session: it
// marks the session as active and titles it immediately.
//
// The title is derived from the prompt alone (generateSessionTitle ignores the
// reply), so it can be produced at input time instead of waiting for the
// agent's first DoneEvent — which, for a tool-using task, arrives only after the
// whole turn has finished. Built-in slash commands are not user-authored
// prompts and must never become a session title.
func (h *Hub) observeSessionInput(sessionID, prompt string) {
	if h == nil || h.mux == nil || h.mux.l2Store == nil || !strings.HasPrefix(sessionID, "l2:") {
		return
	}
	l2ID := strings.TrimPrefix(sessionID, "l2:")

	// In-memory activity mark: the ordering key for the session list, visible to
	// clients without waiting for a timeline write or another list round-trip.
	h.mux.l2Store.TouchActivity(l2ID, time.Now())

	if !isUserAuthoredPrompt(prompt) {
		return
	}
	if h.mux.l2Store.GetName(l2ID) != "" {
		return
	}
	title := generateSessionTitle(prompt, "")
	if title == "" {
		return
	}
	h.mux.l2Store.SetName(l2ID, title)
	h.publishSessionMeta(sessionID, transcript.Frame{Kind: transcript.KindSessionMeta, SessionName: title})
}

// isUserAuthoredPrompt reports whether a prompt may name a session. Empty or
// whitespace-only input and built-in slash commands are excluded.
func isUserAuthoredPrompt(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return false
	}
	return !strings.HasPrefix(trimmed, "/")
}

// rememberRequestPrompt keeps the first prompt of a request for the session
// title generated when its first reply completes.
// onRequestInput runs when a session accepts a prompt from any entry point.
func (h *Hub) onRequestInput(ctx context.Context, sessionID, requestID, prompt string) {
	h.rememberRequestPrompt(requestID, prompt)
	// Background continuations (errand work) must not reorder the list.
	if !session.TouchesActivity(ctx) {
		return
	}
	// Marks activity and titles the session immediately; the transcript
	// carries the title to clients, so no runtime-state notify is needed.
	h.observeSessionInput(logicalRuntimeSessionID(sessionID), prompt)
}

func (h *Hub) rememberRequestPrompt(requestID, prompt string) {
	if requestID == "" || prompt == "" {
		return
	}
	h.prompts.LoadOrStore(requestID, prompt)
}

func (h *Hub) forgetRequestPrompt(requestID string) { h.prompts.Delete(requestID) }

// observeSessionMeta maintains L2 session titles and plan status for every
// request origin and publishes the change into the session transcript.
func (h *Hub) observeSessionMeta(sessionID, requestID string, ev agent.AgentEvent) {
	if h == nil || h.mux == nil || h.mux.l2Store == nil || !strings.HasPrefix(sessionID, "l2:") {
		return
	}
	l2ID := strings.TrimPrefix(sessionID, "l2:")
	switch e := ev.(type) {
	case agent.DoneEvent:
		// Fallback for prompts that produced no input-time title (empty prompt,
		// slash command, or an input hook that never ran).
		if h.mux.l2Store.GetName(l2ID) != "" {
			return
		}
		prompt, _ := h.prompts.Load(requestID)
		text, _ := prompt.(string)
		if !isUserAuthoredPrompt(text) {
			return
		}
		title := generateSessionTitle(text, e.Content)
		if title == "" {
			return
		}
		h.mux.l2Store.SetName(l2ID, title)
		h.publishSessionMeta(sessionID, transcript.Frame{Kind: transcript.KindSessionMeta, SessionName: title})
	case agent.ToolExecDoneEvent:
		if e.Err != nil {
			return
		}
		paths := planToolPaths(e.Name, e.Result)
		if len(paths) == 0 {
			return
		}
		entry := h.mux.l2Store.GetEntry(l2ID)
		if entry == nil || entry.Group == "" {
			return
		}
		prefix := filepath.Join(h.mux.workDir, "plan", entry.Group) + string(filepath.Separator)
		updated := false
		for _, p := range paths {
			if strings.HasPrefix(p, prefix) {
				h.mux.l2Store.UpdatePlanStatus(l2ID, p)
				updated = true
			}
		}
		if !updated {
			return
		}
		if refreshed := h.mux.l2Store.GetEntry(l2ID); refreshed != nil {
			h.publishSessionMeta(sessionID, transcript.Frame{Kind: transcript.KindSessionMeta, Plans: refreshed.Plans})
		}
	}
}

func (h *Hub) publishSessionMeta(sessionID string, frame transcript.Frame) {
	if h == nil || h.mux == nil || h.mux.transcripts == nil {
		return
	}
	h.mux.transcripts.Journal(sessionID, h.mux.sessionTimelineDir(sessionID)).Publish(frame)
}

// planToolPaths returns the files written by a successful file tool.
func planToolPaths(name, result string) []string {
	var paths []string
	switch name {
	case "Write", "Edit":
		var res struct {
			Path string `json:"path"`
		}
		if json.Unmarshal([]byte(result), &res) == nil && res.Path != "" {
			paths = append(paths, res.Path)
		}
	}
	return paths
}
