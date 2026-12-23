package errand

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// startedErrand forks an errand worktree and commits one file in it.
func startedErrand(t *testing.T, w *Worktrees, repo string) *Errand {
	t.Helper()
	e := &Errand{ID: "e1234567-x", ProjectID: "p", Title: "Add notes"}
	info, _, err := w.Prepare(context.Background(), e, repo)
	if err != nil {
		t.Fatal(err)
	}
	e.BaseRef, e.BaseCommit, e.Branch, e.WorktreePath, e.WorktreeState = info.BaseRef, info.BaseCommit, info.Branch, info.Path, info.State
	commitFile(t, info.Path, "notes.txt", "notes\n")
	return e
}

func TestMergeIntoCheckedOutBase(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	e := startedErrand(t, w, repo)

	if merged, err := IsMerged(ctx, repo, e.Branch, e.BaseRef); err != nil || merged {
		t.Fatalf("before merge: merged=%v err=%v", merged, err)
	}
	head, err := w.Merge(ctx, e, repo)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := mustGit(t, repo, "rev-parse", "HEAD"); got != head {
		t.Fatalf("head = %s, want %s", got, head)
	}
	if _, err := os.Stat(filepath.Join(repo, "notes.txt")); err != nil {
		t.Fatalf("merged file missing: %v", err)
	}
	if merged, _ := IsMerged(ctx, repo, e.Branch, e.BaseRef); !merged {
		t.Fatal("branch not reported as merged")
	}
	// Merging again is a no-op.
	if again, err := w.Merge(ctx, e, repo); err != nil || again != head {
		t.Fatalf("second merge: %s, %v", again, err)
	}
}

func TestMergeRefusesDirtyCheckoutAndAbortsConflicts(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	e := startedErrand(t, w, repo)

	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Merge(ctx, e, repo); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dirty checkout err = %v", err)
	}
	mustGit(t, repo, "checkout", "--", "README.md")

	// The base branch changes the same file differently.
	commitFile(t, repo, "notes.txt", "other notes\n")
	before := mustGit(t, repo, "rev-parse", "HEAD")
	if _, err := w.Merge(ctx, e, repo); !errors.Is(err, ErrMergeConflict) {
		t.Fatalf("conflict err = %v", err)
	}
	if status := mustGit(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("merge not aborted, status:\n%s", status)
	}
	if after := mustGit(t, repo, "rev-parse", "HEAD"); after != before {
		t.Fatal("conflicting merge moved the base branch")
	}
}

func TestMergeFastForwardsBaseThatIsNotCheckedOut(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	e := startedErrand(t, w, repo)
	mustGit(t, repo, "checkout", "-q", "-b", "elsewhere")

	head, err := w.Merge(ctx, e, repo)
	if err != nil {
		t.Fatalf("fast-forward: %v", err)
	}
	if got := mustGit(t, repo, "rev-parse", "refs/heads/main"); got != head {
		t.Fatalf("main = %s, want %s", got, head)
	}

	// A diverged base that is not checked out cannot be merged here.
	e2 := &Errand{ID: "e2", ProjectID: "p", Title: "Second"}
	mustGit(t, repo, "checkout", "-q", "main")
	info, _, err := w.Prepare(ctx, e2, repo)
	if err != nil {
		t.Fatal(err)
	}
	e2.BaseRef, e2.Branch, e2.WorktreePath = info.BaseRef, info.Branch, info.Path
	commitFile(t, info.Path, "two.txt", "2\n")
	commitFile(t, repo, "three.txt", "3\n")
	mustGit(t, repo, "checkout", "-q", "elsewhere")
	if _, err := w.Merge(ctx, e2, repo); !errors.Is(err, ErrInvalid) {
		t.Fatalf("diverged err = %v", err)
	}

	detached := &Errand{ID: "e3", Branch: "x", Title: "x"}
	if _, err := w.Merge(ctx, detached, repo); !errors.Is(err, ErrInvalid) {
		t.Fatalf("detached err = %v", err)
	}
}

func TestPushToOrigin(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	e := startedErrand(t, w, repo)

	if _, err := w.Push(ctx, e, repo); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no remote err = %v", err)
	}
	bare := t.TempDir()
	mustGit(t, bare, "init", "-q", "--bare")
	mustGit(t, repo, "remote", "add", "origin", bare)
	remote, err := w.Push(ctx, e, repo)
	if err != nil || remote != "origin" {
		t.Fatalf("push: %s, %v", remote, err)
	}
	if got := mustGit(t, bare, "rev-parse", "refs/heads/"+e.Branch); got != mustGit(t, repo, "rev-parse", e.Branch) {
		t.Fatal("remote branch does not match")
	}
}

func TestRemoveKeepsDirtyWorktreeUnlessForced(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	e := startedErrand(t, w, repo)
	var notified []string
	w.SetBeforeRemove(func(path string) {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("hook ran after the directory was removed: %v", err)
		}
		notified = append(notified, path)
	})
	if err := os.WriteFile(filepath.Join(e.WorktreePath, "scratch.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove(ctx, e, repo, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("dirty remove err = %v", err)
	}
	if err := w.Remove(ctx, e, repo, true); err != nil {
		t.Fatalf("forced remove: %v", err)
	}
	if _, err := os.Stat(e.WorktreePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree still exists: %v", err)
	}
	mustGit(t, repo, "rev-parse", "--verify", "refs/heads/"+e.Branch)
	// Removing a worktree that is already gone is fine.
	if err := w.Remove(ctx, e, repo, false); err != nil {
		t.Fatalf("second remove: %v", err)
	}
	if len(notified) != 2 || notified[0] != e.WorktreePath {
		t.Fatalf("before-remove hook calls = %v", notified)
	}
}

// A merge git refuses to make is not a conflict: telling the user to rebase
// would hide the missing identity.
func TestMergeWithoutGitIdentityIsNotAConflict(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	w := NewWorktrees(t.TempDir())
	e := startedErrand(t, w, repo)
	before := mustGit(t, repo, "rev-parse", "HEAD")

	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "EMAIL"} {
		t.Setenv(k, "") // registers the restore
		os.Unsetenv(k)
	}
	mustGit(t, repo, "config", "user.useConfigOnly", "true")

	_, err := w.Merge(ctx, e, repo)
	if !errors.Is(err, ErrInvalid) || errors.Is(err, ErrMergeConflict) || !strings.Contains(err.Error(), "user.email") {
		t.Fatalf("err = %v", err)
	}
	if head := mustGit(t, repo, "rev-parse", "HEAD"); head != before {
		t.Fatal("main moved")
	}
	if status := mustGit(t, repo, "status", "--porcelain", "--untracked-files=no"); status != "" {
		t.Fatalf("checkout left dirty: %s", status)
	}
}

func TestRunSetup(t *testing.T) {
	// The setup command is written for the platform shell.
	ok, broken := "echo installing && touch ready.txt", "echo broken >&2; exit 3"
	if runtime.GOOS == "windows" {
		ok = "echo installing; New-Item -ItemType File ready.txt | Out-Null"
		broken = "[Console]::Error.WriteLine('broken'); exit 3"
	}
	dir := t.TempDir()
	out, err := RunSetup(context.Background(), dir, ok)
	if err != nil || out == "" {
		t.Fatalf("setup: %q, %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ready.txt")); err != nil {
		t.Fatal("setup did not run in the worktree")
	}
	if out, err := RunSetup(context.Background(), dir, broken); err == nil || !strings.Contains(out, "broken") {
		t.Fatalf("failing setup: %q, %v", out, err)
	}
}
