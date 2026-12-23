package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

func newErrandMux(t *testing.T) (*Mux, *errand.Store) {
	t.Helper()
	tempDir := t.TempDir()
	sdb, err := db.Open(filepath.Join(tempDir, "soloqueue.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = sdb.Close() })
	teams := store.NewStore(t.TempDir(), t.TempDir(), sdb)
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
	st := errand.NewStore(sdb)
	dir := &errand.Directory{Teams: teams}
	st.SetProjectChecker(dir.CheckProject)

	cfgSvc, err := config.New(tempDir)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	mux := NewMux(tempDir, nil, WithErrands(st, dir), WithTeamStore(teams), WithSharedDB(sdb), WithConfigService(cfgSvc))
	t.Cleanup(func() { _ = mux.Close() })
	return mux, st
}

func doErrandRequest(t *testing.T, mux *Mux, method, target string, body any) (int, map[string]any) {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, newLocalhostRequest(method, target, reader))
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestErrandAPILifecycle(t *testing.T) {
	mux, _ := newErrandMux(t)

	code, out := doErrandRequest(t, mux, http.MethodPost, "/api/errands", map[string]any{"title": "   "})
	if code != http.StatusBadRequest {
		t.Fatalf("empty title: %d %v", code, out)
	}
	code, out = doErrandRequest(t, mux, http.MethodPost, "/api/errands", map[string]any{"title": "x", "target_team": "nobody"})
	if code != http.StatusBadRequest {
		t.Fatalf("unknown team: %d %v", code, out)
	}

	code, out = doErrandRequest(t, mux, http.MethodPost, "/api/errands", map[string]any{
		"title": "Ship it", "project_id": "Repo", "target_team": "dev", "status": "todo",
	})
	if code != http.StatusCreated {
		t.Fatalf("create: %d %v", code, out)
	}
	created := out["errand"].(map[string]any)
	id := created["id"].(string)
	if created["status"] != "todo" || created["project_id"] != "repo" || created["target_team"] != "Dev" {
		t.Fatalf("created = %v", created)
	}

	code, out = doErrandRequest(t, mux, http.MethodGet, "/api/errands?status=todo", nil)
	if code != http.StatusOK || len(out["errands"].([]any)) != 1 {
		t.Fatalf("list todo: %d %v", code, out)
	}
	code, _ = doErrandRequest(t, mux, http.MethodGet, "/api/errands?status=bogus", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("bogus filter: %d", code)
	}

	code, out = doErrandRequest(t, mux, http.MethodPut, "/api/errands/"+id, map[string]any{"title": "Ship it now", "due_at": "2026-12-31T10:00:00Z"})
	if code != http.StatusOK || out["errand"].(map[string]any)["due_at"] == nil {
		t.Fatalf("update: %d %v", code, out)
	}
	code, out = doErrandRequest(t, mux, http.MethodPut, "/api/errands/"+id, map[string]any{"due_at": nil})
	if code != http.StatusOK || out["errand"].(map[string]any)["due_at"] != nil {
		t.Fatalf("clear due: %d %v", code, out)
	}

	// Users cannot start work; that is the Runner's job.
	code, _ = doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+id+"/status", map[string]any{"to": "doing"})
	if code != http.StatusConflict {
		t.Fatalf("doing: %d", code)
	}
	code, out = doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+id+"/status", map[string]any{"to": "paused", "note": "later"})
	if code != http.StatusOK || out["errand"].(map[string]any)["status"] != "paused" {
		t.Fatalf("pause: %d %v", code, out)
	}

	code, _ = doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+id+"/comments", map[string]any{"body": "note"})
	if code != http.StatusOK {
		t.Fatalf("comment: %d", code)
	}
	code, out = doErrandRequest(t, mux, http.MethodGet, "/api/errands/"+id, nil)
	if code != http.StatusOK || len(out["events"].([]any)) < 4 {
		t.Fatalf("get: %d %v", code, out)
	}

	code, _ = doErrandRequest(t, mux, http.MethodDelete, "/api/errands/"+id, nil)
	if code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
	code, _ = doErrandRequest(t, mux, http.MethodGet, "/api/errands/"+id, nil)
	if code != http.StatusNotFound {
		t.Fatalf("get deleted: %d", code)
	}
}

func TestErrandSettingsAPI(t *testing.T) {
	mux, _ := newErrandMux(t)
	code, out := doErrandRequest(t, mux, http.MethodGet, "/api/errands/settings", nil)
	if code != http.StatusOK || out["maxParallel"] != float64(2) {
		t.Fatalf("get: %d %v", code, out)
	}
	code, out = doErrandRequest(t, mux, http.MethodPut, "/api/errands/settings", map[string]any{"workHours": []string{"bad"}})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid: %d %v", code, out)
	}
	code, out = doErrandRequest(t, mux, http.MethodPut, "/api/errands/settings", map[string]any{
		"enabled": true, "workHours": []string{"09:00-18:00"}, "workDays": []string{"mon", "tue"},
	})
	if code != http.StatusOK || out["enabled"] != true || len(out["workDays"].([]any)) != 2 {
		t.Fatalf("update: %d %v", code, out)
	}
}

func TestErrandAPIUnavailable(t *testing.T) {
	mux := NewMux(t.TempDir(), nil)
	defer mux.Close()
	code, _ := doErrandRequest(t, mux, http.MethodGet, "/api/errands", nil)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d", code)
	}
}

func TestTakeOverErrandOnUserInput(t *testing.T) {
	mux, st := newErrandMux(t)
	ctx := context.Background()
	start := func(title string) *errand.Errand {
		t.Helper()
		e, err := st.Create(ctx, errand.CreateInput{Title: title, ProjectID: "repo", TargetTeam: "Dev"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.Transition(ctx, e.ID, errand.StatusTodo, errand.ActorUser, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Transition(ctx, e.ID, errand.StatusDoing, errand.ActorRunner, ""); err != nil {
			t.Fatal(err)
		}
		if e, err = st.BindSession(ctx, e.ID, "s-"+title); err != nil {
			t.Fatal(err)
		}
		return e
	}

	running := start("a")
	if !mux.takeOverErrand(ctx, "l2:"+running.SessionID) {
		t.Fatal("automatic work should be reported as running")
	}
	if e, _ := st.Get(ctx, running.ID); e.Status != errand.StatusTakeover {
		t.Fatalf("status = %s", e.Status)
	}
	// Already taken over: an ordinary conversation, nothing to stop.
	if mux.takeOverErrand(ctx, "l2:"+running.SessionID) {
		t.Fatal("a taken-over errand has no automatic work to stop")
	}

	// A blocked errand is taken over too, but has no turn in flight.
	blocked := start("b")
	if _, err := st.Transition(ctx, blocked.ID, errand.StatusBlocked, errand.ActorAgent, ""); err != nil {
		t.Fatal(err)
	}
	if mux.takeOverErrand(ctx, "l2:"+blocked.SessionID) {
		t.Fatal("blocked work has no turn to stop")
	}
	if e, _ := st.Get(ctx, blocked.ID); e.Status != errand.StatusTakeover {
		t.Fatalf("blocked status = %s", e.Status)
	}

	// Ordinary sessions are untouched.
	if mux.takeOverErrand(ctx, "l2:unrelated") || mux.takeOverErrand(ctx, "l1") {
		t.Fatal("non-errand sessions must not be affected")
	}
}

func TestErrandGitActions(t *testing.T) {
	// Set for the whole process: the merge endpoint commits too, and CI
	// machines have no git identity.
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@e.x",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@e.x",
		"GIT_CONFIG_GLOBAL": os.DevNull,
	} {
		t.Setenv(k, v)
	}
	mux, st := newErrandMux(t)
	ctx := context.Background()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(bytes.TrimSpace(out))
	}
	repo := t.TempDir()
	run(repo, "init", "-q", "-b", "main")
	run(repo, "commit", "-q", "--allow-empty", "-m", "init")
	if err := mux.teamstore.CreateProject(ctx, &store.Project{ID: "git", Name: "Git", Path: repo}); err != nil {
		t.Fatal(err)
	}
	worktrees := errand.NewWorktrees(t.TempDir())
	mux.errandWorktrees = worktrees

	e, err := st.Create(ctx, errand.CreateInput{Title: "Ship it", ProjectID: "git", TargetTeam: "Dev"})
	if err != nil {
		t.Fatal(err)
	}
	code, out := doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+e.ID+"/merge", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("merge before start: %d %v", code, out)
	}

	info, _, err := worktrees.Prepare(ctx, e, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetWorktree(ctx, e.ID, info, ""); err != nil {
		t.Fatal(err)
	}
	run(info.Path, "commit", "-q", "--allow-empty", "-m", "work")
	setDoing := func() {
		if _, err := st.Transition(ctx, e.ID, errand.StatusTodo, errand.ActorUser, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Transition(ctx, e.ID, errand.StatusDoing, errand.ActorRunner, ""); err != nil {
			t.Fatal(err)
		}
	}
	setDoing()

	// Work in flight: no merge, no cleanup.
	if code, _ := doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+e.ID+"/merge", nil); code != http.StatusConflict {
		t.Fatalf("merge while doing: %d", code)
	}
	if code, _ := doErrandRequest(t, mux, http.MethodDelete, "/api/errands/"+e.ID+"/worktree", nil); code != http.StatusConflict {
		t.Fatalf("remove while doing: %d", code)
	}

	// Push needs a remote.
	if code, _ := doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+e.ID+"/push", nil); code != http.StatusBadRequest {
		t.Fatalf("push without remote: %d", code)
	}
	bare := t.TempDir()
	run(bare, "init", "-q", "--bare")
	run(repo, "remote", "add", "origin", bare)
	if code, out := doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+e.ID+"/push", nil); code != http.StatusOK {
		t.Fatalf("push: %d %v", code, out)
	}
	run(bare, "rev-parse", "--verify", "refs/heads/"+info.Branch)

	if _, err := st.Transition(ctx, e.ID, errand.StatusDone, errand.ActorAgent, ""); err != nil {
		t.Fatal(err)
	}
	code, out = doErrandRequest(t, mux, http.MethodPost, "/api/errands/"+e.ID+"/merge", nil)
	if code != http.StatusOK {
		t.Fatalf("merge: %d %v", code, out)
	}
	merged := out["errand"].(map[string]any)
	if merged["worktree_state"] != "removed" {
		t.Fatalf("worktree after merge = %v", merged["worktree_state"])
	}
	if run(repo, "rev-parse", "main") == info.BaseCommit {
		t.Fatal("main did not move")
	}
	// Removing an already removed worktree is a no-op.
	if code, _ := doErrandRequest(t, mux, http.MethodDelete, "/api/errands/"+e.ID+"/worktree", nil); code != http.StatusOK {
		t.Fatalf("second remove: %d", code)
	}
}
