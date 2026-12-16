package errand

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

// newTestDirectory builds a catalog with team "Dev" (with a leader), team
// "Solo" (without one), a git project "repo", a non-empty plain project
// "plain" and an empty project "empty".
func newTestDirectory(t *testing.T) *Directory {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	teams := store.NewStore(t.TempDir(), t.TempDir(), d)
	ctx := context.Background()
	for _, name := range []string{"Dev", "Solo"} {
		if err := teams.CreateTeam(ctx, &store.Team{Name: name}); err != nil {
			t.Fatalf("create team %s: %v", name, err)
		}
	}
	if err := teams.CreateAgent(ctx, &store.Agent{Name: "lead", TeamName: "Dev", IsLeader: true, SystemPrompt: "lead"}); err != nil {
		t.Fatalf("create leader: %v", err)
	}
	repo := t.TempDir()
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []store.Project{
		{ID: "repo", Name: "Repo", Path: repo},
		{ID: "plain", Name: "Plain", Path: plain},
		{ID: "empty", Name: "Empty", Path: t.TempDir()},
	} {
		cp := p
		if err := teams.CreateProject(ctx, &cp); err != nil {
			t.Fatalf("create project: %v", err)
		}
	}
	return &Directory{Teams: teams}
}

func TestDirectoryTeamsRequireLeader(t *testing.T) {
	dir := newTestDirectory(t)
	ctx := context.Background()
	name, err := dir.Team(ctx, "dev")
	if err != nil || name != "Dev" {
		t.Fatalf("Team(dev) = %q, %v", name, err)
	}
	if _, err := dir.Team(ctx, "Solo"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("leaderless team err = %v", err)
	}
	if _, err := dir.Team(ctx, "missing"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown team err = %v", err)
	}
}

func TestDirectoryCheckProjectRequiresGit(t *testing.T) {
	dir := newTestDirectory(t)
	ctx := context.Background()
	if err := dir.CheckProject(ctx, "repo"); err != nil {
		t.Fatalf("git project: %v", err)
	}
	if err := dir.CheckProject(ctx, "Plain"); err == nil {
		t.Fatal("plain project accepted")
	}
	if err := dir.CheckProject(ctx, "empty"); err != nil {
		t.Fatalf("empty project: %v", err)
	}
	if err := dir.CheckProject(ctx, "nope"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown project err = %v", err)
	}
}

func TestNilDirectoryReportsUnavailable(t *testing.T) {
	var dir *Directory
	if _, err := dir.Project(context.Background(), "x"); err == nil {
		t.Fatal("nil directory resolved a project")
	}
	if _, err := dir.Team(context.Background(), "x"); err == nil {
		t.Fatal("nil directory resolved a team")
	}
}
