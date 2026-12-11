package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"gopkg.in/yaml.v3"
)

// MaxSkillDiscoveryDepth is the maximum number of directory levels below a
// configured skills root that discovery traverses.
const MaxSkillDiscoveryDepth = 6

// --- Package-level Logger ---------------------------------------------------

// pkgLogger is an optional logger instance for the skill package, set via SetPackageLogger.
// Used to log non-fatal errors during Skill loading (e.g., failure to parse a single SKILL.md).
var pkgLogger *logger.Logger

// SetPackageLogger sets the global logger instance for the skill package.
// Should be called once at program startup.
func SetPackageLogger(l *logger.Logger) {
	pkgLogger = l
}

// --- SKILL.md File Loader ---------------------------------------------------

// SkillMDConfig is the YAML frontmatter for SKILL.md
//
// Aligns with Claude Code's Skill frontmatter fields.
type SkillMDConfig struct {
	Name                   string         `yaml:"name"`
	Description            string         `yaml:"description"`
	WhenToUse              string         `yaml:"when_to_use"`
	AllowedTools           string         `yaml:"allowed-tools"`
	DisableModelInvocation bool           `yaml:"disable-model-invocation"`
	UserInvocable          *bool          `yaml:"user-invocable"` // Pointer distinguishes between "unset" and "false"
	Context                string         `yaml:"context"`
	Agent                  string         `yaml:"agent"`
	Triggers               []string       `yaml:"triggers"`
	Metadata               map[string]any `yaml:"metadata"`
	RequiredEnv            []string       `yaml:"required_env"`
	RequiredEnvDash        []string       `yaml:"required-env"`
}

// ParseSkillMD parses a single SKILL.md file.
//
// File format:
//
//	---
//	name: my-skill
//	description: What this skill does
//	allowed-tools: Bash(git:*),Read,Edit(src/**/*.ts)
//	disable-model-invocation: false
//	user-invocable: true
//	context: fork
//	agent: Explore
//	---
//	# Skill Instructions
//	The actual markdown content...
func ParseSkillMD(path string) (*Skill, error) {
	data, err := readSkillMarkdown(path)
	if err != nil {
		return nil, fmt.Errorf("read skill md: %w", err)
	}

	cfg, body, err := parseFrontmatter(data)
	if err != nil {
		return nil, fmt.Errorf("parse frontmatter %s: %w", path, err)
	}

	// name: frontmatter > directory name
	name := cfg.Name
	if name == "" {
		name = skillNameFromPath(path)
	}

	// description: frontmatter > first paragraph of body
	desc := cfg.Description
	if desc == "" {
		desc = firstParagraph(body)
	}

	// user-invocable: defaults to true, *bool distinguishes between "unset" and "false"
	userInvocable := true
	if cfg.UserInvocable != nil {
		userInvocable = *cfg.UserInvocable
	}

	// allowed-tools: parses comma-separated pattern string
	var allowedTools []string
	if cfg.AllowedTools != "" {
		allowedTools = ParseAllowedTools(cfg.AllowedTools)
	}

	// filePath: absolute path
	absPath, _ := filepath.Abs(path)

	return &Skill{
		ID:                     name,
		Name:                   name,
		Description:            desc,
		WhenToUse:              cfg.WhenToUse,
		Instructions:           strings.TrimSpace(body),
		AllowedTools:           allowedTools,
		DisableModelInvocation: cfg.DisableModelInvocation,
		UserInvocable:          userInvocable,
		Context:                cfg.Context,
		Agent:                  cfg.Agent,
		FilePath:               absPath,
		Dir:                    filepath.Dir(absPath),
		Triggers:               cfg.Triggers,
		RequiredEnv:            getRequiredEnv(cfg),
	}, nil
}

// LoadSkillsFromDir loads all SKILL.md files from a directory.
//
// Directory structure:
//
//	dir/
//	  <skill-name>/
//	    SKILL.md
//	  <another-skill>/
//	    SKILL.md
//
// Skill roots may contain grouping directories (for example @user/skill).
// Discovery traverses at most MaxSkillDiscoveryDepth levels and stops below a
// directory as soon as it finds a supported entrypoint.
// Returns nil, nil if the directory does not exist.
func LoadSkillsFromDir(dir string) ([]*Skill, error) {
	rootInfo, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			if pkgLogger != nil {
				pkgLogger.Debug(logger.CatApp, "skill: directory not found, skipping",
					"dir", dir)
			}
			return nil, nil
		}
		return nil, fmt.Errorf("stat skills dir %s: %w", dir, err)
	}
	if !rootInfo.IsDir() {
		return nil, fmt.Errorf("skills path %s is not a directory", dir)
	}

	files, err := discoverSkillFiles(dir)
	if err != nil {
		return nil, err
	}
	loaded := 0
	seen := make(map[string]struct{})
	selectedPath := make(map[string]string)
	var skills []*Skill
	for _, skillFile := range files {
		md, err := ParseSkillMD(skillFile.path)
		if err != nil {
			// Failure to load a single skill does not block others.
			if pkgLogger != nil {
				pkgLogger.Warn(logger.CatApp, "skill: load failed",
					"path", skillFile.path, "err", err.Error())
			}
			continue
		}
		if _, exists := seen[md.ID]; exists {
			if pkgLogger != nil {
				pkgLogger.Warn(logger.CatApp, "skill: duplicate id in directory",
					"id", md.ID, "selected", selectedPath[md.ID], "ignored", skillFile.path)
			}
			continue
		}
		seen[md.ID] = struct{}{}
		selectedPath[md.ID] = skillFile.path
		skills = append(skills, md)
		loaded++
	}

	if pkgLogger != nil && loaded > 0 {
		pkgLogger.Info(logger.CatApp, "skill: loaded from directory",
			"dir", dir, "count", loaded)
	}
	return skills, nil
}

type discoveredSkillFile struct {
	path  string
	depth int
}

// discoverSkillFiles returns candidates in deterministic precedence order:
// shallower paths win, then lexical relative path order.
func discoverSkillFiles(root string) ([]discoveredSkillFile, error) {
	var found []discoveredSkillFile
	if err := walkSkillTree(root, 0, newAncestorSet(root), func(path string, depth int) error {
		found = append(found, discoveredSkillFile{path: path, depth: depth})
		return nil
	}, nil); err != nil {
		return nil, err
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].depth != found[j].depth {
			return found[i].depth < found[j].depth
		}
		return found[i].path < found[j].path
	})
	return found, nil
}

// DiscoverSkillDirectories returns the root and every directory that must be
// watched for changes under it, using the same traversal and stop rules as the
// loader. It is exported for the runtime watcher so loading and hot reload do
// not drift apart.
func DiscoverSkillDirectories(root string) ([]string, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("skills path %s is not a directory", root)
	}
	result := []string{filepath.Clean(root)}
	err = walkSkillTree(filepath.Clean(root), 0, newAncestorSet(root), nil, func(path string, depth int) error {
		result = append(result, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ancestorSet holds the resolved real paths of the directories on the current
// traversal stack. Symlinked directories are followed, so a link pointing back
// at one of its own ancestors would otherwise loop until the depth limit.
type ancestorSet map[string]struct{}

func newAncestorSet(root string) ancestorSet {
	set := ancestorSet{}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		set[real] = struct{}{}
	}
	return set
}

func walkSkillTree(parent string, parentDepth int, ancestors ancestorSet, onSkill func(string, int) error, onDir func(string, int) error) error {
	if parentDepth >= MaxSkillDiscoveryDepth {
		return nil
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read skills dir %s: %w", parent, err)
	}
	for _, entry := range entries {
		if shouldSkipSkillDirectory(entry.Name()) {
			continue
		}
		path := filepath.Join(parent, entry.Name())
		// Stat follows symlinks: a linked skill directory is treated like a
		// real one. Dangling links fail here and are skipped.
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		if _, cycle := ancestors[real]; cycle {
			if pkgLogger != nil {
				pkgLogger.Warn(logger.CatApp, "skill: symlink cycle skipped",
					"path", path, "target", real)
			}
			continue
		}
		depth := parentDepth + 1
		if onDir != nil {
			if err := onDir(path, depth); err != nil {
				return err
			}
		}
		if file, err := findSkillMarkdownFile(path); err == nil {
			if onSkill != nil {
				if err := onSkill(file, depth); err != nil {
					return err
				}
			}
			continue
		}
		ancestors[real] = struct{}{}
		err = walkSkillTree(path, depth, ancestors, onSkill, onDir)
		delete(ancestors, real)
		if err != nil {
			return err
		}
	}
	return nil
}

func shouldSkipSkillDirectory(name string) bool {
	return name == "node_modules" || strings.HasPrefix(name, ".")
}

// findSkillMarkdownFile accepts the filenames used by ClawHub and older
// Claude/OpenClaw skill packages. ClawHub installs packages as directories;
// SoloQueue only needs to discover their entrypoint and never manages them.
func findSkillMarkdownFile(dir string) (string, error) {
	for _, name := range []string{"SKILL.md", "skill.md", "skills.md"} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", os.ErrNotExist
}

// readSkillMarkdown reads a skill entrypoint, following symlinks.
func readSkillMarkdown(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("skill markdown is not a regular file")
	}
	return os.ReadFile(path)
}

// LoadSkillsFromDirs loads skills from multiple directories by priority.
//
// The keys of 'dirs' are scope identifiers ("plugin", "user", "project"), and values are directory paths.
// Lower priority skills are loaded first, higher priority skills loaded later will overwrite skills with the same name.
// Priority order: plugin → user → project (project has the highest priority).
func LoadSkillsFromDirs(dirs map[string]string) ([]*Skill, error) {
	order := []string{"plugin", "user", "project"}
	seen := make(map[string]*Skill)
	for _, scope := range order {
		dir, ok := dirs[scope]
		if !ok || dir == "" {
			continue
		}
		skills, err := LoadSkillsFromDir(dir)
		if err != nil {
			return nil, fmt.Errorf("load %s skills: %w", scope, err)
		}
		for _, s := range skills {
			seen[s.ID] = s // Later loads overwrite earlier ones
		}
	}
	result := make([]*Skill, 0, len(seen))
	for _, s := range seen {
		result = append(result, s)
	}
	return result, nil
}

// --- Internal Helpers -------------------------------------------------------

// parseFrontmatter parses the YAML frontmatter and body from SKILL.md content.
func parseFrontmatter(data []byte) (SkillMDConfig, string, error) {
	var cfg SkillMDConfig

	content := string(data)

	// Detect --- separator
	if !strings.HasPrefix(content, "---") {
		// No frontmatter, treat entire content as body
		return cfg, content, nil
	}

	// Split by line, find the second "---" on a line by itself
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], "\r") != "---" {
		return cfg, content, nil
	}

	endLineIdx := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], "\r") == "---" {
			endLineIdx = i
			break
		}
	}

	if endLineIdx < 0 {
		// Closing --- not found
		return cfg, content, nil
	}

	// Join frontmatter lines
	fmLines := lines[1:endLineIdx]
	fm := strings.Join(fmLines, "\n")

	// Join body lines
	bodyLines := lines[endLineIdx+1:]
	body := strings.Join(bodyLines, "\n")

	if err := yaml.Unmarshal([]byte(fm), &cfg); err != nil {
		return cfg, body, fmt.Errorf("yaml unmarshal: %w", err)
	}

	return cfg, body, nil
}

// skillNameFromPath extracts the skill name (parent directory name) from the file path.
//
//	/home/user/.soloqueue/skills/commit/SKILL.md → "commit"
func skillNameFromPath(path string) string {
	return filepath.Base(filepath.Dir(path))
}

// firstParagraph extracts the first paragraph of the markdown body as the description.
func firstParagraph(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	// Take content before the first empty line or heading
	lines := strings.Split(body, "\n")
	var para []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" && len(para) > 0 {
			break
		}
		// Skip heading lines
		if strings.HasPrefix(trimmed, "#") {
			if len(para) > 0 {
				break
			}
			continue
		}
		if trimmed != "" {
			para = append(para, trimmed)
		}
	}
	desc := strings.Join(para, " ")
	// Truncate overly long descriptions
	if len(desc) > 200 {
		desc = desc[:197] + "..."
	}
	return desc
}

func getRequiredEnv(cfg SkillMDConfig) []string {
	var envs []string
	if len(cfg.RequiredEnv) > 0 {
		envs = cfg.RequiredEnv
	} else if len(cfg.RequiredEnvDash) > 0 {
		envs = cfg.RequiredEnvDash
	}

	// ClawHub packages commonly use one of these metadata namespaces. Accept
	// aliases so package metadata remains portable across compatible clients.
	if cfg.Metadata != nil {
		for _, namespace := range []string{"openclaw", "clawdbot", "clawdis"} {
			metadata, ok := cfg.Metadata[namespace].(map[string]any)
			if !ok {
				continue
			}
			requires, ok := metadata["requires"].(map[string]any)
			if !ok {
				continue
			}
			switch envList := requires["env"].(type) {
			case []any:
				for _, item := range envList {
					if str, ok := item.(string); ok {
						envs = append(envs, str)
					}
				}
			case []string:
				envs = append(envs, envList...)
			}
		}
	}

	// Remove duplicates and empty strings
	seen := make(map[string]bool)
	var uniqueEnvs []string
	for _, env := range envs {
		env = strings.TrimSpace(env)
		if env != "" && !seen[env] {
			seen[env] = true
			uniqueEnvs = append(uniqueEnvs, env)
		}
	}
	return uniqueEnvs
}
