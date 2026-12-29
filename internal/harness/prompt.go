package harness

import (
	"fmt"
	"strings"
)

type PromptSpec struct {
	Role, Rules, Workers, Peers, Extra string
	Task, Delegate                     bool
}

func SystemPrompt(p PromptSpec) string {
	var out strings.Builder
	section := func(title, body string) {
		if body = strings.TrimSpace(body); body != "" {
			fmt.Fprintf(&out, "# %s\n\n%s\n\n", title, body)
		}
	}
	section("Role", p.Role)
	section("User Rules", p.Rules)
	section("Team Members", p.Workers)
	section("Peer Teams", p.Peers)
	if p.Delegate {
		section("Team Coordination", "Prefer matching SoloQueue members for independent tasks. Host subagents may assist with exploration. Avoid redundant delegation and concurrent edits to the same files. Integrate and verify results before replying.")
	}
	out.WriteString("# Running inside SoloQueue\n\n")
	if p.Task {
		out.WriteString("Another SoloQueue agent delegated one task to you and receives only the text of your final message. Nobody can answer questions while you work. Report missing information instead of guessing.\n")
	} else {
		out.WriteString("You are talking to the user through SoloQueue's chat. Only the text of your replies reaches them; ask any question there.\n")
	}
	out.WriteString("Wait for your background tasks before finishing. Do not leave a server or watcher running in the background.\n")
	if extra := strings.TrimSpace(p.Extra); extra != "" {
		out.WriteString("\n" + extra + "\n")
	}
	return out.String()
}
