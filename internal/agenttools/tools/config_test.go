package tools

import (
	"testing"
)

// ─── Build ─────────────────────────────────────────────────────────────

func TestBuild_AlwaysIncludesWebSearch(t *testing.T) {
	cfg := DefaultConfig()
	list := Build(cfg)
	if len(list) != 9 {
		t.Errorf("Build returned %d tools, want 9", len(list))
	}
	hasWebSearch := false
	hasSubmitCronResult := false
	for _, tool := range list {
		if tool.Name() == "WebSearch" {
			hasWebSearch = true
		}
		if tool.Name() == "SubmitCronResult" {
			hasSubmitCronResult = true
		}
	}
	if !hasWebSearch {
		t.Errorf("WebSearch should always be included")
	}
	if hasSubmitCronResult {
		t.Errorf("SubmitCronResult belongs only to Cron root agents, not Build")
	}
	for _, tool := range list {
		if tool.Name() == "Remember" || tool.Name() == "RecallMemory" {
			t.Fatalf("unbound Build must not include memory tool %q", tool.Name())
		}
	}
}

func TestBuild_ReturnsUniqueToolNames(t *testing.T) {
	cfg := DefaultConfig()
	seen := map[string]bool{}
	for _, tool := range Build(cfg) {
		if seen[tool.Name()] {
			t.Errorf("duplicate tool name %q", tool.Name())
		}
		seen[tool.Name()] = true
	}
}

// TestBuild_AllToolsHaveNonEmptyDescription sanity-checks that every built tool
// carries a description string (LLM reads this to pick the right tool).
func TestBuild_AllToolsHaveNonEmptyDescription(t *testing.T) {
	cfg := DefaultConfig()
	for _, tool := range Build(cfg) {
		if tool.Description() == "" {
			t.Errorf("tool %q has empty Description", tool.Name())
		}
	}
}

// ─── DefaultConfig ─────────────────────────────────────────────────────

func TestDefaultConfig_SaneValues(t *testing.T) {
	c := DefaultConfig()
	if c.MaxFileSize <= 0 || c.MaxWriteSize <= 0 {
		t.Errorf("MaxFileSize=%d MaxWriteSize=%d should be positive", c.MaxFileSize, c.MaxWriteSize)
	}
	if !c.HTTPBlockPrivate {
		t.Error("HTTPBlockPrivate default should be true")
	}
	if c.WebSearchTimeout <= 0 {
		t.Error("WebSearchTimeout should be positive")
	}
}
