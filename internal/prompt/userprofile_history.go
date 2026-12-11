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
	stamp := time.Now().UTC().Format("20060102T150405.000000000")
	if err := writeNewSnapshot(dir, userProfileSnapshotPrefix, stamp, content); err != nil {
		return err
	}
	pruneSnapshots(p.userProfileSnapshots(), MaxUserProfileHistory)
	return nil
}

const userProfileSnapshotPrefix = "user-"

// pruneSnapshots removes the oldest snapshots beyond keep.
func pruneSnapshots(snaps []string, keep int) {
	for len(snaps) > keep {
		_ = os.Remove(snaps[0])
		snaps = snaps[1:]
	}
}

// writeNewSnapshot creates a snapshot file whose name sorts after every earlier
// one. Clocks with coarse resolution (notably Windows) can return the same
// timestamp for consecutive saves, so a fixed-width sequence breaks ties and
// O_EXCL guarantees an existing snapshot is never overwritten.
func writeNewSnapshot(dir, prefix, stamp, content string) error {
	for seq := 0; seq < 10000; seq++ {
		path := filepath.Join(dir, fmt.Sprintf("%s%s-%04d.md", prefix, stamp, seq))
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("write snapshot: %w", err)
		}
		_, werr := f.WriteString(content)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(path)
			return fmt.Errorf("write snapshot: %w", werr)
		}
		return nil
	}
	return fmt.Errorf("write snapshot: too many snapshots at %s", stamp)
}

// userProfileSnapshots lists snapshot paths, oldest first.
func (p *PromptConfig) userProfileSnapshots() []string {
	return listSnapshots(p.profileHistoryDir(), userProfileSnapshotPrefix)
}

// listSnapshots lists the snapshot paths in dir with the given prefix, oldest first.
func listSnapshots(dir, prefix string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".md") {
			out = append(out, filepath.Join(dir, e.Name()))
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
