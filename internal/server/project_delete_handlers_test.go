package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	sqlitedb "github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

type projectDeleteFixture struct {
	mux     *Mux
	workDir string
	teams   *store.Store
	l2      *session.L2SessionStore
}

func newProjectDeleteFixture(t *testing.T) *projectDeleteFixture {
	t.Helper()
	workDir := t.TempDir()
	db, err := sqlitedb.Open(filepath.Join(workDir, "soloqueue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	teams := store.NewStore(filepath.Join(workDir, "groups"), filepath.Join(workDir, "agents"), db)
	l2 := session.NewL2SessionStore(nil, workDir, nil)
	mux := NewMux(workDir, nil, WithTeamStore(teams), WithL2SessionStore(l2))
	t.Cleanup(func() { _ = mux.Close() })
	return &projectDeleteFixture{mux: mux, workDir: workDir, teams: teams, l2: l2}
}

func (f *projectDeleteFixture) addProject(t *testing.T, id, path string) {
	t.Helper()
	if err := f.teams.CreateProject(context.Background(), &store.Project{ID: id, Name: id, Path: path}); err != nil {
		t.Fatal(err)
	}
}

// addDiskSession persists a session that is not loaded in memory, the state
// every session is in after a restart.
func (f *projectDeleteFixture) addDiskSession(t *testing.T, id, group, workDir string) {
	t.Helper()
	if err := session.SaveMeta(f.workDir, id, &session.SessionMeta{Group: group, WorkDir: workDir}); err != nil {
		t.Fatal(err)
	}
}

// addLiveSession creates an in-memory session that has been used (it has a
// timeline directory), as after sending a message.
func (f *projectDeleteFixture) addLiveSession(t *testing.T, id, group, workDir string) {
	t.Helper()
	info, err := f.l2.Create(context.Background(), id, group, "", workDir)
	if err != nil {
		t.Fatal(err)
	}
	f.addDiskSession(t, id, group, info.WorkDir)
}

func (f *projectDeleteFixture) timelineExists(id string) bool {
	_, err := os.Stat(filepath.Join(f.workDir, "logs", "timelines", "l2-"+id))
	return err == nil
}

func TestDeleteProjectRemovesItsSessions(t *testing.T) {
	f := newProjectDeleteFixture(t)
	appDir, siteDir := t.TempDir(), t.TempDir()
	f.addProject(t, "app", appDir)
	f.addProject(t, "site", siteDir)
	// Different teams in the same project are all removed with it.
	f.addLiveSession(t, "live-app", "engineering", appDir)
	f.addDiskSession(t, "disk-app", "research", appDir+string(filepath.Separator))
	f.addDiskSession(t, "disk-site", "engineering", siteDir)
	f.addDiskSession(t, "disk-none", "engineering", "")

	recorder := httpRecord(t, f.mux, http.MethodDelete, "/api/projects/app", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Deleted         string `json:"deleted"`
		SessionsDeleted int    `json:"sessions_deleted"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Deleted != "app" || response.SessionsDeleted != 2 {
		t.Fatalf("response = %+v", response)
	}

	for _, id := range []string{"live-app", "disk-app"} {
		if f.timelineExists(id) {
			t.Fatalf("session %s should be deleted with its project", id)
		}
	}
	for _, id := range []string{"disk-site", "disk-none"} {
		if !f.timelineExists(id) {
			t.Fatalf("session %s outside the project must be kept", id)
		}
	}
	for _, info := range f.l2.List() {
		if info.ID == "live-app" {
			t.Fatal("live session should be destroyed in memory too")
		}
	}
	if _, err := f.teams.GetProject(context.Background(), "app"); err == nil {
		t.Fatal("project should be deleted")
	}
	if _, err := f.teams.GetProject(context.Background(), "site"); err != nil {
		t.Fatalf("other project should remain: %v", err)
	}
}

func TestDeleteProjectKeepsSessionsOfADirectoryStillRegistered(t *testing.T) {
	f := newProjectDeleteFixture(t)
	dir := t.TempDir()
	f.addProject(t, "app", dir)
	f.addProject(t, "app-alias", dir)
	f.addDiskSession(t, "shared", "engineering", dir)

	recorder := httpRecord(t, f.mux, http.MethodDelete, "/api/projects/app", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if !f.timelineExists("shared") {
		t.Fatal("a session still reachable through another project must be kept")
	}
}

func TestDeleteProjectUnknownIDIsNotFound(t *testing.T) {
	f := newProjectDeleteFixture(t)
	f.addDiskSession(t, "kept", "engineering", t.TempDir())

	recorder := httpRecord(t, f.mux, http.MethodDelete, "/api/projects/missing", nil)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d body = %s", recorder.Code, recorder.Body.String())
	}
	if !f.timelineExists("kept") {
		t.Fatal("a failed delete must not touch sessions")
	}
}
