package prompt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// These sizes are recommendations shown to the user as a reminder that the
// content is sent with every message. They are never enforced: saving, prompt
// assembly and the reflection all use the full content.
const (
	// StyleBudgetBytes is the recommended size of style.md.
	StyleBudgetBytes = 2048
	// UserProfileBudgetBytes is the recommended size of user.md.
	UserProfileBudgetBytes = 1536
)

// StylePath returns the style.md path (user-owned communication baseline).
func (p *PromptConfig) StylePath() string {
	return filepath.Join(p.RolesDir, "style.md")
}

// UserProfilePath returns the user.md path (user-provided basic information).
func (p *PromptConfig) UserProfilePath() string {
	return filepath.Join(p.GlobalDir, "user.md")
}

// ReadStyle returns the current style.md content, or "" when it is missing.
func (p *PromptConfig) ReadStyle() string {
	s, _ := readMD(p.StylePath())
	return s
}

// ReadUserProfile returns the current user.md content, or "" when it is missing.
func (p *PromptConfig) ReadUserProfile() string {
	s, _ := readMD(p.UserProfilePath())
	return s
}

// WriteStyleContent writes style.md.
func (p *PromptConfig) WriteStyleContent(content string) error {
	return writeText(p.StylePath(), content)
}

// WriteUserProfileContent writes user.md.
func (p *PromptConfig) WriteUserProfileContent(content string) error {
	return writeText(p.UserProfilePath(), content)
}

func writeText(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}

// writeDefaultStyle creates style.md with DefaultStyle unless it already exists.
func (p *PromptConfig) writeDefaultStyle() error {
	file, err := os.OpenFile(p.StylePath(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("create style: %w", err)
	}
	if _, err := file.WriteString(DefaultStyle); err != nil {
		return fmt.Errorf("write style: %w", errors.Join(err, file.Close()))
	}
	return file.Close()
}

// styleName extracts the "- Name:" field from style content.
func styleName(style string) string {
	const namePrefix = "- Name:"
	for _, line := range strings.Split(style, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, namePrefix) {
			if name := strings.TrimSpace(trimmed[len(namePrefix):]); name != "" {
				return name
			}
		}
	}
	return ""
}

// ResetSoul restores the default Soul. A missing style.md is recreated so a
// legacy Soul that carried the style does not leave the assistant without one.
func (p *PromptConfig) ResetSoul() error {
	if err := p.WriteSoulContent(DefaultSoul); err != nil {
		return err
	}
	return p.writeDefaultStyle()
}

// ResetStyle restores the default style guidance but keeps the assistant's
// current name, which lives on the first line of style.md: a user who renamed
// the assistant did not ask to lose that by resetting the tone. When style.md
// has no name (it is missing, or the name still comes from a legacy Soul) the
// name the assistant currently answers to is kept the same way. It returns the
// content that was written.
func (p *PromptConfig) ResetStyle() (string, error) {
	name := styleName(p.ReadStyle())
	if name == "" {
		name = extractSoulName(readOptionalFile(p.soulPath()))
	}
	content := DefaultStyle
	if name != "" {
		lines := strings.SplitN(DefaultStyle, "\n", 2)
		content = "- Name: " + name + "\n" + lines[1]
	}
	if err := p.WriteStyleContent(content); err != nil {
		return "", err
	}
	return content, nil
}

func readOptionalFile(path string) string {
	s, _ := readMD(path)
	return s
}
