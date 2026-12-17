package errand

import (
	"context"
	"fmt"
	"strings"
)

// ReviveSessionWorktree recreates the worktree of the errand bound to an L2
// session when its directory is gone, for example after a merge removed it
// and the user returns to the session with a follow-up. The worktree is
// rebuilt from the errand's kept branch at its recorded path, so the session
// keeps working in isolation; new commits land on the errand branch and need
// another merge. It returns ErrNotFound when no errand owns the session and
// ErrBranchGone when the branch was deleted.
func ReviveSessionWorktree(ctx context.Context, st *Store, wt *Worktrees, repo RepoResolver, sessionID string) (string, error) {
	e, err := st.FindBySession(ctx, sessionID)
	if err != nil {
		return "", err
	}
	if e.Branch == "" {
		return "", fmt.Errorf("%w: the errand has not started, so it has no branch", ErrInvalid)
	}
	project, err := repo(ctx, e.ProjectID)
	if err != nil {
		return "", fmt.Errorf("project unavailable: %w", err)
	}
	info, created, err := wt.Prepare(ctx, e, project.Path)
	if err != nil {
		return "", err
	}
	if created || e.WorktreeState != "ready" {
		note := ""
		if created {
			note = fmt.Sprintf("worktree %s recreated from branch %s for a follow-up in the session", info.Path, info.Branch)
		}
		if _, err := st.SetWorktree(ctx, e.ID, info, note); err != nil {
			return "", err
		}
	}
	if created && strings.TrimSpace(project.Setup) != "" {
		// A failed setup leaves the checkout usable; record it and go on so the
		// user can still talk to the session.
		note := "worktree setup finished: " + project.Setup
		if out, serr := RunSetup(ctx, info.Path, project.Setup); serr != nil {
			note = fmt.Sprintf("worktree setup %q failed: %v", project.Setup, serr)
			if out = strings.TrimSpace(out); out != "" {
				note += "\n" + out
			}
		}
		_, _ = st.AppendEvent(ctx, e.ID, ActorRunner, EventGit, note, "")
	}
	return info.Path, nil
}
