package session

import (
	"fmt"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/errand"
)

// errandWorkspacePrompt is the system prompt section of an errand session.
// The brief that first states these rules is an ordinary turn and is lost to
// compaction; the system prompt is not, so follow-ups after the errand is done
// or merged still land on the errand branch instead of the project checkout.
func errandWorkspacePrompt(e *errand.Errand, worktree, projectPath string) string {
	if worktree == "" {
		worktree = e.WorktreePath
	}
	var b strings.Builder
	b.WriteString("<errand_workspace>\n")
	fmt.Fprintf(&b, "This session works on the errand %q (id %s).\n", e.Title, e.ID)
	fmt.Fprintf(&b, "- Worktree: %s\n", worktree)
	if e.Branch != "" {
		if e.BaseRef != "" {
			fmt.Fprintf(&b, "- Branch: %s (forked from %s)\n", e.Branch, e.BaseRef)
		} else {
			fmt.Fprintf(&b, "- Branch: %s\n", e.Branch)
		}
	}
	b.WriteString("- Make every change and every commit inside this worktree, on this branch. This also holds for follow-up requests after the errand is done or its branch has been merged: new work goes on the errand branch and is merged again later.\n")
	if projectPath != "" {
		fmt.Fprintf(&b, "- Do not edit files, commit, merge, or switch branches in the project checkout %s, even though you may have seen it earlier in this conversation.\n", projectPath)
	} else {
		b.WriteString("- Do not edit files, commit, merge, or switch branches in the project's main checkout.\n")
	}
	b.WriteString("- Only when the user explicitly asks for something in the project checkout (for example, merging this branch), do exactly that and say where you did it.\n")
	b.WriteString("</errand_workspace>")
	return b.String()
}
