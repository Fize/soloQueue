package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
