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

// maxAssistantNameRunes bounds the display name taken from style.md.
const maxAssistantNameRunes = 64

// promptInput carries every section of the primary assistant prompt.
type promptInput struct {
	profile, style, userProfile, recentMemory, permanentMemory string
	routingTable, rules, planDir, workDir, exploreDir          string
	mcpServers                                                 []string
	userRules                                                  map[string]string
}

// assembleWithXML assembles the primary assistant prompt without a separate style file.
// It is kept for callers that predate style.md.
func assembleWithXML(profile, userCtx, recentMemory, permanentMemory, routingTable, rules, planDir, workDir, exploreDir string, mcpServers []string, userRules map[string]string) string {
	return assemble(promptInput{
		profile: profile, userProfile: userCtx, recentMemory: recentMemory, permanentMemory: permanentMemory,
		routingTable: routingTable, rules: rules, planDir: planDir, workDir: workDir, exploreDir: exploreDir,
		mcpServers: mcpServers, userRules: userRules,
	})
}

// assemble builds the system prompt with XML sections.
// Stable sections come first so providers can reuse the largest cache prefix:
// identity, rules, environment, then the user-owned style/profile/rules, then dynamic catalogs.
func assemble(in promptInput) string {
	var b strings.Builder

	identity := strings.TrimSpace(in.profile)
	// The name is owned by style.md; an existing Soul that already names the
	// assistant is left alone when there is no style name to override it.
	if name := clipRunes(styleName(in.style), maxAssistantNameRunes); name != "" {
		identity += "\n\nYour name is " + name + "."
	}
	fmt.Fprintf(&b, "<identity>\n%s\n</identity>", escapePromptData(identity))

	b.WriteString("\n\n<working_directory>\nRelative file paths (e.g., `report.md`, `explore/findings.md`) use the current workspace as their base. Use relative paths for files within your workspace.\n</working_directory>")

	fmt.Fprintf(&b, "\n\n<rules>\n%s\n%s\n%s\n</rules>", RenderSharedRules(in.planDir, in.exploreDir), escapePromptData(strings.TrimSpace(DefaultRules)), HardcodedAssistantRules)

	fmt.Fprintf(&b, "\n\n%s", EnvSection(in.workDir, in.exploreDir, true, true))

	if style := strings.TrimSpace(in.style); style != "" {
		fmt.Fprintf(&b, "\n\n<communication_style>\n%s\n%s\n</communication_style>", CommunicationStyleBoundary, escapePromptData(style))
	}

	if profile := strings.TrimSpace(in.userProfile); profile != "" {
		fmt.Fprintf(&b, "\n\n<user_profile>\n%s\n%s\n</user_profile>", UserProfileBoundary, escapePromptData(profile))
	}

	userRules := cleanUserRules(in.rules)
	if userRules != "" || len(in.userRules) > 0 {
		b.WriteString("\n\n<user_rules>")
		if userRules != "" {
			fmt.Fprintf(&b, "\n%s\n", escapePromptData(userRules))
		}
		keys := make([]string, 0, len(in.userRules))
		for k := range in.userRules {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, name := range keys {
			fmt.Fprintf(&b, "\n## %s\n%s\n", escapePromptData(name), escapePromptData(strings.TrimSpace(in.userRules[name])))
		}
		b.WriteString("</user_rules>")
	}

	if in.recentMemory != "" {
		fmt.Fprintf(&b, "\n\n<recent_memory>\nRecent conversation context is available at %s. Read or grep it only when relevant.\n</recent_memory>", in.recentMemory)
	}

	if in.permanentMemory != "" {
		b.WriteString("\n\n<permanent_memory>\nDurable memory tools are available; use them only when prior context materially helps.\n</permanent_memory>")
	}

	fmt.Fprintf(&b, "\n\n<available_teams>\n%s\n</available_teams>", escapePromptData(strings.TrimSpace(in.routingTable)))

	if len(in.mcpServers) > 0 {
		b.WriteString("\n\n<mcp_servers>\n")
		for _, name := range in.mcpServers {
			fmt.Fprintf(&b, "- %s\n", escapePromptData(name))
		}
		b.WriteString("</mcp_servers>")
	}

	return b.String()
}
