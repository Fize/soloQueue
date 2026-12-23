package errand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/shell"
)

// ErrMergeConflict reports a merge that could not complete automatically. The
// merge is aborted, so the project checkout is left as it was.
var ErrMergeConflict = errors.New("merge conflict")

const (
	setupTimeout   = 15 * time.Minute
	maxSetupOutput = 8 << 10
)

// RunSetup runs a project's worktree_setup command in a new worktree and
// returns the tail of its combined output.
func RunSetup(ctx context.Context, dir, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, setupTimeout)
	defer cancel()
	cmd := shell.CommandContext(ctx, command)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "CI=1")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	text := out.String()
	if len(text) > maxSetupOutput {
		text = "…" + text[len(text)-maxSetupOutput:]
	}
	if ctx.Err() == context.DeadlineExceeded {
		return text, fmt.Errorf("setup timed out after %s", setupTimeout)
	}
	return text, err
}

// IsMerged reports whether every commit of branch is reachable from base.
func IsMerged(ctx context.Context, repoDir, branch, base string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "merge-base", "--is-ancestor", "refs/heads/"+branch, "refs/heads/"+base)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git merge-base %s %s: %w", branch, base, err)
}

// Merge merges the errand branch into the branch it was forked from. When
// that branch is checked out in the project, the checkout must be clean and
// a merge commit is made there; otherwise only a fast-forward is possible.
// It returns the new head of the base branch.
func (w *Worktrees) Merge(ctx context.Context, e *Errand, repoDir string) (string, error) {
	if e.Branch == "" {
		return "", fmt.Errorf("%w: the errand has no branch yet", ErrInvalid)
	}
	if e.BaseRef == "" {
		return "", fmt.Errorf("%w: the errand started from a detached HEAD, so there is no base branch to merge into; merge %s yourself", ErrInvalid, e.Branch)
	}
	unlock := w.lock(repoDir)
	defer unlock()

	if merged, err := IsMerged(ctx, repoDir, e.Branch, e.BaseRef); err != nil {
		return "", err
	} else if merged {
		return git(ctx, repoDir, "rev-parse", "refs/heads/"+e.BaseRef)
	}
	current, _ := git(ctx, repoDir, "symbolic-ref", "--short", "-q", "HEAD")
	if current != e.BaseRef {
		// Not checked out here: move the ref only when no merge is needed.
		if _, err := git(ctx, repoDir, "fetch", ".", "refs/heads/"+e.Branch+":refs/heads/"+e.BaseRef); err != nil {
			return "", fmt.Errorf("%w: %s is not checked out in the project and cannot be fast-forwarded; check it out in the project and merge again (%v)", ErrInvalid, e.BaseRef, err)
		}
		return git(ctx, repoDir, "rev-parse", "refs/heads/"+e.BaseRef)
	}
	if dirty, err := git(ctx, repoDir, "status", "--porcelain", "--untracked-files=no"); err != nil {
		return "", err
	} else if dirty != "" {
		return "", fmt.Errorf("%w: the project checkout has uncommitted changes; commit or stash them, then merge again", ErrInvalid)
	}
	msg := fmt.Sprintf("Merge errand: %s\n\nBranch %s", e.Title, e.Branch)
	if _, err := git(ctx, repoDir, "merge", "--no-ff", "--no-edit", "-m", msg, e.Branch); err != nil {
		// Unmerged paths are what tells a conflict from a merge git refused
		// to make, for example because no committer identity is configured.
		unmerged, lerr := git(ctx, repoDir, "ls-files", "--unmerged")
		_, _ = git(ctx, repoDir, "merge", "--abort")
		if lerr == nil && unmerged == "" {
			return "", fmt.Errorf("%w: git could not merge %s into %s: %v", ErrInvalid, e.Branch, e.BaseRef, err)
		}
		return "", fmt.Errorf("%w: %s cannot be merged into %s automatically; resolve it in the errand session (for example, ask the agent to rebase onto %s) and merge again", ErrMergeConflict, e.Branch, e.BaseRef, e.BaseRef)
	}
	return git(ctx, repoDir, "rev-parse", "HEAD")
}

// Push publishes the errand branch to the project's remote ("origin", or the
// only remote) and returns the remote name. It never force-pushes.
func (w *Worktrees) Push(ctx context.Context, e *Errand, repoDir string) (string, error) {
	if e.Branch == "" {
		return "", fmt.Errorf("%w: the errand has no branch yet", ErrInvalid)
	}
	out, err := git(ctx, repoDir, "remote")
	if err != nil {
		return "", err
	}
	remotes := strings.Fields(out)
	remote := ""
	for _, r := range remotes {
		if r == "origin" {
			remote = r
		}
	}
	if remote == "" && len(remotes) == 1 {
		remote = remotes[0]
	}
	if remote == "" {
		if len(remotes) == 0 {
			return "", fmt.Errorf("%w: the project has no git remote", ErrInvalid)
		}
		return "", fmt.Errorf("%w: the project has several remotes and none is called origin", ErrInvalid)
	}
	if _, err := git(ctx, repoDir, "push", "--set-upstream", remote, e.Branch); err != nil {
		return "", err
	}
	return remote, nil
}

// Remove deletes the errand's worktree directory. The branch is kept. Without
// force, a worktree with uncommitted changes is left alone.
func (w *Worktrees) Remove(ctx context.Context, e *Errand, repoDir string, force bool) error {
	path := e.WorktreePath
	if path == "" {
		return nil
	}
	unlock := w.lock(repoDir)
	defer unlock()
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		_, _ = git(ctx, repoDir, "worktree", "prune")
		return nil
	}
	w.mu.Lock()
	before := w.beforeRemove
	w.mu.Unlock()
	if before != nil {
		before(path)
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	if _, err := git(ctx, repoDir, append(args, path)...); err != nil {
		if !force {
			return fmt.Errorf("%w: the worktree has uncommitted or untracked changes; commit them or remove it with force (%v)", ErrInvalid, err)
		}
		return err
	}
	return nil
}
