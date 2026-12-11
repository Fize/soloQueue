package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSkillMD_WithFrontmatter(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "my-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := `---
name: my-skill
description: A test skill
allowed-tools: Read,Bash(git:*)
user-invocable: true
---
# My Skill

Do the thing.
`
	path := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	md, err := ParseSkillMD(path)
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	if md.ID != "my-skill" {
		t.Errorf("ID = %q, want %q", md.ID, "my-skill")
	}
	if md.Description != "A test skill" {
		t.Errorf("Description = %q, want %q", md.Description, "A test skill")
	}
	if md.Instructions != "# My Skill\n\nDo the thing." {
		t.Errorf("Instructions = %q", md.Instructions)
	}
	if md.FilePath == "" {
		t.Error("FilePath should not be empty for MDSkill")
	}
	if !strings.HasSuffix(filepath.ToSlash(md.FilePath), "my-skill/SKILL.md") {
		t.Errorf("FilePath = %q, should end with my-skill/SKILL.md", md.FilePath)
	}
	if !md.UserInvocable {
		t.Error("UserInvocable should be true")
	}
	if len(md.AllowedTools) != 2 {
		t.Errorf("AllowedTools = %v, want 2 items", md.AllowedTools)
	}
	if md.AllowedTools[0] != "Read" {
		t.Errorf("AllowedTools[0] = %q, want %q", md.AllowedTools[0], "Read")
	}
	if md.AllowedTools[1] != "Bash(git:*)" {
		t.Errorf("AllowedTools[1] = %q, want %q", md.AllowedTools[1], "Bash(git:*)")
	}
}

func TestParseSkillMD_BackwardCompatible(t *testing.T) {
	// Existing SKILL.md only has name and description, no new fields
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "old-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := `---
name: old-skill
description: An old skill
---
Old instructions.
`
	path := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	md, err := ParseSkillMD(path)
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	// New fields should have correct default values
	if md.DisableModelInvocation {
		t.Error("DisableModelInvocation default should be false")
	}
	if !md.UserInvocable {
		t.Error("UserInvocable default should be true")
	}
	if md.Context != "" {
		t.Errorf("Context default should be empty, got %q", md.Context)
	}
	if md.Agent != "" {
		t.Errorf("Agent default should be empty, got %q", md.Agent)
	}
	if len(md.AllowedTools) != 0 {
		t.Errorf("AllowedTools default should be nil, got %v", md.AllowedTools)
	}
}

func TestParseSkillMD_UserInvocableFalse(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "hidden-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := `---
name: hidden-skill
description: Not in slash menu
user-invocable: false
---
Hidden instructions.
`
	path := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	md, err := ParseSkillMD(path)
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	if md.UserInvocable {
		t.Error("UserInvocable should be false when explicitly set")
	}
}

func TestParseSkillMD_ForkMode(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "explore")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := `---
name: explore
description: Explore codebase
context: fork
agent: Explore
---
Explore the code.
`
	path := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	md, err := ParseSkillMD(path)
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	if md.Context != "fork" {
		t.Errorf("Context = %q, want %q", md.Context, "fork")
	}
	if md.Agent != "Explore" {
		t.Errorf("Agent = %q, want %q", md.Agent, "Explore")
	}
}

func TestParseSkillMD_NoFrontmatter(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "bare-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := "Just plain instructions here.\n"
	path := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	md, err := ParseSkillMD(path)
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	if md.ID != "bare-skill" {
		t.Errorf("ID = %q, want %q", md.ID, "bare-skill")
	}
	if md.Description != "Just plain instructions here." {
		t.Errorf("Description = %q", md.Description)
	}
}

func TestParseSkillMD_NameFallbackToDir(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "deploy")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}

	content := `---
description: Deploy things
---
Deploy now.
`
	path := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	md, err := ParseSkillMD(path)
	if err != nil {
		t.Fatalf("ParseSkillMD: %v", err)
	}
	if md.ID != "deploy" {
		t.Errorf("ID = %q, want %q (from dir name)", md.ID, "deploy")
	}
}

func TestLoadSkillsFromDir(t *testing.T) {
	dir := t.TempDir()

	s1 := filepath.Join(dir, "commit")
	if err := os.MkdirAll(s1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s1, "SKILL.md"), []byte("---\nname: commit\ndescription: Git commit\n---\nCommit stuff."), 0o644); err != nil {
		t.Fatal(err)
	}

	s2 := filepath.Join(dir, "deploy")
	if err := os.MkdirAll(s2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s2, "SKILL.md"), []byte("---\nname: deploy\ndescription: Deploy service\n---\nDeploy it."), 0o644); err != nil {
		t.Fatal(err)
	}

	s3 := filepath.Join(dir, "random")
	if err := os.MkdirAll(s3, 0o755); err != nil {
		t.Fatal(err)
	}

	skills, err := LoadSkillsFromDir(dir)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	if len(skills) != 2 {
		t.Errorf("got %d skills, want 2", len(skills))
	}

	names := map[string]bool{}
	for _, s := range skills {
		names[s.ID] = true
	}
	if !names["commit"] || !names["deploy"] {
		t.Errorf("expected commit and deploy, got %v", names)
	}
}

func TestLoadSkillsFromDir_NestedGroupsAndPrecedence(t *testing.T) {
	root := t.TempDir()
	writeSkillFile(t, filepath.Join(root, "@alice", "research", "SKILL.md"), "research", "nested")
	writeSkillFile(t, filepath.Join(root, "@bob", "same", "SKILL.md"), "same", "bob")
	writeSkillFile(t, filepath.Join(root, "@alice", "same", "SKILL.md"), "same", "alice")
	writeSkillFile(t, filepath.Join(root, "research", "SKILL.md"), "research", "shallow")
	writeSkillFile(t, filepath.Join(root, "team", "backend", "deploy", "SKILL.md"), "deploy", "deep")
	writeSkillFile(t, filepath.Join(root, ".hidden", "secret", "SKILL.md"), "secret", "hidden")
	writeSkillFile(t, filepath.Join(root, "node_modules", "ignored", "SKILL.md"), "ignored", "dependency")

	skills, err := LoadSkillsFromDir(root)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	got := make(map[string]string, len(skills))
	for _, s := range skills {
		got[s.ID] = s.Description
	}
	if got["research"] != "shallow" {
		t.Fatalf("research description = %q, want shallow", got["research"])
	}
	if got["deploy"] != "deep" {
		t.Fatalf("deploy description = %q, want deep", got["deploy"])
	}
	if got["same"] != "alice" {
		t.Fatalf("same-depth collision description = %q, want alice", got["same"])
	}
	if _, ok := got["secret"]; ok {
		t.Fatal("loaded skill from hidden directory")
	}
	if _, ok := got["ignored"]; ok {
		t.Fatal("loaded skill from node_modules")
	}
}

func TestLoadSkillsFromDir_StopsAtEntrypointAndHonorsDepth(t *testing.T) {
	root := t.TempDir()
	writeSkillFile(t, filepath.Join(root, "group", "SKILL.md"), "group", "parent")
	writeSkillFile(t, filepath.Join(root, "group", "child", "SKILL.md"), "child", "must not load")

	deep := root
	for i := 0; i < MaxSkillDiscoveryDepth-1; i++ {
		deep = filepath.Join(deep, "level")
	}
	writeSkillFile(t, filepath.Join(deep, "at-limit", "SKILL.md"), "at-limit", "limit")
	tooDeep := filepath.Join(deep, "at-limit", "next")
	writeSkillFile(t, filepath.Join(tooDeep, "SKILL.md"), "too-deep", "beyond limit")

	skills, err := LoadSkillsFromDir(root)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	got := make(map[string]bool, len(skills))
	for _, s := range skills {
		got[s.ID] = true
	}
	if !got["group"] || got["child"] {
		t.Fatalf("entrypoint traversal result = %v", got)
	}
	if !got["at-limit"] || got["too-deep"] {
		t.Fatalf("depth traversal result = %v", got)
	}
}

func TestLoadSkillsFromDir_NotExist(t *testing.T) {
	skills, err := LoadSkillsFromDir("/nonexistent/path")
	if err != nil {
		t.Errorf("non-existent dir should return nil error, got %v", err)
	}
	if skills != nil {
		t.Errorf("non-existent dir should return nil skills, got %v", skills)
	}
}

func TestParseSkillMD_FollowsSymlinkEntrypoint(t *testing.T) {
	root := t.TempDir()
	external := filepath.Join(t.TempDir(), "outside.md")
	writeSkillFile(t, external, "linked-entry", "linked entrypoint")
	dir := filepath.Join(root, "linked-entry")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, filepath.Join(dir, "SKILL.md")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	skills, err := LoadSkillsFromDir(root)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	if len(skills) != 1 || skills[0].ID != "linked-entry" {
		t.Fatalf("skills = %+v, want linked-entry", skills)
	}
}

func TestLoadSkillsFromDir_FollowsSymlinkDirectory(t *testing.T) {
	root := t.TempDir()
	external := t.TempDir()
	writeSkillFile(t, filepath.Join(external, "SKILL.md"), "outside", "linked skill")
	if err := os.Symlink(external, filepath.Join(root, "outside")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	skills, err := LoadSkillsFromDir(root)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	if len(skills) != 1 || skills[0].ID != "outside" {
		t.Fatalf("skills = %+v, want outside", skills)
	}
}

func TestLoadSkillsFromDir_FollowsSymlinkRoot(t *testing.T) {
	real := t.TempDir()
	writeSkillFile(t, filepath.Join(real, "alpha", "SKILL.md"), "alpha", "alpha skill")
	link := filepath.Join(t.TempDir(), "skills")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	skills, err := LoadSkillsFromDir(link)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	if len(skills) != 1 || skills[0].ID != "alpha" {
		t.Fatalf("skills = %+v, want alpha", skills)
	}
	dirs, err := DiscoverSkillDirectories(link)
	if err != nil {
		t.Fatalf("DiscoverSkillDirectories: %v", err)
	}
	if len(dirs) != 2 {
		t.Fatalf("dirs = %v, want root and alpha", dirs)
	}
}

func TestLoadSkillsFromDir_SkipsSymlinkCycle(t *testing.T) {
	root := t.TempDir()
	group := filepath.Join(root, "group")
	writeSkillFile(t, filepath.Join(group, "inner", "SKILL.md"), "inner", "inner skill")
	if err := os.Symlink(root, filepath.Join(group, "loop")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	skills, err := LoadSkillsFromDir(root)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	if len(skills) != 1 || skills[0].ID != "inner" {
		t.Fatalf("skills = %+v, want only inner", skills)
	}
	dirs, err := DiscoverSkillDirectories(root)
	if err != nil {
		t.Fatalf("DiscoverSkillDirectories: %v", err)
	}
	for _, d := range dirs {
		if filepath.Base(d) == "loop" {
			t.Fatalf("cycle link was traversed: %v", dirs)
		}
	}
}

func TestLoadSkillsFromDirs_ReturnsDirectoryErrors(t *testing.T) {
	root := t.TempDir()
	badPath := filepath.Join(root, "not-a-directory")
	if err := os.WriteFile(badPath, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadSkillsFromDirs(map[string]string{"user": badPath}); err == nil {
		t.Fatal("LoadSkillsFromDirs swallowed a directory read error")
	}
}

func TestSkillRegistry_RebuildKeepsSnapshotOnScanError(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "stable", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSkillFile(t, path, "stable", "still present")

	r := NewSkillRegistry()
	if err := r.Rebuild(map[string]string{"user": root}); err != nil {
		t.Fatalf("initial Rebuild: %v", err)
	}
	badPath := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(badPath, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Rebuild(map[string]string{"user": badPath}); err == nil {
		t.Fatal("Rebuild succeeded for an unreadable skills directory")
	}
	if _, ok := r.GetSkill("stable"); !ok {
		t.Fatal("Rebuild scan error cleared the previous registry snapshot")
	}
}

func writeSkillFile(t *testing.T, path, name, description string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n\nInstructions.\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func newTestSkill(id, description, instructions string) *Skill {
	return &Skill{
		ID:            id,
		Name:          id,
		Description:   description,
		Instructions:  instructions,
		UserInvocable: true,
	}
}

func TestSkillRegistry_RegisterAndGet(t *testing.T) {
	r := NewSkillRegistry()
	s := newTestSkill("test", "desc", "instructions")

	if err := r.Register(s); err != nil {
		t.Fatalf("Register: %v", err)
	}

	got, ok := r.GetSkill("test")
	if !ok {
		t.Fatal("GetSkill not found")
	}
	if got.ID != "test" {
		t.Errorf("got ID = %q", got.ID)
	}
}

func TestSkillRegistry_Duplicate(t *testing.T) {
	r := NewSkillRegistry()
	_ = r.Register(newTestSkill("x", "d", "i"))
	err := r.Register(newTestSkill("x", "d2", "i2"))
	if err == nil {
		t.Error("duplicate register should error")
	}
}

func TestSkillRegistry_Nil(t *testing.T) {
	r := NewSkillRegistry()
	err := r.Register(nil)
	if err != ErrSkillNil {
		t.Errorf("Register(nil) = %v, want ErrSkillNil", err)
	}
}

func TestSkillRegistry_EmptyID(t *testing.T) {
	r := NewSkillRegistry()
	err := r.Register(&Skill{ID: ""})
	if err != ErrSkillIDEmpty {
		t.Errorf("Register(empty ID) = %v, want ErrSkillIDEmpty", err)
	}
}

func TestParseAllowedTools(t *testing.T) {
	tests := []struct {
		input string
		want  []string
	}{
		{"", nil},
		{"Read", []string{"Read"}},
		{"Read,Write,Bash(git:*)", []string{"Read", "Write", "Bash(git:*)"}},
		{" Read , Write ", []string{"Read", "Write"}},
		{",,", nil},
	}
	for _, tt := range tests {
		got := ParseAllowedTools(tt.input)
		if len(got) != len(tt.want) {
			t.Errorf("ParseAllowedTools(%q) = %v, want %v", tt.input, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("ParseAllowedTools(%q)[%d] = %q, want %q", tt.input, i, got[i], tt.want[i])
			}
		}
	}
}
