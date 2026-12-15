package tools

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
)

// newReportFixture returns a doing errand with a worktree and its tool, whose
// delivery check returns *deliverErr.
func newReportFixture(t *testing.T) (*reportErrandTool, *errand.Store, string, *error) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "errands.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	s := errand.NewStore(d)
	ctx := context.Background()
	e, err := s.Create(ctx, errand.CreateInput{Title: "x", ProjectID: "p", TargetTeam: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, e.ID, errand.StatusTodo, errand.ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, e.ID, errand.StatusDoing, errand.ActorRunner, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetWorktree(ctx, e.ID, errand.WorktreeInfo{BaseCommit: "base", Branch: "errand/x", Path: "/wt", State: "ready"}, ""); err != nil {
		t.Fatal(err)
	}
	var deliverErr error
	tool := NewReportErrandTool(s, e.ID).(*reportErrandTool)
	tool.delivered = func(_ context.Context, path, base string) error {
		if path != "/wt" || base != "base" {
			t.Errorf("delivery check got %s %s", path, base)
		}
		return deliverErr
	}
	return tool, s, e.ID, &deliverErr
}

func lastEvent(t *testing.T, s *errand.Store, id string) errand.Event {
	t.Helper()
	events, err := s.ListEvents(context.Background(), id, 0)
	if err != nil || len(events) == 0 {
		t.Fatalf("events: %v", err)
	}
	return events[len(events)-1]
}

func TestReportErrandProgress(t *testing.T) {
	tool, s, id, _ := newReportFixture(t)
	if _, err := tool.Execute(context.Background(), `{"action":"progress","summary":"wrote the parser"}`); err != nil {
		t.Fatal(err)
	}
	ev := lastEvent(t, s, id)
	if ev.Kind != errand.EventProgress || ev.Actor != errand.ActorAgent || ev.Body != "wrote the parser" {
		t.Fatalf("event = %+v", ev)
	}
}

func TestReportErrandDoneRequiresDelivery(t *testing.T) {
	tool, s, id, deliverErr := newReportFixture(t)
	ctx := context.Background()
	*deliverErr = errors.New("the worktree has uncommitted changes")
	_, err := tool.Execute(ctx, `{"action":"done","summary":"finished"}`)
	if !errors.Is(err, ErrInvalidArgs) || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("undelivered err = %v", err)
	}
	if e, _ := s.Get(ctx, id); e.Status != errand.StatusDoing {
		t.Fatalf("status = %s", e.Status)
	}
	if ev := lastEvent(t, s, id); !strings.HasPrefix(ev.Body, errand.DoneRejectedPrefix) {
		t.Fatalf("rejection not recorded: %+v", ev)
	}

	*deliverErr = nil
	msg, err := tool.Execute(ctx, `{"action":"done","summary":"finished"}`)
	if err != nil || !strings.Contains(msg, "errand/x") {
		t.Fatalf("done: %q, %v", msg, err)
	}
	if e, _ := s.Get(ctx, id); e.Status != errand.StatusDone {
		t.Fatalf("status = %s", e.Status)
	}
	// Finished errands accept no more reports.
	if _, err := tool.Execute(ctx, `{"action":"progress","summary":"more"}`); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("progress after done err = %v", err)
	}
}

func TestReportErrandBlockedRecordsQuestion(t *testing.T) {
	tool, s, id, _ := newReportFixture(t)
	ctx := context.Background()
	if _, err := tool.Execute(ctx, `{"action":"blocked","summary":"Which database should I use?"}`); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Get(ctx, id); e.Status != errand.StatusBlocked {
		t.Fatalf("status = %s", e.Status)
	}
	events, _ := s.ListEvents(ctx, id, 0)
	var asked bool
	for _, ev := range events {
		if ev.Kind == errand.EventQuestion && ev.Body == "Which database should I use?" {
			asked = true
		}
	}
	if !asked {
		t.Fatalf("question not recorded: %+v", events)
	}
	// Outside doing (for example after a takeover) only the user changes status.
	if _, err := tool.Execute(ctx, `{"action":"done","summary":"x"}`); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("done while blocked err = %v", err)
	}
}

func TestReportErrandRejectsBadInput(t *testing.T) {
	tool, _, _, _ := newReportFixture(t)
	ctx := context.Background()
	for _, raw := range []string{`{`, `{"action":"progress","summary":"  "}`, `{"action":"delete","summary":"x"}`} {
		if _, err := tool.Execute(ctx, raw); !errors.Is(err, ErrInvalidArgs) {
			t.Errorf("%s: err = %v", raw, err)
		}
	}
}
