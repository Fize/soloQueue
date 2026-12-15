package errand

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/db"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return NewStore(d)
}

func mustCreate(t *testing.T, s *Store, in CreateInput) *Errand {
	t.Helper()
	e, err := s.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return e
}

// setSession binds a session without the event BindSession records.
func setSession(t *testing.T, s *Store, id, sessionID string) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE errands SET session_id = ? WHERE id = ?`, sessionID, id); err != nil {
		t.Fatalf("set session: %v", err)
	}
}

// setStatus forces a status for table-driven setup.
func setStatus(t *testing.T, s *Store, id string, st Status) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE errands SET status = ? WHERE id = ?`, string(st), id); err != nil {
		t.Fatalf("set status: %v", err)
	}
}

func TestCreateStartsInInboxWithEvent(t *testing.T) {
	s := newTestStore(t)
	var changes []Change
	s.OnChange(func(c Change) { changes = append(changes, c) })

	e := mustCreate(t, s, CreateInput{Title: "  write report  ", Notes: "details"})
	if e.Status != StatusInbox || e.Title != "write report" || e.Source != "local" || e.Origin != OriginUser {
		t.Fatalf("unexpected errand: %+v", e)
	}
	events, err := s.ListEvents(context.Background(), e.ID, 0)
	if err != nil || len(events) != 1 || events[0].Kind != EventStatus {
		t.Fatalf("events = %+v, err = %v", events, err)
	}
	if len(changes) != 1 || changes[0].ErrandID != e.ID {
		t.Fatalf("changes = %+v", changes)
	}
}

func TestCreateRejectsInvalidInput(t *testing.T) {
	s := newTestStore(t)
	for _, in := range []CreateInput{
		{Title: "   "},
		{Title: string(make([]rune, maxTitleRunes+1))},
		{Title: "x", Origin: "robot"},
	} {
		if _, err := s.Create(context.Background(), in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Create(%q) err = %v, want ErrInvalid", in.Title, err)
		}
	}
}

func TestQueueRequiresAssignment(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x"})
	if _, err := s.Transition(ctx, e.ID, StatusTodo, ActorUser, ""); !errors.Is(err, ErrTransition) {
		t.Fatalf("unassigned queue err = %v", err)
	}
	project, team := "p1", "dev"
	if _, err := s.Update(ctx, e.ID, UpdateInput{ProjectID: &project, TargetTeam: &team}, ActorUser); err != nil {
		t.Fatalf("assign: %v", err)
	}
	got, err := s.Transition(ctx, e.ID, StatusTodo, ActorUser, "go")
	if err != nil || got.Status != StatusTodo {
		t.Fatalf("queue: %+v, %v", got, err)
	}
}

func TestProjectCheckerGuardsQueue(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	s.SetProjectChecker(func(_ context.Context, projectID string) error {
		if projectID != "git-project" {
			return errors.New("not a git repository")
		}
		return nil
	})
	e := mustCreate(t, s, CreateInput{Title: "x", ProjectID: "plain", TargetTeam: "dev"})
	if _, err := s.Transition(ctx, e.ID, StatusTodo, ActorUser, ""); !errors.Is(err, ErrTransition) {
		t.Fatalf("queue to non-git project err = %v", err)
	}
	ok := mustCreate(t, s, CreateInput{Title: "y", ProjectID: "git-project", TargetTeam: "dev"})
	queued, err := s.Transition(ctx, ok.ID, StatusTodo, ActorUser, "")
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	// Moving a queued errand to another project is checked too.
	plain := "plain"
	if _, err := s.Update(ctx, queued.ID, UpdateInput{ProjectID: &plain}, ActorUser); !errors.Is(err, ErrTransition) {
		t.Fatalf("reassign err = %v", err)
	}
}

func TestTransitionTable(t *testing.T) {
	cases := []struct {
		from    Status
		to      Status
		actor   Actor
		session bool
		ok      bool
	}{
		{StatusInbox, StatusTodo, ActorDispatcher, false, true},
		{StatusInbox, StatusDoing, ActorUser, false, false},
		{StatusInbox, StatusWaitingUser, ActorUser, false, false},
		{StatusTodo, StatusDoing, ActorRunner, false, true},
		{StatusTodo, StatusDoing, ActorUser, false, false},
		{StatusDoing, StatusDone, ActorAgent, true, true},
		{StatusDoing, StatusDone, ActorDispatcher, true, false},
		{StatusDoing, StatusBlocked, ActorAgent, true, true},
		{StatusDoing, StatusTakeover, ActorUser, true, true},
		{StatusBlocked, StatusDoing, ActorDispatcher, true, true},
		{StatusBlocked, StatusDoing, ActorUser, true, true},
		{StatusBlocked, StatusDoing, ActorUser, false, false},
		{StatusDoing, StatusWaitingUser, ActorRunner, true, true},
		{StatusDoing, StatusWaitingUser, ActorAgent, true, false},
		{StatusDoing, StatusBlocked, ActorRunner, true, true},
		{StatusBlocked, StatusWaitingUser, ActorDispatcher, true, true},
		{StatusWaitingUser, StatusDoing, ActorUser, true, true},
		{StatusWaitingUser, StatusDoing, ActorUser, false, false},
		{StatusWaitingUser, StatusInbox, ActorUser, false, true},
		{StatusWaitingUser, StatusInbox, ActorUser, true, false},
		{StatusTakeover, StatusDoing, ActorUser, true, true},
		{StatusPaused, StatusDoing, ActorUser, false, false},
		{StatusPaused, StatusDoing, ActorUser, true, true},
		{StatusPaused, StatusTodo, ActorUser, false, true},
		{StatusDone, StatusTodo, ActorUser, true, true},
		{StatusDone, StatusCancelled, ActorUser, true, false},
		{StatusCancelled, StatusTodo, ActorUser, false, false},
		{StatusTodo, StatusCancelled, ActorSync, false, true},
		{StatusDoing, StatusCancelled, ActorSync, true, false},
	}
	for _, tc := range cases {
		e := &Errand{Status: tc.from, ProjectID: "p", TargetTeam: "t"}
		if tc.session {
			e.SessionID = "s"
		}
		err := CanTransition(e, tc.to, tc.actor)
		if (err == nil) != tc.ok {
			t.Errorf("%s -> %s by %s (session=%v): err = %v, want ok=%v", tc.from, tc.to, tc.actor, tc.session, err, tc.ok)
		}
	}
}

func TestTransitionRecordsEventAndFinishedAt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x"})
	done, err := s.Transition(ctx, e.ID, StatusDone, ActorUser, "handled by hand")
	if err != nil {
		t.Fatalf("done: %v", err)
	}
	if done.FinishedAt == nil {
		t.Fatal("finished_at not set")
	}
	events, _ := s.ListEvents(ctx, e.ID, 0)
	last := events[len(events)-1]
	if last.Kind != EventStatus || last.Body != "inbox → done: handled by hand" {
		t.Fatalf("last event = %+v", last)
	}
	// Reopening clears finished_at.
	if _, err := s.Update(ctx, e.ID, UpdateInput{ProjectID: ptr("p"), TargetTeam: ptr("t")}, ActorUser); err != nil {
		t.Fatalf("assign: %v", err)
	}
	reopened, err := s.Transition(ctx, e.ID, StatusTodo, ActorUser, "")
	if err != nil || reopened.FinishedAt != nil {
		t.Fatalf("reopen: %+v, %v", reopened, err)
	}
}

func TestCommentRepliesToWaitingUser(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	notStarted := mustCreate(t, s, CreateInput{Title: "x"})
	setStatus(t, s, notStarted.ID, StatusWaitingUser)
	got, err := s.Comment(ctx, notStarted.ID, ActorUser, "use project A")
	if err != nil || got.Status != StatusInbox {
		t.Fatalf("reply without session: %+v, %v", got, err)
	}

	started := mustCreate(t, s, CreateInput{Title: "y", ProjectID: "p", TargetTeam: "t"})
	setSession(t, s, started.ID, "l2-1")
	setStatus(t, s, started.ID, StatusWaitingUser)
	got, err = s.Comment(ctx, started.ID, ActorUser, "go with option B")
	if err != nil || got.Status != StatusDoing {
		t.Fatalf("reply with session: %+v, %v", got, err)
	}
	events, _ := s.ListEvents(ctx, started.ID, 0)
	var sawComment bool
	for _, ev := range events {
		if ev.Kind == EventComment && ev.Body == "go with option B" {
			sawComment = true
		}
	}
	if !sawComment {
		t.Fatalf("comment not recorded: %+v", events)
	}

	// An ordinary comment leaves the status alone.
	got, err = s.Comment(ctx, started.ID, ActorUser, "fyi")
	if err != nil || got.Status != StatusDoing {
		t.Fatalf("plain comment: %+v, %v", got, err)
	}
	if _, err := s.Comment(ctx, started.ID, ActorUser, "  "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty comment err = %v", err)
	}
}

func TestAssignmentFixedAfterSessionStarts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x", ProjectID: "p", TargetTeam: "t"})
	setSession(t, s, e.ID, "l2-1")
	if _, err := s.Update(ctx, e.ID, UpdateInput{TargetTeam: ptr("other")}, ActorUser); !errors.Is(err, ErrTransition) {
		t.Fatalf("team change err = %v", err)
	}
	if _, err := s.Update(ctx, e.ID, UpdateInput{Title: ptr("renamed")}, ActorUser); err != nil {
		t.Fatalf("title change: %v", err)
	}
}

func TestDeleteRejectsWorkInFlight(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x"})
	setStatus(t, s, e.ID, StatusDoing)
	if err := s.Delete(ctx, e.ID); !errors.Is(err, ErrTransition) {
		t.Fatalf("delete doing err = %v", err)
	}
	setStatus(t, s, e.ID, StatusPaused)
	if err := s.Delete(ctx, e.ID); err != nil {
		t.Fatalf("delete paused: %v", err)
	}
	if _, err := s.Get(ctx, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete err = %v", err)
	}
	events, err := s.ListEvents(ctx, e.ID, 0)
	if err != nil || len(events) != 0 {
		t.Fatalf("events after delete = %+v, %v", events, err)
	}
}

func TestListFiltersAndOrders(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	low := mustCreate(t, s, CreateInput{Title: "low", ProjectID: "p1"})
	high := mustCreate(t, s, CreateInput{Title: "high", Priority: 5, ProjectID: "p1"})
	other := mustCreate(t, s, CreateInput{Title: "other", ProjectID: "p2"})
	setStatus(t, s, other.ID, StatusDone)

	all, err := s.List(ctx, ListFilter{})
	if err != nil || len(all) != 3 || all[0].ID != high.ID {
		t.Fatalf("list all = %+v, %v", all, err)
	}
	inbox, _ := s.List(ctx, ListFilter{Statuses: []Status{StatusInbox}})
	if len(inbox) != 2 {
		t.Fatalf("inbox = %+v", inbox)
	}
	p1, _ := s.List(ctx, ListFilter{ProjectID: "p1"})
	if len(p1) != 2 || p1[1].ID != low.ID {
		t.Fatalf("p1 = %+v", p1)
	}
}

func TestConcurrentTransitionsHaveOneWinner(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x", ProjectID: "p", TargetTeam: "t"})
	if _, err := s.Transition(ctx, e.ID, StatusTodo, ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Transition(ctx, e.ID, StatusDoing, ActorRunner, ""); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("wins = %d, want 1", wins)
	}
}

func TestFindBySession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x"})
	setSession(t, s, e.ID, "abc")
	got, err := s.FindBySession(ctx, "abc")
	if err != nil || got.ID != e.ID {
		t.Fatalf("find = %+v, %v", got, err)
	}
	if _, err := s.FindBySession(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing err = %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestCommentAnswersBlockedErrandWithSession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x", ProjectID: "p", TargetTeam: "t"})
	setSession(t, s, e.ID, "l2-1")
	setStatus(t, s, e.ID, StatusBlocked)
	got, err := s.Comment(ctx, e.ID, ActorUser, "use the staging database")
	if err != nil || got.Status != StatusDoing {
		t.Fatalf("answer: %+v, %v", got, err)
	}

	// Without a session there is nothing to resume, so it stays a comment.
	idle := mustCreate(t, s, CreateInput{Title: "y"})
	setStatus(t, s, idle.ID, StatusBlocked)
	got, err = s.Comment(ctx, idle.ID, ActorUser, "note")
	if err != nil || got.Status != StatusBlocked {
		t.Fatalf("comment without session: %+v, %v", got, err)
	}
}

func TestBindSessionIsIdempotentAndExclusive(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x"})
	var changes int
	s.OnChange(func(Change) { changes++ })

	got, err := s.BindSession(ctx, e.ID, "s1")
	if err != nil || got.SessionID != "s1" {
		t.Fatalf("bind: %+v, %v", got, err)
	}
	if _, err := s.BindSession(ctx, e.ID, "s1"); err != nil {
		t.Fatalf("rebind same session: %v", err)
	}
	if _, err := s.BindSession(ctx, e.ID, "s2"); !errors.Is(err, ErrTransition) {
		t.Fatalf("bind other session err = %v", err)
	}
	if _, err := s.BindSession(ctx, e.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty session err = %v", err)
	}
	if changes != 2 {
		t.Fatalf("changes = %d, want 2", changes)
	}
	events, _ := s.ListEvents(ctx, e.ID, 0)
	dispatch := 0
	for _, ev := range events {
		if ev.Kind == EventDispatch {
			dispatch++
		}
	}
	if dispatch != 1 {
		t.Fatalf("dispatch events = %d, want 1", dispatch)
	}
}

func TestSetWorktreeAndStallCount(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x"})
	info := WorktreeInfo{BaseRef: "main", BaseCommit: "abc", Branch: "errand/x", Path: "/tmp/wt", State: "ready"}
	got, err := s.SetWorktree(ctx, e.ID, info, "created")
	if err != nil {
		t.Fatalf("set worktree: %v", err)
	}
	if got.BaseRef != "main" || got.BaseCommit != "abc" || got.Branch != "errand/x" || got.WorktreePath != "/tmp/wt" || got.WorktreeState != "ready" {
		t.Fatalf("worktree fields: %+v", got)
	}
	if _, err := s.SetWorktree(ctx, e.ID, WorktreeInfo{State: "bogus"}, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad state err = %v", err)
	}
	if _, err := s.SetWorktree(ctx, "missing", info, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing errand err = %v", err)
	}

	if err := s.SetStallCount(ctx, e.ID, 3); err != nil {
		t.Fatalf("stall: %v", err)
	}
	if got, _ := s.Get(ctx, e.ID); got.StallCount != 3 {
		t.Fatalf("stall count = %d", got.StallCount)
	}
	if err := s.SetStallCount(ctx, "missing", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing stall err = %v", err)
	}
}

func TestEventsKeepTimeOrderAcrossFractionLengths(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "x"})
	// After the creation event; .1 s exactly, so the old format wrote "….1Z".
	base := time.Now().UTC().Add(time.Hour).Truncate(time.Second).Add(100 * time.Millisecond)
	for i, at := range []time.Time{base, base.Add(200 * time.Microsecond)} {
		s.now = func() time.Time { return at }
		if _, err := s.AppendEvent(ctx, e.ID, ActorRunner, EventDispatch, fmt.Sprint(i), ""); err != nil {
			t.Fatal(err)
		}
	}
	events, _ := s.ListEvents(ctx, e.ID, 0)
	if got := events[len(events)-2].Body + events[len(events)-1].Body; got != "01" {
		t.Fatalf("event order = %q, want \"01\"", got)
	}
}
