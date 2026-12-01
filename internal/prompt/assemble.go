package prompt

import "github.com/xiaobaitu/soloqueue/internal/textdata"
import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var defaultRulesComment = regexp.MustCompile(textdata.Chinese("legacy_rules_comment_pattern"))

func cleanUserRules(rules string) string {
	return strings.TrimSpace(defaultRulesComment.ReplaceAllString(rules, ""))
}

// assembleWithXML assembles various prompt content sections into a final system prompt using XML tags.
// If userCtx is empty, the <user_context> section is skipped.
// recentMemory is the path to the short-term memory directory (if not empty, injects file location + Read/Grep tool instructions, but not actual content).
// If permanentMemory is not empty, injects instructions for RecallMemory/Remember long-term memory tools (but not actual content).
func assembleWithXML(profile, userCtx, recentMemory, permanentMemory, routingTable, rules, planDir, workDir, exploreDir string, mcpServers []string, userRules map[string]string) string {
	var b strings.Builder

	fmt.Fprintf(&b, "<identity>\n%s\n</identity>", escapePromptData(strings.TrimSpace(profile)))

	fmt.Fprintf(&b, "\n\n<working_directory>\nRelative file paths (e.g., `report.md`, `explore/findings.md`) use the current workspace as their base. Use relative paths for files within your workspace.\n</working_directory>")

	// Keep the stable execution contract before dynamic memories, user rules and
	// target catalogs so providers can reuse the largest stable cache prefix.

	fmt.Fprintf(&b, "\n\n<rules>\n%s\n%s\n%s\n%s\n</rules>", RenderSharedRules(planDir, exploreDir), escapePromptData(strings.TrimSpace(DefaultRules)), escapePromptData(cleanUserRules(rules)), HardcodedAssistantRules)

	fmt.Fprintf(&b, "\n\n%s", EnvSection(workDir, exploreDir, true, true))

	if userCtx != "" {
		fmt.Fprintf(&b, "\n\n<user_context>\n%s\n</user_context>", escapePromptData(strings.TrimSpace(userCtx)))
	}

	if len(userRules) > 0 {
		b.WriteString("\n\n<user_rules>")
		// Sort keys for deterministic output
		keys := make([]string, 0, len(userRules))
		for k := range userRules {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, name := range keys {
			fmt.Fprintf(&b, "\n## %s\n%s\n", escapePromptData(name), escapePromptData(strings.TrimSpace(userRules[name])))
		}
		b.WriteString("</user_rules>")
	}

	if recentMemory != "" {
		fmt.Fprintf(&b, "\n\n<recent_memory>\nRecent conversation context is available at %s. Read or grep it only when relevant.\n</recent_memory>", recentMemory)
	}

	if permanentMemory != "" {
		b.WriteString("\n\n<permanent_memory>\nDurable memory tools are available; use them only when prior context materially helps.\n</permanent_memory>")
	}

	fmt.Fprintf(&b, "\n\n<available_teams>\n%s\n</available_teams>", escapePromptData(strings.TrimSpace(routingTable)))

	if len(mcpServers) > 0 {
		b.WriteString("\n\n<mcp_servers>\n")
		for _, name := range mcpServers {
			fmt.Fprintf(&b, "- %s\n", escapePromptData(name))
		}
		b.WriteString("</mcp_servers>")
	}

	return b.String()
}
