package session

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/memory/timeline"
)

// ErrHarnessSession marks operations that an L2 session running on a local
// harness does not offer, because the harness owns its model and context.
var ErrHarnessSession = errors.New("not available in a harness session")

// SessionHarness records the harness a session was created with. Only the engine ID is fixed.
type SessionHarness struct {
	ID     string `json:"id"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// ExternalSessionID is the harness's own session to continue. Empty starts
	// a new one with the next message.
	ExternalSessionID string `json:"external_session_id,omitempty"`
	PendingSwitch     bool   `json:"pending_switch,omitempty"`
	ContextWindow     int    `json:"context_window,omitempty"`
}

// Ref returns what the team had selected.
func (h SessionHarness) Ref() harness.Ref {
	return harness.Ref{ID: h.ID, Model: h.Model, Effort: h.Effort}
}

// ResolveHarness says who runs the turns of L2 session id: the harness it was
// created with, or for a session without messages the one its leader selects
// now. nil means the native engine.
func ResolveHarness(workDir, id string, selected *harness.Ref) (*SessionHarness, error) {
	// Metadata may exist before the first message (a chosen model or name); a
	// timeline exists only once the session was used. BuildL2 records the harness
	// before it opens the timeline, so the history is looked at first.
	files, filesErr := timeline.ListTimelineFiles(timelineDirFor(workDir, id), "timeline")
	if meta, err := LoadMeta(workDir, id); err == nil && meta.Harness != nil {
		ref := *meta.Harness
		return &ref, nil
	}
	chosen := selected.Clone()
	if chosen == nil {
		return nil, nil
	}
	if filesErr != nil {
		return nil, fmt.Errorf("inspect session history: %w", filesErr)
	}
	if len(files) > 0 {
		return nil, nil
	}
	return &SessionHarness{ID: chosen.ID, Model: chosen.Model, Effort: chosen.Effort}, nil
}

// historyBudget limits the earlier conversation handed to a new external
// session, in bytes.
const historyBudget = 40_000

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

	tools   *mcpbridge.Grant
	workDir string
	prompt  string

	busy    chan struct{} // capacity 1: one turn, its cleanup included
	offered string        // the tools the external process knows; owned by the turn

	mu          sync.Mutex
	agent       *agent.Agent // whose tools are offered
	epoch       int          // bumped by reset, so a late turn cannot restore the old id
	closed      bool
	options     []harness.Model
	optionsAt   time.Time
	optionsPath string
}

var _ harness.Engine = (*harnessBinding)(nil)

func (b *harnessBinding) Name() string { return harness.DisplayName(b.Ref().ID) }

// Ref implements harness.Engine.
func (b *harnessBinding) Ref() harness.Ref {
	state, _ := b.state()
	return state.Ref()
}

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
	b.updateLocked(func(h *SessionHarness) { h.ExternalSessionID = ""; h.PendingSwitch = false })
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
	b.tools.Revoke()
}

func (b *harnessBinding) setAgent(a *agent.Agent) {
	b.mu.Lock()
	b.agent = a
	b.mu.Unlock()
}

// offerTools gives the turn the tools its agent has now. A process reads the
// list only when it starts, so one that knows another list is replaced; the
// next one continues the same external session.
func (b *harnessBinding) offerTools() {
	b.mu.Lock()
	a := b.agent
	b.mu.Unlock()
	offer := a.HarnessTools(harnessSessionTools...)
	var list strings.Builder
	for _, t := range offer {
		list.WriteString(t.Name() + "\n" + t.Description() + "\n")
	}
	b.tools.SetTools(offer)
	if list.String() != b.offered {
		b.pool.Drop(b.key)
		b.offered = list.String()
	}
}

// discard ends a binding whose session was never completed. b may be nil.
func (b *harnessBinding) discard() {
	if b != nil {
		b.tools.Revoke()
	}
}

// RunTurn implements harness.Engine.
func (b *harnessBinding) RunTurn(ctx context.Context, turn harness.Turn, sink func(harness.Event)) (harness.Result, error) {
	select {
	case b.busy <- struct{}{}:
	case <-ctx.Done():
		return harness.Result{}, context.Cause(ctx)
	}
	return harness.RunDetached(ctx, sink, func(sink func(harness.Event)) (harness.Result, error) {
		defer func() { <-b.busy }()
		b.offerTools()
		defer b.tools.Begin(ctx)()
		return b.run(ctx, turn, sink)
	})
}

func (b *harnessBinding) run(ctx context.Context, turn harness.Turn, sink func(harness.Event)) (harness.Result, error) {
	res, usedTool, err := b.attempt(ctx, turn, sink)
	state, epoch := b.state()
	if !errors.Is(err, harness.ErrResumeRejected) || state.ExternalSessionID == "" || state.PendingSwitch || usedTool || ctx.Err() != nil {
		return res, err
	}
	// Nothing ran yet, so starting over cannot repeat any work.
	b.log.Warn(logger.CatApp, "harness session is gone, starting a new one",
		"session", b.key, "harness", state.ID, "external_session_id", state.ExternalSessionID)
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
		Tools: b.tools.Server(),
	}
	input := turn.Input
	if spec.ResumeID == "" {
		input.Text = withHistory(turn.History, input.Text)
	}
	conv, err := b.pool.Acquire(ctx, b.key, b.driver, spec)
	if err != nil {
		return res, false, err
	}
	if provider, ok := conv.(interface{ ModelOptions() []harness.Model }); ok {
		models := provider.ModelOptions()
		b.mu.Lock()
		b.options, b.optionsAt, b.optionsPath = models, time.Now(), spec.Path
		b.mu.Unlock()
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
	if err == nil && state.PendingSwitch {
		b.update(epoch, func(h *SessionHarness) { h.PendingSwitch = false })
	}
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

// harnessSessionTools are offered to a harness session, as far as its agent has
// them. report_errand exists only in the session of an errand.
var harnessSessionTools = append(slices.Clone(agent.HarnessTaskTools), "report_errand")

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
	return b.Name() + ", model " + p.ModelID + effortSuffix(p.ReasoningEffort) + ". /model <model> [effort], /model effort <level>, /model default."
}

func (h *SessionHarness) selectModel(model, effort string) {
	if h.Model == model && h.Effort == effort {
		return
	}
	if h.Model != model {
		h.ContextWindow = 0
	}
	h.Model, h.Effort = model, effort
	h.PendingSwitch = h.ExternalSessionID != ""
}

func (s *Session) ChangeHarnessModel(ref harness.Ref) error {
	if !s.inFlight.CompareAndSwap(0, 1) {
		return ErrSessionBusy
	}
	defer s.inFlight.Store(0)
	b := s.harness
	if b == nil || b.Ref().ID != ref.ID {
		return ErrHarnessSession
	}
	select {
	case b.busy <- struct{}{}:
		defer func() { <-b.busy }()
	default:
		return ErrSessionBusy
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	next := b.ref
	next.selectModel(ref.Model, ref.Effort)
	if err := b.save(next); err != nil {
		return err
	}
	b.ref = next
	return nil
}

// Serialize an inactive edit with activation so the builder sees the new snapshot.
func (s *L2SessionStore) ChangeHarnessModel(id string, ref harness.Ref) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.sessions[id]
	if e != nil {
		if e.state == l2StateActivating || e.state == l2StateDeleting {
			return ErrSessionBusy
		}
		if e.Session != nil {
			return e.Session.ChangeHarnessModel(ref)
		}
		return persistHarnessModel(s.workDir, id, ref, newL2EntrySeed(e))
	}
	return PersistHarnessModel(s.workDir, id, ref)
}

// PersistHarnessModel updates an existing disk-only session.
func PersistHarnessModel(dir, id string, ref harness.Ref) error {
	if _, err := LoadMeta(dir, id); err != nil {
		return ErrL2SessionNotFound
	}
	return persistHarnessModel(dir, id, ref, l2EntrySeed{})
}

func persistHarnessModel(dir, id string, ref harness.Ref, seed l2EntrySeed) error {
	var mismatch bool
	err := MergeAndSave(dir, id, func(m *SessionMeta) {
		if m.Harness == nil {
			m.Harness = &SessionHarness{ID: ref.ID}
		}
		if m.Harness.ID != ref.ID {
			mismatch = true
			return
		}
		applyEntrySeed(m, seed)
		m.Harness.selectModel(ref.Model, ref.Effort)
	})
	if mismatch {
		return ErrHarnessSession
	}
	return err
}

func (s *Session) HarnessOptions(id, path string, ttl time.Duration) []harness.Model {
	b := s.harness
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ref.ID != id || path != b.optionsPath || time.Since(b.optionsAt) > ttl {
		return nil
	}
	return b.options
}

func (b *harnessBinding) listModels() string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var models []harness.Model
	var err error
	if d, ok := b.driver.(interface {
		CheckModel(context.Context, string, *harness.Processes, string, string) ([]harness.Model, error)
	}); ok {
		models, err = d.CheckModel(ctx, b.path(), b.pool.Procs, b.workDir, b.Ref().Model)
	} else {
		models, err = b.driver.Check(ctx, b.path(), b.pool.Procs)
	}
	if err != nil {
		return err.Error()
	}
	lines := []string{b.describe()}
	for _, m := range models {
		line := m.ID
		if len(m.Efforts) > 0 {
			line += " (" + strings.Join(m.Efforts, ", ") + ")"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
