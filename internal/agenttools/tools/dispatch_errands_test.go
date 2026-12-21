package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

func newDispatchFixture(t *testing.T) (Tool, *errand.Store) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "errands.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	teams := store.NewStore(t.TempDir(), t.TempDir(), d)
	ctx := context.Background()
	if err := teams.CreateTeam(ctx, &store.Team{Name: "Dev"}); err != nil {
		t.Fatal(err)
	}
	if err := teams.CreateAgent(ctx, &store.Agent{Name: "lead", TeamName: "Dev", IsLeader: true, SystemPrompt: "lead"}); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
	if err := teams.CreateProject(ctx, &store.Project{ID: "repo", Name: "Repo", Path: repo}); err != nil {
		t.Fatal(err)
	}
	st := errand.NewStore(d)
	dir := &errand.Directory{Teams: teams}
	st.SetProjectChecker(dir.CheckProject)
	return NewDispatchErrandsTool(st, dir, "run-1"), st
}

func runDispatch(t *testing.T, tool Tool, args map[string]any) (string, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	return tool.Execute(context.Background(), string(raw))
}

func TestDispatchTriage(t *testing.T) {
	tool, st := newDispatchFixture(t)
	ctx := context.Background()
	e, _ := st.Create(ctx, errand.CreateInput{Title: "Add login"})

	if _, err := runDispatch(t, tool, map[string]any{"action": "triage", "id": e.ID, "project": "Repo", "team": "nobody"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("unknown team err = %v", err)
	}
	if _, err := runDispatch(t, tool, map[string]any{"action": "triage", "id": e.ID, "project": "Repo", "team": "dev"}); err != nil {
		t.Fatal(err)
	}
	got, _ := st.Get(ctx, e.ID)
	if got.Status != errand.StatusTodo || got.ProjectID != "repo" || got.TargetTeam != "Dev" {
		t.Fatalf("triaged = %+v", got)
	}
	events, _ := st.ListEvents(ctx, e.ID, 0)
	if last := events[len(events)-1]; last.Actor != errand.ActorDispatcher {
		t.Fatalf("last event = %+v", last)
	}
	// Only inbox errands are triaged.
	if _, err := runDispatch(t, tool, map[string]any{"action": "triage", "id": e.ID, "project": "repo", "team": "Dev"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("second triage err = %v", err)
	}
}

func TestDispatchTriageWithParts(t *testing.T) {
	tool, st := newDispatchFixture(t)
	ctx := context.Background()
	e, _ := st.Create(ctx, errand.CreateInput{Title: "Launch", Notes: "site and docs", Priority: 2})

	if _, err := runDispatch(t, tool, map[string]any{"action": "triage", "id": e.ID, "project": "repo", "team": "Dev",
		"parts": []map[string]string{{"title": "only one"}}}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("one part err = %v", err)
	}
	if _, err := runDispatch(t, tool, map[string]any{"action": "triage", "id": e.ID, "project": "repo", "team": "Dev",
		"parts": []map[string]string{{"title": "Site"}, {"title": "Docs", "team": "nobody"}}}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("unknown part team err = %v", err)
	}
	if all, _ := st.List(ctx, errand.ListFilter{}); len(all) != 1 {
		t.Fatalf("a rejected split wrote %d errands", len(all))
	}

	args := map[string]any{"action": "triage", "id": e.ID, "project": "Repo", "team": "dev",
		"parts": []map[string]string{{"title": "Site", "notes": "landing page"}, {"title": "Docs", "notes": "API reference"}}}
	out, err := runDispatch(t, tool, args)
	if err != nil || !strings.Contains(out, "Split into 2 queued errands") {
		t.Fatalf("split: %q, %v", out, err)
	}
	if got, _ := st.Get(ctx, e.ID); got.Status != errand.StatusSplit {
		t.Fatalf("parent status = %s", got.Status)
	}
	parts, _ := st.Parts(ctx, e.ID)
	if len(parts) != 2 {
		t.Fatalf("parts = %d", len(parts))
	}
	for _, c := range parts {
		if c.Status != errand.StatusTodo || c.ProjectID != "repo" || c.TargetTeam != "Dev" || c.Priority != 2 || !strings.Contains(c.Notes, "site and docs") {
			t.Fatalf("part = %+v", c)
		}
	}
	// A retried pass gets the same parts back and writes nothing.
	again, err := runDispatch(t, tool, args)
	if err != nil || !strings.Contains(again, "Already split") || !strings.Contains(again, parts[0].ID) {
		t.Fatalf("repeat: %q, %v", again, err)
	}
	if all, _ := st.List(ctx, errand.ListFilter{}); len(all) != 3 {
		t.Fatalf("errands = %d after a repeated triage", len(all))
	}
	// The old action name still works.
	other, _ := st.Create(ctx, errand.CreateInput{Title: "Two things"})
	if _, err := runDispatch(t, tool, map[string]any{"action": "split", "id": other.ID, "project": "repo", "team": "Dev",
		"parts": []map[string]string{{"title": "a"}, {"title": "b"}}}); err != nil {
		t.Fatal(err)
	}
}

func TestDispatchAnswerAndEscalate(t *testing.T) {
	tool, st := newDispatchFixture(t)
	ctx := context.Background()
	inbox, _ := st.Create(ctx, errand.CreateInput{Title: "Buy a domain"})
	// A blocked errand without a session cannot be answered, only escalated.
	if _, err := runDispatch(t, tool, map[string]any{"action": "answer", "id": inbox.ID, "text": "x"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("answer inbox err = %v", err)
	}
	if _, err := runDispatch(t, tool, map[string]any{"action": "escalate", "id": inbox.ID, "text": "Which registrar and budget?"}); err != nil {
		t.Fatal(err)
	}
	got, _ := st.Get(ctx, inbox.ID)
	if got.Status != errand.StatusWaitingUser {
		t.Fatalf("status = %s", got.Status)
	}
	events, _ := st.ListEvents(ctx, inbox.ID, 0)
	var asked bool
	for _, ev := range events {
		if ev.Kind == errand.EventQuestion && ev.Actor == errand.ActorDispatcher && ev.RunID == "run-1" {
			asked = true
		}
	}
	if !asked {
		t.Fatalf("question not recorded: %+v", events)
	}
	if _, err := runDispatch(t, tool, map[string]any{"action": "escalate", "id": inbox.ID, "text": "  "}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("empty escalate err = %v", err)
	}
	if _, err := runDispatch(t, tool, map[string]any{"action": "get", "id": "missing"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("missing err = %v", err)
	}
}
