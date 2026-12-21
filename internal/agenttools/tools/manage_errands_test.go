package tools

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

type fakeErrandSettings struct {
	hours, days []string
	err         error
}

func (f *fakeErrandSettings) ErrandWorkHours() (bool, []string, []string) {
	return true, f.hours, f.days
}

func (f *fakeErrandSettings) SetErrandWorkHours(hours, days *[]string) error {
	if f.err != nil {
		return f.err
	}
	if hours != nil {
		f.hours = *hours
	}
	if days != nil {
		f.days = *days
	}
	return nil
}

func newErrandToolFixture(t *testing.T) (Tool, *errand.Store, *fakeErrandSettings) {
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
	// An empty directory passes the project check (the Runner initializes it
	// on first start), so "plain" needs a file to stay a non-git project.
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []store.Project{{ID: "repo", Name: "Repo", Path: repo}, {ID: "plain", Name: "Plain", Path: plain}} {
		cp := p
		if err := teams.CreateProject(ctx, &cp); err != nil {
			t.Fatal(err)
		}
	}
	st := errand.NewStore(d)
	dir := &errand.Directory{Teams: teams}
	st.SetProjectChecker(dir.CheckProject)
	settings := &fakeErrandSettings{}
	tool := NewManageErrandsTool(Config{ErrandStore: st, ErrandDirectory: dir, ErrandSettings: settings})
	if tool == nil {
		t.Fatal("tool not created")
	}
	return tool, st, settings
}

func runErrandTool(t *testing.T, tool Tool, args map[string]any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	out, err := tool.Execute(context.Background(), string(raw))
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}
	return result, nil
}

func TestManageErrandsNilWithoutStore(t *testing.T) {
	if NewManageErrandsTool(Config{}) != nil {
		t.Fatal("tool created without a store")
	}
}

func TestManageErrandsAddAssignAndQueue(t *testing.T) {
	tool, st, _ := newErrandToolFixture(t)

	added, err := runErrandTool(t, tool, map[string]any{
		"action": "add", "title": "Write release notes", "project": "Repo", "team": "dev", "due": "2026-12-31",
	})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if added["status"] != "inbox" || added["project"] != "repo" || added["team"] != "Dev" || added["due"] != "2026-12-31" {
		t.Fatalf("added = %+v", added)
	}
	id := added["id"].(string)
	e, _ := st.Get(context.Background(), id)
	if e.Source != "chat" {
		t.Fatalf("source = %q", e.Source)
	}

	queued, err := runErrandTool(t, tool, map[string]any{"action": "set_status", "id": id, "status": "todo", "note": "user asked"})
	if err != nil || queued["status"] != "todo" {
		t.Fatalf("queue: %+v, %v", queued, err)
	}

	listed, err := runErrandTool(t, tool, map[string]any{"action": "list"})
	if err != nil || len(listed["errands"].([]any)) != 1 {
		t.Fatalf("list: %+v, %v", listed, err)
	}

	got, err := runErrandTool(t, tool, map[string]any{"action": "get", "id": id})
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if len(got["events"].([]any)) < 2 {
		t.Fatalf("events = %+v", got["events"])
	}
}

func TestManageErrandsRejectsBadAssignmentAndTransitions(t *testing.T) {
	tool, _, _ := newErrandToolFixture(t)

	if _, err := runErrandTool(t, tool, map[string]any{"action": "add", "title": "x", "project": "missing"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("unknown project err = %v", err)
	}
	if _, err := runErrandTool(t, tool, map[string]any{"action": "add", "title": "x", "team": "nobody"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("unknown team err = %v", err)
	}

	added, err := runErrandTool(t, tool, map[string]any{"action": "add", "title": "x", "project": "plain", "team": "Dev"})
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	// A project that is not a git repository cannot host errand work.
	if _, err := runErrandTool(t, tool, map[string]any{"action": "set_status", "id": added["id"], "status": "todo"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("queue non-git err = %v", err)
	}
	// The interactive L1 acts as the user and cannot mark work started.
	if _, err := runErrandTool(t, tool, map[string]any{"action": "set_status", "id": added["id"], "status": "doing"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("doing err = %v", err)
	}
	if _, err := runErrandTool(t, tool, map[string]any{"action": "fly"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("unknown action err = %v", err)
	}
}

func TestManageErrandsUpdateAndComment(t *testing.T) {
	tool, _, _ := newErrandToolFixture(t)
	added, _ := runErrandTool(t, tool, map[string]any{"action": "add", "title": "x"})
	id := added["id"]

	updated, err := runErrandTool(t, tool, map[string]any{"action": "update", "id": id, "title": "renamed", "priority": 3, "due": "none"})
	if err != nil || updated["title"] != "renamed" || updated["priority"] != float64(3) {
		t.Fatalf("update: %+v, %v", updated, err)
	}
	commented, err := runErrandTool(t, tool, map[string]any{"action": "comment", "id": id, "comment": "remember the changelog"})
	if err != nil || commented["status"] != "inbox" {
		t.Fatalf("comment: %+v, %v", commented, err)
	}
}

func TestManageErrandsWorkHours(t *testing.T) {
	tool, _, settings := newErrandToolFixture(t)
	got, err := runErrandTool(t, tool, map[string]any{"action": "set_work_hours", "work_hours": []string{"09:00-18:00"}})
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if hours := got["work_hours"].([]any); len(hours) != 1 || hours[0] != "09:00-18:00" {
		t.Fatalf("hours = %+v", got)
	}
	if len(settings.hours) != 1 {
		t.Fatalf("settings not updated: %+v", settings)
	}
	if _, err := runErrandTool(t, tool, map[string]any{"action": "set_work_hours"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("empty set err = %v", err)
	}
	settings.err = errors.New("work_hours: bad")
	if _, err := runErrandTool(t, tool, map[string]any{"action": "set_work_hours", "work_days": []string{"x"}}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("invalid hours err = %v", err)
	}
}
