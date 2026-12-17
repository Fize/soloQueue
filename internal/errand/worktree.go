package errand

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// ErrBranchGone reports an errand whose worktree and branch both disappeared,
// so its work cannot be resumed automatically.
var ErrBranchGone = errors.New("errand branch no longer exists")

const gitTimeout = 2 * time.Minute

// Worktrees creates and checks errand worktrees. Every errand works in its
// own worktree and branch, even when it is the project's only errand. Git
// commands that change a repository's worktree list are serialized per
// repository.
type Worktrees struct {
	// Root holds the worktrees: <Root>/<project_id>/<errand_id>.
	Root string

	mu           sync.Mutex
	locks        map[string]*sync.Mutex
	beforeRemove func(path string)
}

// SetBeforeRemove registers fn to run before a worktree directory is
// removed, so processes working in it (dev server previews) can be stopped
// first; on Windows a running process would keep the directory locked.
func (w *Worktrees) SetBeforeRemove(fn func(path string)) {
	w.mu.Lock()
	w.beforeRemove = fn
	w.mu.Unlock()
}

// NewWorktrees returns a manager that places worktrees under root.
func NewWorktrees(root string) *Worktrees {
	return &Worktrees{Root: root, locks: map[string]*sync.Mutex{}}
}

func (w *Worktrees) lock(repo string) func() {
	key := filepath.Clean(repo)
	w.mu.Lock()
	l, ok := w.locks[key]
	if !ok {
		l = &sync.Mutex{}
		w.locks[key] = l
	}
	w.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// DefaultPath is where an errand's worktree lives.
func (w *Worktrees) DefaultPath(e *Errand) string {
	return filepath.Join(w.Root, e.ProjectID, e.ID)
}

// Prepare returns a ready worktree for the errand. The first call forks a new
// branch from the project's current HEAD; later calls reuse the worktree, or
// recreate it from the branch when the directory is gone. It reports whether
// anything was created.
func (w *Worktrees) Prepare(ctx context.Context, e *Errand, repoDir string) (WorktreeInfo, bool, error) {
	unlock := w.lock(repoDir)
	defer unlock()

	if e.Branch == "" {
		if err := bootstrapRepo(ctx, repoDir); err != nil {
			return WorktreeInfo{}, false, err
		}
		info, err := w.fork(ctx, e, repoDir)
		return info, err == nil, err
	}
	info := WorktreeInfo{BaseRef: e.BaseRef, BaseCommit: e.BaseCommit, Branch: e.Branch, Path: e.WorktreePath, State: "ready"}
	if info.Path == "" {
		info.Path = w.DefaultPath(e)
	}
	if isWorktree(ctx, info.Path) {
		return info, false, nil
	}
	if _, err := git(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+e.Branch); err != nil {
		return WorktreeInfo{}, false, fmt.Errorf("%w: %s", ErrBranchGone, e.Branch)
	}
	// The directory was removed by hand; forget the stale registration first.
	_, _ = git(ctx, repoDir, "worktree", "prune")
	if err := os.MkdirAll(filepath.Dir(info.Path), 0o755); err != nil {
		return WorktreeInfo{}, false, fmt.Errorf("create worktree parent: %w", err)
	}
	if _, err := git(ctx, repoDir, "worktree", "add", info.Path, e.Branch); err != nil {
		return WorktreeInfo{}, false, err
	}
	return info, true, nil
}

// bootstrapRepo readies a new project for worktrees: an empty directory
// becomes a repository, and a repository without commits gets an empty first
// commit. The commit is built from the empty tree, so the user's files and
// index are never staged or committed. A non-empty directory outside any
// repository is left alone and rejected.
func bootstrapRepo(ctx context.Context, dir string) error {
	if !insideWorkTree(ctx, dir) {
		empty, err := isEmptyDir(dir)
		if err != nil {
			return fmt.Errorf("%w: project directory: %v", ErrInvalid, err)
		}
		if !empty {
			return fmt.Errorf("%w: project directory %s is not a git repository and is not empty", ErrInvalid, dir)
		}
		if _, err := git(ctx, dir, "init", "-q"); err != nil {
			return err
		}
	}
	if _, err := git(ctx, dir, "rev-parse", "--verify", "-q", "HEAD^{commit}"); err == nil {
		return nil
	}
	// mktree reads an empty stdin, giving the empty tree for the repository's
	// hash algorithm.
	tree, err := git(ctx, dir, "mktree")
	if err != nil {
		return err
	}
	commit, err := git(ctx, dir, "commit-tree", tree, "-m", "Initial commit")
	if err != nil {
		return fmt.Errorf("create initial commit: %w", err)
	}
	// The empty old value makes this fail rather than overwrite a branch
	// someone created meanwhile.
	if _, err := git(ctx, dir, "update-ref", "-m", "soloqueue: initial commit", "HEAD", commit, ""); err != nil {
		return fmt.Errorf("create initial commit: %w", err)
	}
	return nil
}

func insideWorkTree(ctx context.Context, dir string) bool {
	out, err := git(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// isEmptyDir reports whether dir exists and holds nothing but Finder
// metadata.
func isEmptyDir(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.Name() != ".DS_Store" {
			return false, nil
		}
	}
	return true, nil
}

func (w *Worktrees) fork(ctx context.Context, e *Errand, repoDir string) (WorktreeInfo, error) {
	base, err := git(ctx, repoDir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return WorktreeInfo{}, fmt.Errorf("%w: the project has no commit to start from", ErrInvalid)
	}
	// Empty on a detached HEAD: only the commit is recorded then.
	baseRef, _ := git(ctx, repoDir, "symbolic-ref", "--short", "-q", "HEAD")

	branch, err := freeBranchName(ctx, repoDir, BranchName(e))
	if err != nil {
		return WorktreeInfo{}, err
	}
	path := w.DefaultPath(e)
	if entries, err := os.ReadDir(path); err == nil && len(entries) > 0 {
		return WorktreeInfo{}, fmt.Errorf("worktree path %s already exists", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return WorktreeInfo{}, fmt.Errorf("create worktree parent: %w", err)
	}
	_, _ = git(ctx, repoDir, "worktree", "prune")
	if _, err := git(ctx, repoDir, "worktree", "add", "-b", branch, path, base); err != nil {
		return WorktreeInfo{}, err
	}
	return WorktreeInfo{BaseRef: baseRef, BaseCommit: base, Branch: branch, Path: path, State: "ready"}, nil
}

func freeBranchName(ctx context.Context, repoDir, name string) (string, error) {
	candidate := name
	for i := 2; i < 100; i++ {
		if _, err := git(ctx, repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+candidate); err != nil {
			return candidate, nil
		}
		candidate = name + "-" + strconv.Itoa(i)
	}
	return "", fmt.Errorf("no free branch name for %s", name)
}

// BranchName is errand/<short-id>-<slug>; titles without ASCII words keep
// only the id.
func BranchName(e *Errand) string {
	short := e.ID
	if len(short) > 8 {
		short = short[:8]
	}
	if slug := slugify(e.Title, 40); slug != "" {
		return "errand/" + short + "-" + slug
	}
	return "errand/" + short
}

func slugify(s string, max int) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if b.Len() > 0 && !dash {
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= max {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func isWorktree(ctx context.Context, path string) bool {
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return false
	}
	out, err := git(ctx, path, "rev-parse", "--show-toplevel")
	if err != nil {
		return false
	}
	top, err1 := filepath.EvalSymlinks(out)
	want, err2 := filepath.EvalSymlinks(path)
	return err1 == nil && err2 == nil && top == want
}

// CheckDelivered verifies that finished work is committed: the worktree is
// clean and its branch has commits beyond the fork point.
func CheckDelivered(ctx context.Context, path, baseCommit string) error {
	status, err := git(ctx, path, "status", "--porcelain")
	if err != nil {
		return err
	}
	if status != "" {
		lines := strings.Split(status, "\n")
		if len(lines) > 20 {
			lines = append(lines[:20], "…")
		}
		return fmt.Errorf("the worktree has uncommitted changes; commit them first:\n%s", strings.Join(lines, "\n"))
	}
	if baseCommit == "" {
		return nil
	}
	count, err := git(ctx, path, "rev-list", "--count", baseCommit+"..HEAD")
	if err != nil {
		return err
	}
	if n, _ := strconv.Atoi(count); n == 0 {
		return errors.New("the branch has no commits since the errand started; commit the work first")
	}
	return nil
}
