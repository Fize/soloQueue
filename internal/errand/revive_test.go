package errand

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestReviveSessionWorktreeAfterMergeCleanup(t *testing.T) {
	f := newRunnerFixture(t)
	ctx := context.Background()
	e := f.queued(t, "follow up")
	f.host.onAsk = func(_ int, turn Turn) error {
		commitFile(t, f.get(t, turn.ErrandID).WorktreePath, "work.txt", "work")
		_, err := f.store.Transition(ctx, turn.ErrandID, StatusDone, ActorAgent, "")
		return err
	}
	f.runOnce()
	done := f.get(t, e.ID)
	mustGit(t, f.repo, "merge", "-q", "--no-ff", "--no-edit", done.Branch)

	// A session the user is still talking to keeps its worktree.
	f.runner.opts.SessionInUse = func(id string) bool { return id == done.SessionID }
	f.runner.Housekeep(ctx)
	if got := f.get(t, e.ID); got.WorktreeState != "ready" {
		t.Fatalf("in-use session: worktree_state = %s, want ready", got.WorktreeState)
	}

	f.runner.opts.SessionInUse = nil
	f.runner.Housekeep(ctx)
	if got := f.get(t, e.ID); got.WorktreeState != "removed" {
		t.Fatalf("after housekeeping: worktree_state = %s", got.WorktreeState)
	}
	if _, err := os.Stat(done.WorktreePath); !os.IsNotExist(err) {
		t.Fatalf("worktree still on disk: %v", err)
	}

	path, err := ReviveSessionWorktree(ctx, f.store, f.runner.opts.Worktrees, f.runner.opts.Repo, done.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if path != done.WorktreePath {
		t.Fatalf("path = %s, want %s", path, done.WorktreePath)
	}
	if _, err := os.Stat(path + "/work.txt"); err != nil {
		t.Fatalf("revived worktree misses branch content: %v", err)
	}
	got := f.get(t, e.ID)
	if got.WorktreeState != "ready" || got.Status != StatusDone {
		t.Fatalf("after revive: %+v", got)
	}
	if head := mustGit(t, path, "symbolic-ref", "--short", "HEAD"); head != done.Branch {
		t.Fatalf("revived worktree on %s, want %s", head, done.Branch)
	}

	if _, err := ReviveSessionWorktree(ctx, f.store, f.runner.opts.Worktrees, f.runner.opts.Repo, "no-such-session"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session err = %v, want ErrNotFound", err)
	}
}
