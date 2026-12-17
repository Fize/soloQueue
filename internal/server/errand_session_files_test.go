package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

func TestHTTPListFilesAllowsErrandWorktree(t *testing.T) {
	workDir := t.TempDir()
	wt := filepath.Join(workDir, "worktrees", "proj", "errand-1")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}

	mux := NewMux(workDir, nil)
	defer mux.Close()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, newLocalhostRequest(http.MethodGet, "/api/files/list?dir="+url.QueryEscape(wt), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
	var files []FileInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &files); err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "main.go" {
		t.Fatalf("files=%+v", files)
	}

	// Siblings of the worktree root under the work directory stay private.
	other := filepath.Join(workDir, "logs")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, newLocalhostRequest(http.MethodGet, "/api/files/list?dir="+url.QueryEscape(other), nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("logs dir status=%d, want 403", rec.Code)
	}
}

func TestListSessionsErrandSessionFallsBackToProjectAfterWorktreeRemoval(t *testing.T) {
	workDir := t.TempDir()
	sdb, err := db.Open(filepath.Join(t.TempDir(), "soloqueue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sdb.Close() })
	teams := store.NewStore(t.TempDir(), t.TempDir(), sdb)
	repo := t.TempDir()
	if err := teams.CreateProject(context.Background(), &store.Project{ID: "proj", Name: "Proj", Path: repo}); err != nil {
		t.Fatal(err)
	}

	live := filepath.Join(workDir, "worktrees", "proj", "live")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(workDir, "worktrees", "proj", "gone")
	unrelated := filepath.Join(t.TempDir(), "missing-checkout")
	for id, dir := range map[string]string{"live": live, "gone": gone, "plain": unrelated} {
		if err := session.SaveMeta(workDir, id, &session.SessionMeta{Group: "Dev", ProjectID: "proj", WorkDir: dir}); err != nil {
			t.Fatal(err)
		}
	}

	mux := &Mux{workDir: workDir, teamstore: teams}
	rec := httptest.NewRecorder()
	mux.handleListSessions(rec, httptest.NewRequest(http.MethodGet, "/api/sessions", nil))
	var resp struct {
		Sessions []struct {
			ID           string `json:"id"`
			ProjectPath  string `json:"project_path"`
			CheckoutPath string `json:"checkout_path"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	checkout := map[string]string{}
	for _, s := range resp.Sessions {
		got[s.ID] = s.ProjectPath
		checkout[s.ID] = s.CheckoutPath
	}
	want := map[string]string{"l2:live": live, "l2:gone": repo, "l2:plain": unrelated}
	for id, path := range want {
		if got[id] != path {
			t.Errorf("%s project_path=%q, want %q", id, got[id], path)
		}
	}
	// Only a live worktree offers the project checkout as a second root.
	wantCheckout := map[string]string{"l2:live": repo, "l2:gone": "", "l2:plain": ""}
	for id, path := range wantCheckout {
		if checkout[id] != path {
			t.Errorf("%s checkout_path=%q, want %q", id, checkout[id], path)
		}
	}
}

func TestPathUnderResolvesSymlinks(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	inside := filepath.Join(real, "proj", "e1")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		root, path string
		want       bool
	}{
		{link, inside, true},                                   // root through a symlink
		{real, filepath.Join(link, "proj", "e1"), true},        // path through a symlink
		{link, filepath.Join(real, "proj", "gone"), true},      // removed path, parent resolves
		{link, link, false},                                    // the root itself
		{link, filepath.Join(t.TempDir(), "elsewhere"), false}, // outside
	} {
		if got := pathUnder(c.root, c.path); got != c.want {
			t.Errorf("pathUnder(%q, %q) = %v, want %v", c.root, c.path, got, c.want)
		}
	}
}
