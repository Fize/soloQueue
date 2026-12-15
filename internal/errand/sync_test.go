package errand

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestUpsertIsIdempotentAndTracksChanges(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	due := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	item := SyncItem{ExternalID: "t1", Title: "Renew passport", Notes: "before March", DueAt: &due, URL: "https://x/t1"}

	e, outcome, err := s.Upsert(ctx, "gtasks", item, "run")
	if err != nil || outcome != SyncCreated {
		t.Fatalf("first: %v %v", outcome, err)
	}
	if e.Status != StatusInbox || e.Origin != OriginSync || e.Source != "gtasks" || e.LastSyncedAt == nil {
		t.Fatalf("created = %+v", e)
	}
	for i := 0; i < 10; i++ {
		if _, outcome, err = s.Upsert(ctx, "gtasks", item, "run"); err != nil || outcome != SyncUnchanged {
			t.Fatalf("repeat %d: %v %v", i, outcome, err)
		}
	}
	all, _ := s.List(ctx, ListFilter{Source: "gtasks"})
	if len(all) != 1 {
		t.Fatalf("errands = %d after repeated syncs", len(all))
	}

	item.Title = "Renew passport and ID"
	if _, outcome, _ = s.Upsert(ctx, "gtasks", item, "run"); outcome != SyncUpdated {
		t.Fatalf("change outcome = %v", outcome)
	}
	// The same external id in another source is another errand.
	if _, outcome, _ = s.Upsert(ctx, "todoist", item, "run"); outcome != SyncCreated {
		t.Fatalf("other source outcome = %v", outcome)
	}
	// A todo already completed at the source is not imported.
	if _, outcome, _ = s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "t2", Title: "old", Completed: true}, "run"); outcome != SyncSkipped {
		t.Fatalf("completed import outcome = %v", outcome)
	}
	for _, bad := range []string{"local", "chat", "Bad Name", ""} {
		if _, _, err := s.Upsert(ctx, bad, item, "run"); !errors.Is(err, ErrInvalid) {
			t.Errorf("source %q err = %v", bad, err)
		}
	}
}

func TestSourceCompletionCancelsOnlyUnstartedErrands(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	waiting, _, _ := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "a", Title: "a"}, "")
	working, _, _ := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "b", Title: "b"}, "")
	setStatus(t, s, working.ID, StatusDoing)

	for _, id := range []string{"a", "b"} {
		if _, _, err := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: id, Title: id, Completed: true}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if e, _ := s.Get(ctx, waiting.ID); e.Status != StatusCancelled || e.SourceState != "completed" {
		t.Fatalf("unstarted = %s / %s", e.Status, e.SourceState)
	}
	if e, _ := s.Get(ctx, working.ID); e.Status != StatusDoing || e.SourceState != "completed" {
		t.Fatalf("in progress = %s / %s", e.Status, e.SourceState)
	}
}

func TestReconcileMarksMissingTodosRemoved(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b", "c"} {
		if _, _, err := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: id, Title: id}, ""); err != nil {
			t.Fatal(err)
		}
	}
	other, _, _ := s.Upsert(ctx, "todoist", SyncItem{ExternalID: "z", Title: "z"}, "")

	if _, err := s.Reconcile(ctx, "gtasks", nil, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty reconcile err = %v", err)
	}
	gone, err := s.Reconcile(ctx, "gtasks", []string{"a"}, "")
	if err != nil || len(gone) != 2 {
		t.Fatalf("reconcile: %d, %v", len(gone), err)
	}
	for _, e := range gone {
		if e.Status != StatusCancelled || e.SourceState != "removed" {
			t.Fatalf("gone = %+v", e)
		}
	}
	// Reconciling again changes nothing; other sources are untouched.
	if gone, _ := s.Reconcile(ctx, "gtasks", []string{"a"}, ""); len(gone) != 0 {
		t.Fatalf("second reconcile closed %d", len(gone))
	}
	if e, _ := s.Get(ctx, other.ID); e.Status != StatusInbox {
		t.Fatalf("other source = %s", e.Status)
	}
	// A todo that comes back is active again but stays cancelled.
	e, outcome, _ := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "b", Title: "b"}, "")
	if outcome != SyncUpdated || e.SourceState != "active" || e.Status != StatusCancelled {
		t.Fatalf("returned todo = %v %s %s", outcome, e.SourceState, e.Status)
	}
}
