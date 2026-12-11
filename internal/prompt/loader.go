package prompt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PromptConfig specifies the prompt configuration for the main Agent.
type PromptConfig struct {
	RolesDir  string // e.g. "/Users/xxx/.soloqueue/persona/roles"
	GlobalDir string // e.g. "/Users/xxx/.soloqueue/persona/global"
}

// soulPath returns the soul.md path.
func (p *PromptConfig) soulPath() string {
	return filepath.Join(p.RolesDir, "soul.md")
}

// RulesPath returns the rules.md path.
func (p *PromptConfig) RulesPath() string {
	return filepath.Join(p.RolesDir, "rules.md")
}

// BuildPrompt assembles the complete system prompt.
// leaders come from the runtime agent registry and are used to build the routing table.
// groups provide team workspace directory info displayed in the routing table.
// recentMemory is the short-term memory directory (may be empty).
// permanentMemory is a long-term memory flag (when non-empty, injects RecallMemory/Remember tool instructions).
func (p *PromptConfig) BuildPrompt(leaders []LeaderInfo, groups map[string]GroupFile, recentMemory, permanentMemory, planDir string, mcpServers []string) (string, error) {
	// 1. Load soul (required)
	soul, err := readMD(p.soulPath())
	if err != nil {
		return "", fmt.Errorf("load soul: %w", err)
	}

	// 2. Load user profile (optional, skip if missing) and communication style (optional)
	userProfile, _ := readMD(p.UserProfilePath())
	style, _ := readMD(p.StylePath())

	// 3. Load rules (required)
	rules, err := readMD(p.RulesPath())
	if err != nil {
		return "", fmt.Errorf("load rules: %w", err)
	}

	// Get workDir from RolesDir: RolesDir = <workDir>/persona/roles
	workDir := filepath.Dir(filepath.Dir(p.RolesDir))

	// 4. Build routing table dynamically (with team workspace directories)
	routingTable := buildRoutingTable(leaders, groups)

	// 5. Compute explore directory from workDir
	exploreDir := ExploreDir(workDir)

	// 6. Load global rules
	userRules, _ := LoadGlobalRules(p.GlobalDir)
	if learned, ok := userRules[LearnedRulesFile]; ok {
		if rendered := PromptLearnedRules(learned); rendered != "" {
			userRules[LearnedRulesFile] = rendered
		} else {
			delete(userRules, LearnedRulesFile)
		}
	}

	// 7. Assemble XML
	return assemble(promptInput{
		profile: soul, style: style, userProfile: userProfile,
		recentMemory: recentMemory, permanentMemory: permanentMemory,
		routingTable: routingTable, rules: rules, planDir: planDir, workDir: workDir, exploreDir: exploreDir,
		mcpServers: mcpServers, userRules: userRules,
	}), nil
}

// EnsureFiles checks and fills in any missing prompt files.
//   - Returns SoulNeededError when soul.md is missing; the caller writes the default Soul.
//   - Creates a default rules.md when it is missing.
//   - Missing directory structure is created automatically.
func (p *PromptConfig) EnsureFiles() error {
	// Migrate old "prompts" directory to "persona"
	workDir := filepath.Dir(filepath.Dir(p.RolesDir))
	personaDir := filepath.Dir(p.RolesDir)
	oldPromptsDir := filepath.Join(workDir, "prompts")

	if _, oldErr := os.Stat(oldPromptsDir); oldErr == nil {
		if _, err := os.Stat(personaDir); os.IsNotExist(err) {
			_ = os.Rename(oldPromptsDir, personaDir)
		} else {
			// Both exist: copy missing files safely without deleting oldPromptsDir
			_ = filepath.Walk(oldPromptsDir, func(path string, info os.FileInfo, err error) error {
				if err != nil || info.IsDir() {
					return nil
				}
				rel, err := filepath.Rel(oldPromptsDir, path)
				if err != nil {
					return nil
				}
				targetPath := filepath.Join(personaDir, rel)
				if _, targetErr := os.Stat(targetPath); os.IsNotExist(targetErr) {
					if data, readErr := os.ReadFile(path); readErr == nil {
						_ = os.MkdirAll(filepath.Dir(targetPath), 0o755)
						_ = os.WriteFile(targetPath, data, 0o644)
					}
				}
				return nil
			})
		}
	}

	// Make sure the directory structure exists.
	dirs := []string{
		p.GlobalDir,
		p.RolesDir,
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create dir %s: %w", dir, err)
		}
	}

	// Check soul.md
	soulExists, err := fileExists(p.soulPath())
	if err != nil {
		return err
	}
	if !soulExists {
		return &SoulNeededError{}
	}

	// Check rules.md
	rulesExists, err := fileExists(p.RulesPath())
	if err != nil {
		return err
	}
	if !rulesExists {
		if err := os.WriteFile(p.RulesPath(), nil, 0o644); err != nil {
			return fmt.Errorf("write default rules: %w", err)
		}
	}

	return nil
}

// WriteDefaultSoul writes the fixed initial Soul content.
func (p *PromptConfig) WriteDefaultSoul() error {
	if err := os.MkdirAll(p.RolesDir, 0o755); err != nil {
		return fmt.Errorf("create soul dir: %w", err)
	}
	file, err := os.OpenFile(p.soulPath(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create soul: %w", err)
	}
	if _, err := file.WriteString(DefaultSoul); err != nil {
		return fmt.Errorf("write soul: %w", errors.Join(err, file.Close()))
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close soul: %w", err)
	}
	// A new Soul carries responsibilities only; the style lives in its own file.
	// Existing installs keep their Soul untouched and get no style file.
	return p.writeDefaultStyle()
}

// WriteSoulContent writes raw content to the soul.md file.
func (p *PromptConfig) WriteSoulContent(content string) error {
	if err := os.MkdirAll(p.RolesDir, 0o755); err != nil {
		return fmt.Errorf("create soul dir: %w", err)
	}
	if err := os.WriteFile(p.soulPath(), []byte(content), 0o644); err != nil {
		return fmt.Errorf("write soul: %w", err)
	}
	return nil
}

// WriteRulesContent writes raw content to the rules.md file.
func (p *PromptConfig) WriteRulesContent(content string) error {
	if err := os.MkdirAll(p.RolesDir, 0o755); err != nil {
		return fmt.Errorf("create rules dir: %w", err)
	}
	if err := os.WriteFile(p.RulesPath(), []byte(content), 0o644); err != nil {
		return fmt.Errorf("write rules: %w", err)
	}
	return nil
}

// readMD reads the contents of a markdown file.
func readMD(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// LoadGlobalRules scans the global directory for all *.md files except user.md
// and returns their content as a map of filename to content.
func LoadGlobalRules(globalDir string) (map[string]string, error) {
	entries, err := os.ReadDir(globalDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read global dir %s: %w", globalDir, err)
	}

	rules := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") || entry.Name() == "user.md" {
			continue
		}

		path := filepath.Join(globalDir, entry.Name())
		content, err := readMD(path)
		if err != nil {
			continue // Skip files that failed to read
		}

		rules[entry.Name()] = content
	}
	return rules, nil
}

// ReadSoulName extracts the assistant name from style.md, falling back to soul.md.
// It first checks the "- Name:" field in the Personalization section;
// if not found, falls back to "You are <name>," from the first line.
// Returns an empty string if the file doesn't exist or no name is found.
func ReadSoulName(promptCfg *PromptConfig) string {
	if name := styleName(promptCfg.ReadStyle()); name != "" {
		return name
	}
	data, err := os.ReadFile(promptCfg.soulPath())
	if err != nil {
		return ""
	}
	return extractSoulName(string(data))
}

// extractSoulName parses the assistant name from soul.md content.
// Priority: "- Name:" field in Personalization > "You are <name>," in first line.
func extractSoulName(content string) string {
	// 1. Try "- Name:" in Personalization section (user's configured display name)
	const namePrefix = "- Name:"
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, namePrefix) {
			name := strings.TrimSpace(trimmed[len(namePrefix):])
			if name != "" {
				return name
			}
		}
	}

	// 2. Fallback: "You are <name>, ..." on the first line. The default Soul
	// ("You are the user's personal assistant ...") has no name, and its first
	// comma sits on a later line, so only the first line is considered.
	const youPrefix = "You are "
	idx := strings.Index(content, youPrefix)
	if idx == -1 {
		return ""
	}
	after := content[idx+len(youPrefix):]
	if nl := strings.IndexByte(after, '\n'); nl >= 0 {
		after = after[:nl]
	}
	// e.g. "You are AgentX, a personal assistant" or "You are one of AgentX,AgentY, an assistant"
	for _, sep := range []string{", a ", ", an "} {
		if commaIdx := strings.Index(after, sep); commaIdx != -1 {
			return plausibleName(after[:commaIdx])
		}
	}
	if commaIdx := strings.Index(after, ","); commaIdx != -1 {
		return plausibleName(after[:commaIdx])
	}
	return ""
}

// plausibleName rejects a candidate that starts with an article: "the user's
// personal assistant" is a description, not a name.
func plausibleName(candidate string) string {
	name := strings.TrimSpace(candidate)
	lower := strings.ToLower(name)
	if name == "" || strings.HasPrefix(lower, "the ") || strings.HasPrefix(lower, "a ") || strings.HasPrefix(lower, "an ") {
		return ""
	}
	return name
}

// fileExists reports whether the given path exists.
func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
