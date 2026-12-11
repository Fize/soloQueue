package prompt

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var learnedNow = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

func newLearnedConfig(t *testing.T) *PromptConfig {
	t.Helper()
	dir := t.TempDir()
	return &PromptConfig{RolesDir: filepath.Join(dir, "persona", "roles"), GlobalDir: filepath.Join(dir, "persona", "global")}
}

func TestParseLearnedRulesToleratesHandEdits(t *testing.T) {
	content := strings.Join([]string{
		"# Learned rules",
		"<!-- One rule per line. -->",
		"",
		"- Reply without tables <!-- id:r2 src:user 2026-11-02 -->",
		"* Use the cloud docs skill for plans",
		"plain line without marker",
		"- duplicated id <!-- id:r2 -->",
		"- <!-- id:r9 -->",
	}, "\n")
	rules := ParseLearnedRules(content)
	want := []LearnedRule{
		{ID: "r2", Text: "Reply without tables", Source: "user", Date: "2026-11-02"},
		{ID: "r3", Text: "Use the cloud docs skill for plans"},
		{ID: "r4", Text: "plain line without marker"},
		{ID: "r5", Text: "duplicated id"},
	}
	if len(rules) != len(want) {
		t.Fatalf("rules = %+v, want %+v", rules, want)
	}
	for i := range want {
		if rules[i] != want[i] {
			t.Errorf("rule %d = %+v, want %+v", i, rules[i], want[i])
		}
	}
}

func TestRenderLearnedRulesRoundTrips(t *testing.T) {
	rules := []LearnedRule{
		{ID: "r1", Text: "Answer first", Source: RuleSourceUser, Date: "2026-12-01"},
		{ID: "r4", Text: "No emoji", Source: RuleSourceAssistant, Date: "2026-12-02"},
	}
	rendered := RenderLearnedRules(rules)
	if !strings.HasPrefix(rendered, LearnedRulesHeader+"\n") {
		t.Fatalf("missing header: %q", rendered)
	}
	got := ParseLearnedRules(rendered)
	if len(got) != 2 || got[0] != rules[0] || got[1] != rules[1] {
		t.Fatalf("round trip = %+v, want %+v", got, rules)
	}
}

func TestPromptLearnedRulesKeepsIDsAndDropsMetadata(t *testing.T) {
	content := RenderLearnedRules([]LearnedRule{{ID: "r7", Text: "Plans go to the cloud", Source: "user", Date: "2026-11-02"}})
	got := PromptLearnedRules(content)
	if got != "- [r7] Plans go to the cloud" {
		t.Fatalf("prompt rendering = %q", got)
	}
	if PromptLearnedRules(RenderLearnedRules(nil)) != "" {
		t.Fatal("a file without rules must render nothing")
	}
}

func TestApplyRuleChange(t *testing.T) {
	rules, added, err := ApplyRuleChange(nil, RuleChange{Op: RuleOpAdd, Text: "  Reply \n without tables ", Source: "assistant"}, learnedNow)
	if err != nil {
		t.Fatal(err)
	}
	if added != (LearnedRule{ID: "r1", Text: "Reply without tables", Source: RuleSourceAssistant, Date: "2026-12-11"}) {
		t.Fatalf("added = %+v", added)
	}

	if _, dup, err := ApplyRuleChange(rules, RuleChange{Op: RuleOpAdd, Text: "reply WITHOUT tables"}, learnedNow); !errors.Is(err, ErrDuplicateRule) || dup.ID != "r1" {
		t.Fatalf("duplicate add: err=%v rule=%+v", err, dup)
	}

	rules, _, err = ApplyRuleChange(rules, RuleChange{Op: RuleOpAdd, Text: "Answer first", Source: "bogus"}, learnedNow)
	if err != nil || rules[1].ID != "r2" || rules[1].Source != RuleSourceUser {
		t.Fatalf("second add: err=%v rules=%+v", err, rules)
	}

	rules, updated, err := ApplyRuleChange(rules, RuleChange{Op: RuleOpUpdate, ID: "[r1]", Text: "Use tables only for comparisons"}, learnedNow)
	if err != nil || updated.ID != "r1" || rules[0].Text != "Use tables only for comparisons" {
		t.Fatalf("update: err=%v rules=%+v", err, rules)
	}
	if _, _, err := ApplyRuleChange(rules, RuleChange{Op: RuleOpUpdate, ID: "r2", Text: "use tables only for comparisons"}, learnedNow); !errors.Is(err, ErrDuplicateRule) {
		t.Fatalf("update into a duplicate must fail, got %v", err)
	}

	rules, removed, err := ApplyRuleChange(rules, RuleChange{Op: RuleOpRemove, ID: "r1"}, learnedNow)
	if err != nil || removed.ID != "r1" || len(rules) != 1 || rules[0].ID != "r2" {
		t.Fatalf("remove: err=%v rules=%+v", err, rules)
	}
	// Ids are never reused after a removal of the highest id.
	rules, again, _ := ApplyRuleChange(rules, RuleChange{Op: RuleOpAdd, Text: "Third"}, learnedNow)
	if again.ID != "r3" {
		t.Fatalf("new id = %q, want r3 (rules %+v)", again.ID, rules)
	}

	for name, c := range map[string]RuleChange{
		"missing id":      {Op: RuleOpRemove, ID: "r99"},
		"empty text":      {Op: RuleOpAdd, Text: "  "},
		"too long":        {Op: RuleOpAdd, Text: strings.Repeat("x", MaxLearnedRuleRunes+1)},
		"comment markers": {Op: RuleOpAdd, Text: "a <!-- id:r1 --> b"},
		"secret":          {Op: RuleOpAdd, Text: "use api_key=abcdef123456"},
		"unknown op":      {Op: "rename", ID: "r2"},
	} {
		if _, _, err := ApplyRuleChange(rules, c, learnedNow); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestChangeLearnedRuleSnapshotsAndUndo(t *testing.T) {
	cfg := newLearnedConfig(t)
	if cfg.CanUndoLearnedRules() {
		t.Fatal("no history expected before the first change")
	}
	if _, _, err := cfg.ChangeLearnedRule(RuleChange{Op: RuleOpAdd, Text: "Answer first"}, learnedNow); err != nil {
		t.Fatal(err)
	}
	first := cfg.ReadLearnedRules()
	if _, rules, err := cfg.ChangeLearnedRule(RuleChange{Op: RuleOpAdd, Text: "No emoji"}, learnedNow); err != nil || len(rules) != 2 {
		t.Fatalf("second add: err=%v rules=%+v", err, rules)
	}

	restored, err := cfg.UndoLearnedRules()
	if err != nil || restored != first || cfg.ReadLearnedRules() != first {
		t.Fatalf("undo restored %q (err %v), want %q", restored, err, first)
	}
	// Undoing the first change leaves a file without rules.
	if _, err := cfg.UndoLearnedRules(); err != nil {
		t.Fatal(err)
	}
	if got := ParseLearnedRules(cfg.ReadLearnedRules()); len(got) != 0 {
		t.Fatalf("rules after undoing everything = %+v", got)
	}
	if _, err := cfg.UndoLearnedRules(); !errors.Is(err, ErrNoLearnedRuleHistory) {
		t.Fatalf("expected ErrNoLearnedRuleHistory, got %v", err)
	}

	// A failed change writes nothing and leaves no snapshot behind.
	if _, _, err := cfg.ChangeLearnedRule(RuleChange{Op: RuleOpRemove, ID: "r1"}, learnedNow); !errors.Is(err, ErrRuleNotFound) {
		t.Fatalf("expected ErrRuleNotFound, got %v", err)
	}
	if cfg.CanUndoLearnedRules() {
		t.Fatal("a failed change must not create a snapshot")
	}
}

func TestLearnedRulesHistoryIsSeparateFromUserProfile(t *testing.T) {
	cfg := newLearnedConfig(t)
	if err := cfg.SaveUserProfile("# About me\n"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SaveUserProfile("# About me\n- Role / occupation: dev\n"); err != nil {
		t.Fatal(err)
	}
	if cfg.CanUndoLearnedRules() {
		t.Fatal("user profile snapshots must not count as learned rule history")
	}
	if err := cfg.SaveLearnedRules("- a rule\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.UndoLearnedRules(); err != nil {
		t.Fatal(err)
	}
	if !cfg.CanUndoUserProfile() {
		t.Fatal("undoing learned rules must not consume user profile history")
	}
}

func TestDeleteLearnedRulesCanBeUndone(t *testing.T) {
	cfg := newLearnedConfig(t)
	if err := cfg.SaveLearnedRules("- keep me\n"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.DeleteLearnedRules(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.LearnedRulesPath()); !os.IsNotExist(err) {
		t.Fatalf("learned.md still exists: %v", err)
	}
	if got, err := cfg.UndoLearnedRules(); err != nil || got != "- keep me\n" {
		t.Fatalf("undo after delete = %q, %v", got, err)
	}
}

func TestBuildPromptRendersLearnedRules(t *testing.T) {
	cfg := newLearnedConfig(t)
	if err := os.MkdirAll(cfg.RolesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cfg.WriteSoulContent(DefaultSoul); err != nil {
		t.Fatal(err)
	}
	if err := cfg.WriteRulesContent(""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfg.ChangeLearnedRule(RuleChange{Op: RuleOpAdd, Text: "Reply without tables"}, learnedNow); err != nil {
		t.Fatal(err)
	}
	got, err := cfg.BuildPrompt(nil, nil, "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "## learned.md\n- [r1] Reply without tables") {
		t.Fatalf("prompt does not carry the learned rule:\n%s", got)
	}
	if strings.Contains(got, "src:user") || strings.Contains(got, "One rule per line") {
		t.Fatal("rule metadata and the file note must not reach the prompt")
	}

	if _, _, err := cfg.ChangeLearnedRule(RuleChange{Op: RuleOpRemove, ID: "r1"}, learnedNow); err != nil {
		t.Fatal(err)
	}
	got, err = cfg.BuildPrompt(nil, nil, "", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "## learned.md") {
		t.Fatal("an empty learned.md must not add a section to the prompt")
	}
}

func TestDefaultRulesSeparateRulesFromMemory(t *testing.T) {
	for _, want := range []string{"### Learned Rules", "ManageRule", "not a memory"} {
		if !strings.Contains(DefaultRules, want) {
			t.Errorf("DefaultRules must mention %q", want)
		}
	}
	if !strings.Contains(MemoryUsePolicy, "do not save it with Remember") {
		t.Error("the shared memory policy must keep standing instructions out of memory")
	}
}
