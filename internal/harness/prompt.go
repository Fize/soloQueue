package harness

import (
	"fmt"
	"slices"
	"strings"
)

// PromptSpec describes who a harness is and what it runs for.
type PromptSpec struct {
	Name    string
	WorkDir string
	Tools   []string // SoloQueue tools it can call
	// Task marks a delegated task instead of a conversation with the user.
	Task bool
	// Extra is appended as is, e.g. the workspace rules of an errand.
	Extra string
}

// toolHints say when to use a tool; its description says how.
var toolHints = []struct{ name, hint string }{
	{"RecallMemory", "search what SoloQueue remembered from earlier conversations; use it when the user refers to something you do not know."},
	{"Remember", "save a lasting preference, decision or fact for later conversations."},
	{"Preview", "run a dev server the user can open in a browser. Use it instead of starting a server yourself."},
	{DelegateTool, "hand a sub-task to another SoloQueue team when it fits that team better; its description lists the teams."},
	{"report_errand", "report progress, completion or a blocking question on this session's errand."},
}

// SystemPrompt is appended to the harness's own prompt. The harness reads
// AGENTS.md / CLAUDE.md itself and has none of the native L2 tools, so neither
// is described here. The prompt of the team leader is left out too: it is
// written for coordinating team members, which a harness cannot reach.
func SystemPrompt(p PromptSpec) string {
	var out strings.Builder
	out.WriteString("# Running inside SoloQueue\n\n")
	if p.Task {
		fmt.Fprintf(&out, "- You are %q. Another SoloQueue agent delegated one task to you and receives only the text of your final message.\n"+
			"- Nobody can answer questions while you work. If something essential is missing, say so in the final message instead of guessing.\n", p.Name)
	} else {
		fmt.Fprintf(&out, "- You are %q, talking to the user through SoloQueue's chat. Only the text of your replies reaches them; ask any question there.\n", p.Name)
	}
	fmt.Fprintf(&out, "- Your working directory is %s.\n"+
		"- Wait for your background tasks before you finish your reply. Do not leave a server or a watcher running in the background.\n", p.WorkDir)
	header := false
	for _, t := range toolHints {
		if !slices.Contains(p.Tools, t.name) {
			continue
		}
		if !header {
			header = true
			fmt.Fprintf(&out, "\nSoloQueue adds these tools through the MCP server %q:\n", ToolServerName)
		}
		fmt.Fprintf(&out, "- %s: %s\n", t.name, t.hint)
	}
	if extra := strings.TrimSpace(p.Extra); extra != "" {
		out.WriteString("\n" + extra + "\n")
	}
	return out.String()
}
