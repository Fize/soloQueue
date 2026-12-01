package prompt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MaxUserProfileHistory is the number of snapshots kept for undo.
const MaxUserProfileHistory = 10

// ErrNoUserProfileHistory is returned when there is nothing to undo.
var ErrNoUserProfileHistory = errors.New("no earlier user profile version")

func (p *PromptConfig) profileHistoryDir() string {
	return filepath.Join(p.GlobalDir, ".history")
}

// SaveUserProfile snapshots the current user.md (when it exists) and writes content.
// Writing identical content is a no-op.
func (p *PromptConfig) SaveUserProfile(content string) error {
	current, err := readMD(p.UserProfilePath())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && current == content {
		return nil
	}
	if err == nil {
		if err := p.snapshotUserProfile(current); err != nil {
			return err
		}
	}
	return p.WriteUserProfileContent(content)
}

func (p *PromptConfig) snapshotUserProfile(content string) error {
	dir := p.profileHistoryDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create history dir: %w", err)
	}
	name := fmt.Sprintf("user-%s.md", time.Now().UTC().Format("20060102T150405.000000000"))
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		return fmt.Errorf("write snapshot: %w", err)
	}
	snaps := p.userProfileSnapshots()
	for len(snaps) > MaxUserProfileHistory {
		_ = os.Remove(snaps[0])
		snaps = snaps[1:]
	}
	return nil
}

// userProfileSnapshots lists snapshot paths, oldest first.
func (p *PromptConfig) userProfileSnapshots() []string {
	entries, err := os.ReadDir(p.profileHistoryDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "user-") && strings.HasSuffix(e.Name(), ".md") {
			out = append(out, filepath.Join(p.profileHistoryDir(), e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// CanUndoUserProfile reports whether an earlier version exists.
func (p *PromptConfig) CanUndoUserProfile() bool {
	return len(p.userProfileSnapshots()) > 0
}

// UndoUserProfile restores the most recent snapshot and consumes it.
// It returns the restored content.
func (p *PromptConfig) UndoUserProfile() (string, error) {
	snaps := p.userProfileSnapshots()
	if len(snaps) == 0 {
		return "", ErrNoUserProfileHistory
	}
	last := snaps[len(snaps)-1]
	content, err := readMD(last)
	if err != nil {
		return "", fmt.Errorf("read snapshot: %w", err)
	}
	if err := p.WriteUserProfileContent(content); err != nil {
		return "", err
	}
	_ = os.Remove(last)
	return content, nil
}
