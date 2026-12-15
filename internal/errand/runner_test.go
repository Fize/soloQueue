package errand

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHost scripts the agent side of each turn.
type fakeHost struct {
	mu       sync.Mutex
	opened   []SessionRequest
	turns    []Turn
	cancels  []string
	onAsk    func(n int, turn Turn) error
	busy     bool
	cancelCh chan struct{}
}

func (h *fakeHost) OpenSession(_ context.Context, req SessionRequest) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.opened = append(h.opened, req)
	return nil
}

func (h *fakeHost) Ask(_ context.Context, turn Turn) error {
	h.mu.Lock()
	n := len(h.turns)
	h.turns = append(h.turns, turn)
	fn, busy := h.onAsk, h.busy
	h.mu.Unlock()
	if busy {
		return ErrHostBusy
	}
	// Like the real host: accepted first, then the turn runs.
	if turn.OnStart != nil {
		turn.OnStart()
	}
	if fn != nil {
		return fn(n, turn)
	}
	return nil
}

func (h *fakeHost) Cancel(sessionID string) error {
	h.mu.Lock()
	h.cancels = append(h.cancels, sessionID)
	ch := h.cancelCh
	h.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return nil
}

func (h *fakeHost) turnCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.turns)
}

type runnerFixture struct {
	store  *Store
	host   *fakeHost
	runner *Runner
	repo   string
	set    RunnerSettings
}

func newRunnerFixture(t *testing.T) *runnerFixture {
	t.Helper()
	f := &runnerFixture{
		store: newTestStore(t),
		host:  &fakeHost{},
		repo:  newRepo(t),
		set:   RunnerSettings{Enabled: true, MaxParallel: 2, StallRounds: 3},
	}
	f.runner = NewRunner(RunnerOptions{
		Store:     f.store,
		Host:      f.host,
		Worktrees: NewWorktrees(t.TempDir()),
		Repo: func(context.Context, string) (string, error) {
			return f.repo, nil
		},
		Settings: func() RunnerSettings { return f.set },
	})
	return f
}

// queued creates an errand already in todo.
func (f *runnerFixture) queued(t *testing.T, title string) *Errand {
	t.Helper()
	e := mustCreate(t, f.store, CreateInput{Title: title, Notes: "do it well", ProjectID: "proj", TargetTeam: "dev"})
	setStatus(t, f.store, e.ID, StatusTodo)
	return e
}

// runOnce runs one tick and waits for every worker it started.
func (f *runnerFixture) runOnce() {
	f.runner.tick()
	f.runner.workers.Wait()
}

func (f *runnerFixture) get(t *testing.T, id string) *Errand {
	t.Helper()
	e, err := f.store.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRunnerBriefsAndFinishesWhenAgentReportsDone(t *testing.T) {
	f := newRunnerFixture(t)
	e := f.queued(t, "Add feature")
	f.host.onAsk = func(n int, turn Turn) error {
		_, err := f.store.Transition(context.Background(), turn.ErrandID, StatusDone, ActorAgent, "reported done")
		return err
	}
	f.runOnce()

	got := f.get(t, e.ID)
	if got.Status != StatusDone {
		t.Fatalf("status = %s", got.Status)
	}
	if got.SessionID == "" || got.Branch == "" || got.WorktreeState != "ready" {
		t.Fatalf("not prepared: %+v", got)
	}
	if len(f.host.opened) != 1 {
		t.Fatalf("opened = %+v", f.host.opened)
	}
	req := f.host.opened[0]
	if req.SessionID != got.SessionID || req.WorkDir != got.WorktreePath || req.BaseCommit != got.BaseCommit || req.Team != "dev" || req.ProjectID != "proj" {
		t.Fatalf("session request = %+v", req)
	}
	if len(f.host.turns) != 1 {
		t.Fatalf("turns = %d", len(f.host.turns))
	}
	brief := f.host.turns[0]
	if !brief.TouchActivity || brief.Sender != runnerSender {
		t.Fatalf("brief turn = %+v", brief)
	}
	for _, want := range []string{"Add feature", "do it well", got.Branch, got.WorktreePath, "report_errand", "random free port"} {
		if !strings.Contains(brief.Prompt, want) {
			t.Errorf("brief misses %q:\n%s", want, brief.Prompt)
		}
	}
}

func TestRunnerContinuesUntilStallGuardBlocks(t *testing.T) {
	f := newRunnerFixture(t)
	e := f.queued(t, "x")
	f.host.onAsk = func(n int, turn Turn) error {
		// The first two turns report progress; later ones do nothing.
		if n < 2 {
			_, err := f.store.AppendEvent(context.Background(), turn.ErrandID, ActorAgent, EventProgress, "step", "")
			return err
		}
		return nil
	}
	f.runOnce()

	got := f.get(t, e.ID)
	if got.Status != StatusBlocked {
		t.Fatalf("status = %s", got.Status)
	}
	if n := f.host.turnCount(); n != 2+f.set.StallRounds {
		t.Fatalf("turns = %d, want %d", n, 2+f.set.StallRounds)
	}
	for i, turn := range f.host.turns[1:] {
		if turn.TouchActivity || !strings.HasPrefix(turn.Prompt, "Continue the errand") {
			t.Fatalf("turn %d is not a quiet continuation: %+v", i+1, turn)
		}
	}
	events, _ := f.store.ListEvents(context.Background(), e.ID, 0)
	if last := events[len(events)-1]; !strings.Contains(last.Body, "no progress") {
		t.Fatalf("last event = %+v", last)
	}
}

func TestRunnerYieldsToBusySession(t *testing.T) {
	f := newRunnerFixture(t)
	e := f.queued(t, "x")
	f.host.busy = true
	f.runOnce()

	got := f.get(t, e.ID)
	if got.Status != StatusDoing || got.StallCount != 0 {
		t.Fatalf("after busy: %+v", got)
	}
	events, _ := f.store.ListEvents(context.Background(), e.ID, 0)
	for _, ev := range events {
		if ev.Kind == EventDispatch && strings.HasPrefix(ev.Body, "sent ") {
			t.Fatalf("a refused turn was recorded as sent: %+v", ev)
		}
	}
	// Backing off: the next tick does not retry immediately.
	f.runOnce()
	if n := f.host.turnCount(); n != 1 {
		t.Fatalf("turns = %d, want 1", n)
	}

	// Once the session is free the brief goes out, not a continuation.
	f.runner.clearBackoff(e.ID)
	f.host.busy = false
	f.host.onAsk = func(_ int, turn Turn) error {
		_, err := f.store.Transition(context.Background(), turn.ErrandID, StatusBlocked, ActorAgent, "question")
		return err
	}
	f.runOnce()
	if last := f.host.turns[len(f.host.turns)-1]; !last.TouchActivity {
		t.Fatalf("retry is not the brief: %+v", last)
	}
}

func TestRunnerCancelsTurnWhenUserPauses(t *testing.T) {
	f := newRunnerFixture(t)
	f.store.OnChange(f.runner.onChange)
	e := f.queued(t, "x")
	f.host.cancelCh = make(chan struct{}, 1)
	f.host.onAsk = func(n int, turn Turn) error {
		go func() {
			if _, err := f.store.Transition(context.Background(), turn.ErrandID, StatusPaused, ActorUser, ""); err != nil {
				t.Errorf("pause: %v", err)
			}
		}()
		select {
		case <-f.host.cancelCh:
			return context.Canceled
		case <-time.After(5 * time.Second):
			t.Error("turn was not cancelled")
			return nil
		}
	}
	f.runOnce()

	got := f.get(t, e.ID)
	if got.Status != StatusPaused || got.StallCount != 0 {
		t.Fatalf("after pause: %+v", got)
	}
	if n := f.host.turnCount(); n != 1 {
		t.Fatalf("turns = %d", n)
	}
	if len(f.host.cancels) == 0 || f.host.cancels[0] != got.SessionID {
		t.Fatalf("cancels = %v", f.host.cancels)
	}
}

func TestRunnerContinuationCarriesNewComments(t *testing.T) {
	f := newRunnerFixture(t)
	e := f.queued(t, "x")
	f.host.onAsk = func(n int, turn Turn) error {
		ctx := context.Background()
		if n == 0 {
			if _, err := f.store.Comment(ctx, turn.ErrandID, ActorUser, "please also update the docs"); err != nil {
				return err
			}
			_, err := f.store.AppendEvent(ctx, turn.ErrandID, ActorAgent, EventProgress, "step", "")
			return err
		}
		_, err := f.store.Transition(ctx, turn.ErrandID, StatusDone, ActorAgent, "")
		return err
	}
	f.runOnce()

	if f.get(t, e.ID).Status != StatusDone || len(f.host.turns) != 2 {
		t.Fatalf("turns = %d", len(f.host.turns))
	}
	if !strings.Contains(f.host.turns[1].Prompt, "please also update the docs") {
		t.Fatalf("continuation misses the comment:\n%s", f.host.turns[1].Prompt)
	}
}

func TestRunnerResumesExistingSessionAfterRestart(t *testing.T) {
	f := newRunnerFixture(t)
	e := f.queued(t, "x")
	f.host.onAsk = func(n int, turn Turn) error {
		_, err := f.store.Transition(context.Background(), turn.ErrandID, StatusBlocked, ActorAgent, "")
		return err
	}
	f.runOnce()
	first := f.get(t, e.ID)

	// The user answers; a fresh Runner (after a restart) picks the errand up.
	if _, err := f.store.Comment(context.Background(), e.ID, ActorUser, "use option B"); err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{onAsk: func(_ int, turn Turn) error {
		_, err := f.store.Transition(context.Background(), turn.ErrandID, StatusDone, ActorAgent, "")
		return err
	}}
	f.host = host
	f.runner = NewRunner(RunnerOptions{
		Store: f.store, Host: host, Worktrees: f.runner.opts.Worktrees,
		Repo:     f.runner.opts.Repo,
		Settings: func() RunnerSettings { return f.set },
	})
	f.runOnce()

	got := f.get(t, e.ID)
	if got.Status != StatusDone || got.SessionID != first.SessionID || got.Branch != first.Branch {
		t.Fatalf("resumed: %+v", got)
	}
	turn := host.turns[0]
	if turn.TouchActivity || !strings.Contains(turn.Prompt, "use option B") {
		t.Fatalf("resume turn = %+v", turn)
	}
}

func TestRunnerSendsLostWorkToUser(t *testing.T) {
	f := newRunnerFixture(t)
	e := f.queued(t, "x")
	setStatus(t, f.store, e.ID, StatusDoing)
	if _, err := f.store.SetWorktree(context.Background(), e.ID, WorktreeInfo{
		BaseCommit: "abc", Branch: "errand/gone", Path: t.TempDir() + "/missing", State: "ready",
	}, ""); err != nil {
		t.Fatal(err)
	}
	f.runOnce()
	if got := f.get(t, e.ID); got.Status != StatusWaitingUser {
		t.Fatalf("status = %s", got.Status)
	}
	if n := f.host.turnCount(); n != 0 {
		t.Fatalf("turns = %d", n)
	}
}

func TestRunnerRespectsSwitchHoursAndSlots(t *testing.T) {
	f := newRunnerFixture(t)
	a := f.queued(t, "a")
	b := f.queued(t, "b")

	f.set.Enabled = false
	f.runOnce()
	f.set = RunnerSettings{Enabled: true, MaxParallel: 1, StallRounds: 3, InHours: func(time.Time) bool { return false }}
	f.runOnce()
	if f.get(t, a.ID).Status != StatusTodo || f.get(t, b.ID).Status != StatusTodo {
		t.Fatal("work started while disabled or outside hours")
	}

	// One slot: only one errand is claimed while the other is running.
	f.set.InHours = nil
	release := make(chan struct{})
	f.host.onAsk = func(_ int, turn Turn) error {
		<-release
		_, err := f.store.Transition(context.Background(), turn.ErrandID, StatusDone, ActorAgent, "")
		return err
	}
	f.runner.tick()
	f.runner.tick()
	doing, _ := f.store.List(context.Background(), ListFilter{Statuses: []Status{StatusDoing}})
	close(release)
	f.runner.workers.Wait()
	if len(doing) != 1 {
		t.Fatalf("doing = %d, want 1", len(doing))
	}
}
