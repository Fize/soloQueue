package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/claude"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
)

// ErrHarnessSession marks operations that an L2 session running on a local
// harness does not offer, because the harness owns its model and context.
var ErrHarnessSession = errors.New("not available in a harness session")

// SessionHarness records the harness a session was created with. It never
// changes afterwards, so editing the team affects new sessions only.
type SessionHarness struct {
	ID     string `json:"id"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// ExternalSessionID is the harness's own session to continue. Empty starts
	// a new one with the next message.
	ExternalSessionID string `json:"external_session_id,omitempty"`
	ContextWindow     int    `json:"context_window,omitempty"`
}

const (
	// cancelReturn bounds how long a stopped turn holds the agent. The session
	// replaces an agent that does not return within half a second; the rest of
	// the cleanup goes on behind it and the next turn waits for it.
	cancelReturn = 300 * time.Millisecond
	// historyBudget limits the earlier conversation handed to a new external
	// session, in bytes.
	historyBudget = 40_000
)

func harnessDriver(id string) (harness.Driver, error) {
	switch id {
	case harness.Claude:
		return claude.Driver{}, nil
	default:
		return nil, fmt.Errorf("harness %q is not supported; available: %s", id, harness.Claude)
	}
}

// harnessBinding runs the turns of one L2 session on its external session. The
// external session belongs to the conversation, not to the Agent: a delegation
// may borrow the agent, and a stopped agent may be replaced.
type harnessBinding struct {
	key    string
	ref    SessionHarness
	driver harness.Driver
	pool   *harness.Pool
	path   func() string // configured executable, read for every start
	log    *logger.Logger
	save   func(SessionHarness) error

	workDir string
	prompt  string

	busy chan struct{} // capacity 1: one turn, its cleanup included

	mu     sync.Mutex
	epoch  int // bumped by reset, so a late turn cannot restore the old id
	closed bool
}

var _ harness.Engine = (*harnessBinding)(nil)

func (b *harnessBinding) Name() string { return harness.DisplayName(b.ref.ID) }

func (b *harnessBinding) state() (SessionHarness, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ref, b.epoch
}

// update changes the persisted state unless the session was reset since epoch.
func (b *harnessBinding) update(epoch int, mutate func(*SessionHarness)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.epoch != epoch {
		return
	}
	b.updateLocked(mutate)
}

func (b *harnessBinding) updateLocked(mutate func(*SessionHarness)) {
	next := b.ref
	mutate(&next)
	if next == b.ref {
		return
	}
	b.ref = next
	if err := b.save(next); err != nil {
		b.log.Warn(logger.CatApp, "harness session state was not saved", "session", b.key, "err", err.Error())
	}
}

// reset makes the next message start a new external session.
func (b *harnessBinding) reset() {
	b.mu.Lock()
	b.epoch++
	b.updateLocked(func(h *SessionHarness) { h.ExternalSessionID = "" })
	b.mu.Unlock()
	go b.pool.Drop(b.key)
}

// close ends the external process and keeps its session id for later.
func (b *harnessBinding) close(timeout time.Duration) {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	select {
	case b.busy <- struct{}{}:
		<-b.busy
	case <-time.After(timeout):
	}
	b.pool.Drop(b.key)
}

// RunTurn implements harness.Engine.
func (b *harnessBinding) RunTurn(ctx context.Context, turn harness.Turn, sink func(harness.Event)) (harness.Result, error) {
	select {
	case b.busy <- struct{}{}:
	case <-ctx.Done():
		return harness.Result{}, context.Cause(ctx)
	}
	gate := &sinkGate{sink: sink}
	defer gate.close()
	type outcome struct {
		res harness.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		defer func() { <-b.busy }()
		res, err := b.run(ctx, turn, gate.emit)
		done <- outcome{res, err}
	}()
	select {
	case o := <-done:
		return o.res, o.err
	case <-ctx.Done():
	}
	select {
	case o := <-done:
		return o.res, o.err
	case <-time.After(cancelReturn):
		return harness.Result{}, context.Cause(ctx)
	}
}

// sinkGate stops events of a turn whose caller already returned.
type sinkGate struct {
	mu     sync.Mutex
	sink   func(harness.Event)
	closed bool
}

func (g *sinkGate) emit(ev harness.Event) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.closed {
		g.sink(ev)
	}
}

func (g *sinkGate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
}

func (b *harnessBinding) run(ctx context.Context, turn harness.Turn, sink func(harness.Event)) (harness.Result, error) {
	res, usedTool, err := b.attempt(ctx, turn, sink)
	state, epoch := b.state()
	if !errors.Is(err, harness.ErrResumeRejected) || state.ExternalSessionID == "" || usedTool || ctx.Err() != nil {
		return res, err
	}
	// Nothing ran yet, so starting over cannot repeat any work.
	b.log.Warn(logger.CatApp, "harness session is gone, starting a new one",
		"session", b.key, "harness", b.ref.ID, "external_session_id", state.ExternalSessionID)
	b.update(epoch, func(h *SessionHarness) { h.ExternalSessionID = "" })
	sink(harness.Event{Kind: harness.EventStep})
	sink(harness.Event{Kind: harness.EventText, Text: b.Name() + " no longer has this conversation. It continues in a new session with the recent messages; earlier details, such as tool output, are lost."})
	sink(harness.Event{Kind: harness.EventStep})
	res, _, err = b.attempt(ctx, turn, sink)
	return res, err
}

func (b *harnessBinding) attempt(ctx context.Context, turn harness.Turn, sink func(harness.Event)) (res harness.Result, usedTool bool, err error) {
	state, epoch := b.state()
	spec := harness.SessionSpec{
		Path: b.path(), WorkDir: b.workDir, SystemPrompt: b.prompt,
		Model: state.Model, Effort: state.Effort, ResumeID: state.ExternalSessionID,
	}
	input := turn.Input
	if spec.ResumeID == "" {
		input.Text = withHistory(turn.History, input.Text)
	}
	conv, err := b.pool.Acquire(ctx, b.key, b.driver, spec)
	if err != nil {
		return res, false, err
	}
	var used bool // written by sink calls only, which end before Prompt returns
	res, err = conv.Prompt(ctx, input, func(ev harness.Event) {
		switch ev.Kind {
		case harness.EventSession:
			b.update(epoch, func(h *SessionHarness) { h.ExternalSessionID = ev.Text })
		case harness.EventToolStart:
			used = true
		}
		sink(ev)
	})
	if res.ContextWindow > 0 {
		b.update(epoch, func(h *SessionHarness) { h.ContextWindow = res.ContextWindow })
	}
	b.mu.Lock()
	spec.ResumeID = b.ref.ExternalSessionID
	if b.closed || b.epoch != epoch {
		spec.ResumeID = "" // do not keep the process
	}
	b.mu.Unlock()
	b.pool.Release(b.key, conv, spec)
	return res, used, err
}

// withHistory puts the recent visible conversation before text, for an
// external session that has not seen it.
func withHistory(history []harness.HistoryMessage, text string) string {
	size, from := 0, len(history)
	for from > 0 && size+len(history[from-1].Text) <= historyBudget {
		from--
		size += len(history[from].Text)
	}
	if from == len(history) {
		return text
	}
	var out strings.Builder
	out.WriteString("<previous_conversation>\nThis conversation started in an earlier session you cannot see. Its most recent messages were:\n")
	for _, m := range history[from:] {
		role := "Assistant"
		if m.User {
			role = "User"
		}
		fmt.Fprintf(&out, "\n%s: %s\n", role, m.Text)
	}
	out.WriteString("</previous_conversation>\n\n")
	out.WriteString(text)
	return out.String()
}

// harnessSystemPrompt is appended to the harness's own prompt. The harness
// reads AGENTS.md / CLAUDE.md itself and has none of the native L2 tools, so
// neither is described here.
func harnessSystemPrompt(tmpl agent.AgentTemplate, workDir string) string {
	var out strings.Builder
	if body := strings.TrimSpace(tmpl.SystemPrompt); body != "" {
		out.WriteString(body)
		out.WriteString("\n\n")
	}
	fmt.Fprintf(&out, "# Running inside SoloQueue\n\n"+
		"- You are %q, talking to the user through SoloQueue's chat. Only the text of your replies reaches them; ask any question there.\n"+
		"- Your working directory is %s.\n"+
		"- Your turn stays open until your background tasks end. Do not leave a server or a watcher running in the background.\n",
		tmpl.Name, workDir)
	return out.String()
}

// ── Session integration ──

// resetHarness drops the external session after the visible history changed in
// a way the harness cannot follow (clear, rewind, deleted messages).
func (s *Session) resetHarness() {
	if s.harness != nil {
		s.harness.reset()
	}
}

// harnessRefusal returns the error of an operation the harness owns.
func (s *Session) harnessRefusal(what string) error {
	if s.harness == nil {
		return nil
	}
	return fmt.Errorf("%s: %s manages this itself: %w", what, s.harness.Name(), ErrHarnessSession)
}

// projectInstructions is the implicit first input of a native conversation. A
// harness loads the project's instruction files by itself.
func (s *Session) projectInstructions() string {
	if s.harness != nil {
		return ""
	}
	if a := s.CurrentAgent(); a != nil {
		return a.Def.ProjectInstructions
	}
	return ""
}

// harnessModelOverride labels a turn with what actually runs it, and keeps the
// native model configuration out of the way: it may be missing or disabled.
func (b *harnessBinding) modelOverride() iface.ModelOverrideParams {
	state, _ := b.state()
	model := state.Model
	if model == "" {
		model = "default"
	}
	return iface.ModelOverrideParams{ProviderID: state.ID, ModelID: model, ReasoningEffort: state.Effort,
		ContextWindow: state.window(), Vision: true}
}

func (h SessionHarness) window() int {
	if h.ContextWindow > 0 {
		return h.ContextWindow
	}
	return defaultHarnessWindow
}

// defaultHarnessWindow is only shown until the first turn reported the real
// value; nothing is compacted or refused because of it.
const defaultHarnessWindow = 200_000

func (b *harnessBinding) describe() string {
	p := b.modelOverride()
	return b.Name() + ", model " + p.ModelID + effortSuffix(p.ReasoningEffort) + ". It is fixed when the session starts; change the team's harness settings and start a new session."
}
