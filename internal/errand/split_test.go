package errand

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func twoParts() DecomposeInput {
	return DecomposeInput{ProjectID: "p", TargetTeam: "Dev", RunID: "run", Parts: []Part{
		{Title: "Site", Notes: "landing page"},
		{Title: "Docs", Notes: "API reference", TargetTeam: "Writers"},
	}}
}

func TestDecomposeWritesQueuedPartsOnce(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e, _, err := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "t1", Title: "Launch", Notes: "site and docs"}, "sync")
	if err != nil {
		t.Fatal(err)
	}
	var changes []Change
	s.OnChange(func(c Change) { changes = append(changes, c) })

	parent, parts, created, err := s.Decompose(ctx, e.ID, twoParts())
	if err != nil || !created {
		t.Fatalf("decompose: %v created=%v", err, created)
	}
	if parent.Status != StatusSplit || parent.Source != "gtasks" || parent.ExternalID != "t1" {
		t.Fatalf("parent = %+v", parent)
	}
	if len(parts) != 2 || parts[0].Title != "Site" || parts[1].Title != "Docs" {
		t.Fatalf("parts = %+v", parts)
	}
	for _, p := range parts {
		if p.Status != StatusTodo || p.ParentID != e.ID || p.Origin != OriginAgent || p.ProjectID != "p" {
			t.Fatalf("part = %+v", p)
		}
		if !strings.Contains(p.Notes, "site and docs") || !strings.Contains(p.Notes, `"Launch"`) {
			t.Fatalf("part notes lack the whole errand: %q", p.Notes)
		}
	}
	if parts[0].TargetTeam != "Dev" || parts[1].TargetTeam != "Writers" {
		t.Fatalf("teams = %s, %s", parts[0].TargetTeam, parts[1].TargetTeam)
	}
	if !strings.Contains(parts[0].Notes, "- Docs") || strings.Contains(parts[0].Notes, "- Site") {
		t.Fatalf("part 1 should list the other part only: %q", parts[0].Notes)
	}
	if len(changes) != 3 {
		t.Fatalf("changes = %+v", changes)
	}

	// Repeating it, as a retried pass would, changes nothing.
	again := twoParts()
	again.Parts = append(again.Parts, Part{Title: "Extra"})
	_, parts2, created, err := s.Decompose(ctx, e.ID, again)
	if err != nil || created || len(parts2) != 2 || parts2[0].ID != parts[0].ID {
		t.Fatalf("repeat: %v created=%v parts=%d", err, created, len(parts2))
	}
	all, _ := s.List(ctx, ListFilter{})
	if len(all) != 3 {
		t.Fatalf("errands = %d after a repeated split", len(all))
	}
	// A sync of the same todo still finds the split errand.
	if got, outcome, err := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "t1", Title: "Launch", Notes: "site and docs"}, "sync"); err != nil || outcome != SyncUnchanged || got.ID != e.ID {
		t.Fatalf("resync: %v %v", outcome, err)
	}
	// Parts are never split again, even back in the inbox.
	setStatus(t, s, parts[0].ID, StatusInbox)
	if _, _, _, err := s.Decompose(ctx, parts[0].ID, twoParts()); !errors.Is(err, ErrTransition) {
		t.Fatalf("nested split err = %v", err)
	}
}

func TestDecomposeIsAllOrNothing(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	s.SetProjectChecker(func(_ context.Context, project string) error {
		if project == "bad" {
			return errors.New("not a git repository")
		}
		return nil
	})
	e := mustCreate(t, s, CreateInput{Title: "Launch"})
	in := twoParts()
	in.Parts[1].ProjectID = "bad"
	if _, _, _, err := s.Decompose(ctx, e.ID, in); !errors.Is(err, ErrTransition) {
		t.Fatalf("bad project err = %v", err)
	}
	dup := twoParts()
	dup.Parts[1].Title = " site "
	if _, _, _, err := s.Decompose(ctx, e.ID, dup); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate titles err = %v", err)
	}
	if _, _, _, err := s.Decompose(ctx, e.ID, DecomposeInput{ProjectID: "p", TargetTeam: "Dev", Parts: []Part{{Title: "one"}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("one part err = %v", err)
	}
	all, _ := s.List(ctx, ListFilter{})
	if len(all) != 1 || all[0].Status != StatusInbox {
		t.Fatalf("a failed split left %d errands, parent %s", len(all), all[0].Status)
	}
	// The only way into split is Decompose.
	if _, err := s.Transition(ctx, e.ID, StatusSplit, ActorDispatcher, ""); !errors.Is(err, ErrTransition) {
		t.Fatalf("direct split err = %v", err)
	}
}

func TestSplitErrandFollowsItsParts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "Launch"})
	_, parts, _, err := s.Decompose(ctx, e.ID, twoParts())
	if err != nil {
		t.Fatal(err)
	}
	// Done needs every part closed.
	if _, err := s.Transition(ctx, e.ID, StatusDone, ActorUser, ""); !errors.Is(err, ErrTransition) {
		t.Fatalf("early done err = %v", err)
	}
	if err := s.Delete(ctx, e.ID); !errors.Is(err, ErrTransition) {
		t.Fatalf("delete split err = %v", err)
	}

	setStatus(t, s, parts[0].ID, StatusDoing)
	if _, err := s.Transition(ctx, parts[0].ID, StatusDone, ActorAgent, "shipped"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, e.ID); got.Status != StatusSplit {
		t.Fatalf("parent after one part = %s", got.Status)
	}
	if _, err := s.Transition(ctx, parts[1].ID, StatusCancelled, ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, e.ID)
	if got.Status != StatusDone {
		t.Fatalf("parent after all parts = %s", got.Status)
	}
	// The split errand itself is never reworked; its parts are.
	if _, err := s.Transition(ctx, e.ID, StatusTodo, ActorUser, ""); !errors.Is(err, ErrTransition) {
		t.Fatalf("rework parent err = %v", err)
	}
	if _, err := s.Transition(ctx, parts[0].ID, StatusTodo, ActorUser, "again"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, e.ID); got.Status != StatusSplit {
		t.Fatalf("parent after a part reopened = %s", got.Status)
	}
	if err := s.Delete(ctx, e.ID); !errors.Is(err, ErrTransition) {
		t.Fatalf("delete parent with parts err = %v", err)
	}
}

func TestCancellingSplitErrandCancelsOpenParts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "Launch"})
	_, parts, _, _ := s.Decompose(ctx, e.ID, twoParts())
	setStatus(t, s, parts[0].ID, StatusDone)
	setStatus(t, s, parts[1].ID, StatusDoing)

	// Only the user cancels a split errand with open parts.
	if _, err := s.Transition(ctx, e.ID, StatusCancelled, ActorSync, ""); !errors.Is(err, ErrTransition) {
		t.Fatalf("sync cancel err = %v", err)
	}
	var changed []string
	s.OnChange(func(c Change) { changed = append(changed, c.ErrandID+":"+string(c.Status)) })
	if _, err := s.Transition(ctx, e.ID, StatusCancelled, ActorUser, ""); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get(ctx, parts[0].ID); p.Status != StatusDone {
		t.Fatalf("done part = %s", p.Status)
	}
	if p, _ := s.Get(ctx, parts[1].ID); p.Status != StatusCancelled {
		t.Fatalf("open part = %s", p.Status)
	}
	if len(changed) != 2 || changed[0] != parts[1].ID+":cancelled" {
		t.Fatalf("changes = %v", changed)
	}
}

func TestSourceGoneReachesParts(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e, _, _ := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "t1", Title: "Launch"}, "sync")
	_, parts, _, _ := s.Decompose(ctx, e.ID, twoParts())
	setStatus(t, s, parts[1].ID, StatusDoing)

	if _, _, err := s.Upsert(ctx, "gtasks", SyncItem{ExternalID: "t1", Title: "Launch", Completed: true}, "sync"); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get(ctx, parts[0].ID); p.Status != StatusCancelled {
		t.Fatalf("unstarted part = %s", p.Status)
	}
	if p, _ := s.Get(ctx, parts[1].ID); p.Status != StatusDoing {
		t.Fatalf("running part = %s", p.Status)
	}
	if got, _ := s.Get(ctx, e.ID); got.Status != StatusSplit || got.SourceState != "completed" {
		t.Fatalf("parent = %s / %s", got.Status, got.SourceState)
	}
	// When the running part finishes, the split errand closes.
	if _, err := s.Transition(ctx, parts[1].ID, StatusDone, ActorAgent, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get(ctx, e.ID); got.Status != StatusDone {
		t.Fatalf("parent = %s", got.Status)
	}
}

func TestDeletingAllPartsCancelsSplitErrand(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	e := mustCreate(t, s, CreateInput{Title: "Launch"})
	_, parts, _, _ := s.Decompose(ctx, e.ID, twoParts())
	for _, p := range parts {
		if err := s.Delete(ctx, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Get(ctx, e.ID); got.Status != StatusCancelled {
		t.Fatalf("parent = %s", got.Status)
	}
}
