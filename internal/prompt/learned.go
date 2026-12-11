package prompt

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Learned rules are standing instructions the user gave the assistant during a
// conversation. They live in persona/global/learned.md, so they reach the
// prompt, the hot reload and the Custom Rules editor exactly like any other
// global rule file, while rules.md stays entirely user-written.
const (
	// LearnedRulesFile is the file name inside the global persona directory.
	LearnedRulesFile = "learned.md"
	// LearnedRulesHeader is the fixed first line of learned.md.
	LearnedRulesHeader = "# Learned rules"
	// MaxLearnedRuleRunes bounds one rule; a rule is one short instruction.
	MaxLearnedRuleRunes = 300
	// LearnedRulesBudgetBytes is the recommended size of learned.md. Like the
	// other persona budgets it is a reminder, never a reason to refuse.
	LearnedRulesBudgetBytes = 2048
	// MaxLearnedRulesHistory is the number of snapshots kept for undo.
	MaxLearnedRulesHistory = 20

	learnedRulesNote      = "<!-- One rule per line. The assistant maintains this file; edit freely. -->"
	learnedSnapshotPrefix = "learned-"
)

// Rule sources recorded with each learned rule.
const (
	// RuleSourceUser marks a rule the user stated as a standing instruction.
	RuleSourceUser = "user"
	// RuleSourceAssistant marks a rule the assistant proposed and the user accepted.
	RuleSourceAssistant = "assistant"
)

// Rule change operations.
const (
	RuleOpAdd    = "add"
	RuleOpUpdate = "update"
	RuleOpRemove = "remove"
)

// Errors reported while changing learned rules.
var (
	ErrInvalidRule          = errors.New("invalid rule")
	ErrRuleNotFound         = errors.New("rule not found")
	ErrDuplicateRule        = errors.New("rule already exists")
	ErrNoLearnedRuleHistory = errors.New("no earlier learned rules version")
)

// LearnedRule is one line of learned.md.
type LearnedRule struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Source string `json:"source,omitempty"`
	Date   string `json:"date,omitempty"`
}

// RuleChange is one requested change to the learned rules.
type RuleChange struct {
	Op     string
	ID     string
	Text   string
	Source string
}

var (
	ruleMetaPattern = regexp.MustCompile(`<!--(.*?)-->\s*$`)
	ruleIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	ruleNumPattern  = regexp.MustCompile(`^r(\d{1,9})$`)
	ruleDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// LearnedRulesPath returns the learned.md path.
func (p *PromptConfig) LearnedRulesPath() string {
	return filepath.Join(p.GlobalDir, LearnedRulesFile)
}

// ReadLearnedRules returns the current learned.md content, or "" when it is missing.
func (p *PromptConfig) ReadLearnedRules() string {
	s, _ := readMD(p.LearnedRulesPath())
	return s
}

// ParseLearnedRules reads one rule per non-empty line. Headings and lines that
// are only a comment are skipped, and a leading list marker is optional, so a
// hand-edited file keeps working. A trailing comment carries the metadata;
// rules without a usable id get the next free one, deterministically, so the
// prompt and the tool agree on ids for the same content.
func ParseLearnedRules(content string) []LearnedRule {
	var rules []LearnedRule
	used := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		for _, marker := range []string{"- ", "* ", "+ "} {
			if strings.HasPrefix(text, marker) {
				text = strings.TrimSpace(text[len(marker):])
				break
			}
		}
		var r LearnedRule
		if loc := ruleMetaPattern.FindStringSubmatchIndex(text); loc != nil {
			parseRuleMeta(text[loc[2]:loc[3]], &r)
			text = text[:loc[0]]
		}
		r.Text = oneLine(text)
		if r.Text == "" {
			continue
		}
		if r.ID != "" && used[r.ID] {
			r.ID = ""
		}
		if r.ID != "" {
			used[r.ID] = true
		}
		rules = append(rules, r)
	}
	next := nextRuleNumber(rules)
	for i := range rules {
		if rules[i].ID == "" {
			rules[i].ID = "r" + strconv.Itoa(next)
			next++
		}
	}
	return rules
}

func parseRuleMeta(meta string, r *LearnedRule) {
	for _, field := range strings.Fields(meta) {
		switch {
		case strings.HasPrefix(field, "id:"):
			if id := field[len("id:"):]; ruleIDPattern.MatchString(id) {
				r.ID = id
			}
		case strings.HasPrefix(field, "src:"):
			r.Source = field[len("src:"):]
		case ruleDatePattern.MatchString(field):
			r.Date = field
		}
	}
}

func nextRuleNumber(rules []LearnedRule) int {
	max := 0
	for _, r := range rules {
		if m := ruleNumPattern.FindStringSubmatch(r.ID); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > max {
				max = n
			}
		}
	}
	return max + 1
}

// RenderLearnedRules renders rules in file form.
func RenderLearnedRules(rules []LearnedRule) string {
	var b strings.Builder
	b.WriteString(LearnedRulesHeader + "\n" + learnedRulesNote + "\n")
	if len(rules) > 0 {
		b.WriteString("\n")
	}
	for _, r := range rules {
		meta := "id:" + r.ID
		if r.Source != "" {
			meta += " src:" + r.Source
		}
		if r.Date != "" {
			meta += " " + r.Date
		}
		fmt.Fprintf(&b, "- %s <!-- %s -->\n", r.Text, meta)
	}
	return b.String()
}

// PromptLearnedRules renders the rules for the system prompt: the id stays so
// the assistant can update or remove a rule, the rest of the metadata is
// dropped. It returns "" when there are no rules.
func PromptLearnedRules(content string) string {
	rules := ParseLearnedRules(content)
	if len(rules) == 0 {
		return ""
	}
	var b strings.Builder
	for _, r := range rules {
		fmt.Fprintf(&b, "- [%s] %s\n", r.ID, r.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

// ApplyRuleChange applies one change and returns the new rule list and the
// rule that was added, updated or removed.
func ApplyRuleChange(rules []LearnedRule, c RuleChange, now time.Time) ([]LearnedRule, LearnedRule, error) {
	out := append([]LearnedRule(nil), rules...)
	switch c.Op {
	case RuleOpAdd:
		text, err := validRuleText(c.Text)
		if err != nil {
			return nil, LearnedRule{}, err
		}
		for _, r := range out {
			if sameRuleText(r.Text, text) {
				return nil, r, fmt.Errorf("%w as %s", ErrDuplicateRule, r.ID)
			}
		}
		r := LearnedRule{ID: "r" + strconv.Itoa(nextRuleNumber(out)), Text: text, Source: ruleSource(c.Source), Date: now.Format("2006-01-02")}
		return append(out, r), r, nil
	case RuleOpUpdate:
		text, err := validRuleText(c.Text)
		if err != nil {
			return nil, LearnedRule{}, err
		}
		i := ruleIndex(out, c.ID)
		if i < 0 {
			return nil, LearnedRule{}, fmt.Errorf("%w: %q", ErrRuleNotFound, c.ID)
		}
		for j, r := range out {
			if j != i && sameRuleText(r.Text, text) {
				return nil, r, fmt.Errorf("%w as %s", ErrDuplicateRule, r.ID)
			}
		}
		out[i] = LearnedRule{ID: out[i].ID, Text: text, Source: ruleSource(c.Source), Date: now.Format("2006-01-02")}
		return out, out[i], nil
	case RuleOpRemove:
		i := ruleIndex(out, c.ID)
		if i < 0 {
			return nil, LearnedRule{}, fmt.Errorf("%w: %q", ErrRuleNotFound, c.ID)
		}
		removed := out[i]
		return append(out[:i], out[i+1:]...), removed, nil
	default:
		return nil, LearnedRule{}, fmt.Errorf("%w: unknown op %q", ErrInvalidRule, c.Op)
	}
}

func validRuleText(text string) (string, error) {
	text = oneLine(text)
	if text == "" {
		return "", fmt.Errorf("%w: rule text is empty", ErrInvalidRule)
	}
	if strings.Contains(text, "<!--") || strings.Contains(text, "-->") {
		return "", fmt.Errorf("%w: rule text must not contain comment markers", ErrInvalidRule)
	}
	if n := len([]rune(text)); n > MaxLearnedRuleRunes {
		return "", fmt.Errorf("%w: rule has %d characters, the limit is %d; split it or state it more briefly", ErrInvalidRule, n, MaxLearnedRuleRunes)
	}
	if err := CheckSensitive(text); err != nil {
		return "", err
	}
	return text, nil
}

func sameRuleText(a, b string) bool {
	return strings.EqualFold(oneLine(a), oneLine(b))
}

func ruleSource(s string) string {
	if s == RuleSourceAssistant {
		return RuleSourceAssistant
	}
	return RuleSourceUser
}

func ruleIndex(rules []LearnedRule, id string) int {
	id = strings.TrimSpace(strings.Trim(strings.TrimSpace(id), "[]"))
	for i, r := range rules {
		if r.ID == id {
			return i
		}
	}
	return -1
}

// learnedMu serializes every learned.md mutation in this process: the
// assistant's tool and the Web Console editor both go through it.
var learnedMu sync.Mutex

// ChangeLearnedRule applies one change to learned.md, snapshotting the
// previous version for undo. It returns the affected rule and the full list
// after the change.
func (p *PromptConfig) ChangeLearnedRule(c RuleChange, now time.Time) (LearnedRule, []LearnedRule, error) {
	learnedMu.Lock()
	defer learnedMu.Unlock()
	current, err := readMD(p.LearnedRulesPath())
	if err != nil && !os.IsNotExist(err) {
		return LearnedRule{}, nil, err
	}
	rules := ParseLearnedRules(current)
	next, affected, err := ApplyRuleChange(rules, c, now)
	if err != nil {
		return affected, rules, err
	}
	if err := p.saveLearnedRulesLocked(RenderLearnedRules(next)); err != nil {
		return LearnedRule{}, rules, err
	}
	return affected, next, nil
}

// SaveLearnedRules replaces learned.md with content (a direct edit), keeping
// the previous version for undo. Writing identical content is a no-op.
func (p *PromptConfig) SaveLearnedRules(content string) error {
	learnedMu.Lock()
	defer learnedMu.Unlock()
	return p.saveLearnedRulesLocked(content)
}

// DeleteLearnedRules removes learned.md, keeping the previous version for undo.
func (p *PromptConfig) DeleteLearnedRules() error {
	learnedMu.Lock()
	defer learnedMu.Unlock()
	current, err := readMD(p.LearnedRulesPath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := p.snapshotLearnedRules(current); err != nil {
		return err
	}
	return os.Remove(p.LearnedRulesPath())
}

func (p *PromptConfig) saveLearnedRulesLocked(content string) error {
	current, err := readMD(p.LearnedRulesPath())
	switch {
	case err == nil && current == content:
		return nil
	case err == nil:
		if err := p.snapshotLearnedRules(current); err != nil {
			return err
		}
	case os.IsNotExist(err):
		// Undo of the first save restores an empty file, which carries no rules.
		if err := p.snapshotLearnedRules(""); err != nil {
			return err
		}
	default:
		return err
	}
	return writeFileAtomic(p.LearnedRulesPath(), content)
}

func (p *PromptConfig) snapshotLearnedRules(content string) error {
	dir := p.profileHistoryDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create history dir: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405.000000000")
	if err := writeNewSnapshot(dir, learnedSnapshotPrefix, stamp, content); err != nil {
		return err
	}
	pruneSnapshots(listSnapshots(dir, learnedSnapshotPrefix), MaxLearnedRulesHistory)
	return nil
}

// CanUndoLearnedRules reports whether an earlier version exists.
func (p *PromptConfig) CanUndoLearnedRules() bool {
	return len(listSnapshots(p.profileHistoryDir(), learnedSnapshotPrefix)) > 0
}

// UndoLearnedRules restores the most recent snapshot and consumes it.
func (p *PromptConfig) UndoLearnedRules() (string, error) {
	learnedMu.Lock()
	defer learnedMu.Unlock()
	snaps := listSnapshots(p.profileHistoryDir(), learnedSnapshotPrefix)
	if len(snaps) == 0 {
		return "", ErrNoLearnedRuleHistory
	}
	last := snaps[len(snaps)-1]
	content, err := readMD(last)
	if err != nil {
		return "", fmt.Errorf("read snapshot: %w", err)
	}
	if err := writeFileAtomic(p.LearnedRulesPath(), content); err != nil {
		return "", err
	}
	_ = os.Remove(last)
	return content, nil
}

// writeFileAtomic replaces path through a temporary file in the same
// directory. The temporary name does not end in .md, so neither the prompt
// loader nor the hot reload ever sees a partial rule file.
func writeFileAtomic(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	tmpName := tmp.Name()
	_, werr := tmp.WriteString(content)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmpName, 0o644)
	}
	if werr == nil {
		werr = os.Rename(tmpName, path)
	}
	if werr != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write %s: %w", filepath.Base(path), werr)
	}
	return nil
}
