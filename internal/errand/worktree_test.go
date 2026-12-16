package errand

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitEnv(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return out
}

// newRepo creates a repository on branch main with one commit.
func newRepo(t *testing.T) string {
	t.Helper()
	gitEnv(t)
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func commitFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", name)
	mustGit(t, dir, "commit", "-q", "-m", "add "+name)
}

func TestBranchName(t *testing.T) {
	cases := map[string]string{
		"Fix the login bug!":  "errand/12345678-fix-the-login-bug",
		"修复登录":                "errand/12345678",
		"API v2 — 迁移 / clean": "errand/12345678-api-v2-clean",
	}
	for title, want := range cases {
		if got := BranchName(&Errand{ID: "12345678-aaaa", Title: title}); got != want {
			t.Errorf("BranchName(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestPrepareForksReusesAndRecreates(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	e := &Errand{ID: "abcdef12-0000", ProjectID: "proj", Title: "Add feature"}

	info, created, err := w.Prepare(ctx, e, repo)
	if err != nil || !created {
		t.Fatalf("fork: %+v created=%v err=%v", info, created, err)
	}
	head := mustGit(t, repo, "rev-parse", "HEAD")
	if info.BaseRef != "main" || info.BaseCommit != head || info.Branch != "errand/abcdef12-add-feature" || info.State != "ready" {
		t.Fatalf("info = %+v", info)
	}
	if info.Path != filepath.Join(w.Root, "proj", e.ID) {
		t.Fatalf("path = %s", info.Path)
	}
	if got := mustGit(t, info.Path, "rev-parse", "--abbrev-ref", "HEAD"); got != info.Branch {
		t.Fatalf("worktree branch = %s", got)
	}

	// A second call reuses the worktree.
	e.BaseRef, e.BaseCommit, e.Branch, e.WorktreePath = info.BaseRef, info.BaseCommit, info.Branch, info.Path
	again, created, err := w.Prepare(ctx, e, repo)
	if err != nil || created || again != info {
		t.Fatalf("reuse: %+v created=%v err=%v", again, created, err)
	}

	// Work committed in the worktree survives its directory being removed.
	commitFile(t, info.Path, "feature.txt", "x\n")
	if err := os.RemoveAll(info.Path); err != nil {
		t.Fatal(err)
	}
	re, created, err := w.Prepare(ctx, e, repo)
	if err != nil || !created || re.Path != info.Path {
		t.Fatalf("recreate: %+v created=%v err=%v", re, created, err)
	}
	if _, err := os.Stat(filepath.Join(re.Path, "feature.txt")); err != nil {
		t.Fatalf("committed work lost: %v", err)
	}

	// With the branch gone too, the work cannot be recovered.
	if err := os.RemoveAll(info.Path); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "worktree", "prune")
	mustGit(t, repo, "branch", "-D", info.Branch)
	if _, _, err := w.Prepare(ctx, e, repo); !errors.Is(err, ErrBranchGone) {
		t.Fatalf("branch gone err = %v", err)
	}
}

func TestPrepareAvoidsExistingBranchAndHandlesDetachedHead(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	mustGit(t, repo, "branch", "errand/abcdef12-x")
	mustGit(t, repo, "checkout", "-q", "--detach")

	info, _, err := w.Prepare(ctx, &Errand{ID: "abcdef12-1111", ProjectID: "p", Title: "x"}, repo)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if info.Branch != "errand/abcdef12-x-2" {
		t.Fatalf("branch = %s", info.Branch)
	}
	if info.BaseRef != "" || info.BaseCommit == "" {
		t.Fatalf("detached base = %+v", info)
	}
}

func TestPrepareInitializesEmptyDirectory(t *testing.T) {
	gitEnv(t)
	repo := t.TempDir()
	info, created, err := NewWorktrees(t.TempDir()).Prepare(context.Background(), &Errand{ID: "e1", ProjectID: "p", Title: "x"}, repo)
	if err != nil || !created {
		t.Fatalf("Prepare = %v, created %v", err, created)
	}
	if info.BaseCommit == "" || info.BaseRef == "" {
		t.Fatalf("base = %+v", info)
	}
	if got := mustGit(t, repo, "rev-parse", "HEAD"); got != info.BaseCommit {
		t.Fatalf("HEAD = %s, base %s", got, info.BaseCommit)
	}
}

func TestPrepareAddsEmptyFirstCommitWithoutTouchingFiles(t *testing.T) {
	gitEnv(t)
	repo := t.TempDir()
	mustGit(t, repo, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "draft.txt"), []byte("draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "add", "draft.txt")
	info, _, err := NewWorktrees(t.TempDir()).Prepare(context.Background(), &Errand{ID: "e1", ProjectID: "p", Title: "x"}, repo)
	if err != nil {
		t.Fatal(err)
	}
	if info.BaseRef != "main" {
		t.Fatalf("base ref = %q", info.BaseRef)
	}
	if files := mustGit(t, repo, "ls-tree", "-r", "--name-only", "HEAD"); files != "" {
		t.Fatalf("initial commit has files: %q", files)
	}
	if staged := mustGit(t, repo, "diff", "--cached", "--name-only"); staged != "draft.txt" {
		t.Fatalf("staged = %q", staged)
	}
}

func TestPrepareRejectsNonEmptyPlainDirectory(t *testing.T) {
	gitEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := NewWorktrees(t.TempDir()).Prepare(context.Background(), &Errand{ID: "e1", ProjectID: "p", Title: "x"}, dir)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(statErr) {
		t.Fatalf("non-empty directory was initialized: %v", statErr)
	}
}

func TestCheckDelivered(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	info, _, err := w.Prepare(ctx, &Errand{ID: "e1", ProjectID: "p", Title: "x"}, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckDelivered(ctx, info.Path, info.BaseCommit); err == nil || !strings.Contains(err.Error(), "no commits") {
		t.Fatalf("nothing committed err = %v", err)
	}
	if err := os.WriteFile(filepath.Join(info.Path, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckDelivered(ctx, info.Path, info.BaseCommit); err == nil || !strings.Contains(err.Error(), "uncommitted") {
		t.Fatalf("dirty err = %v", err)
	}
	mustGit(t, info.Path, "add", "a.txt")
	mustGit(t, info.Path, "commit", "-q", "-m", "a")
	if err := CheckDelivered(ctx, info.Path, info.BaseCommit); err != nil {
		t.Fatalf("delivered err = %v", err)
	}
}
