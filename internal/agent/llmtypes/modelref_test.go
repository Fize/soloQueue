package llmtypes

import "testing"

func TestModelRefApply(t *testing.T) {
	var req LLMRequest
	req.MaxTokens = 1024
	ModelRef{ProviderID: "p", Model: "api-name"}.Apply(&req)
	if req.ProviderID != "p" || req.Model != "api-name" || req.ThinkingEnabled || req.ReasoningEffort != "" {
		t.Fatalf("a non-thinking ref must send thinking disabled: %+v", req)
	}
	if req.MaxTokens != 1024 {
		t.Errorf("MaxTokens must be untouched without thinking, got %d", req.MaxTokens)
	}

	req = LLMRequest{MaxTokens: 1024}
	ModelRef{ProviderID: "p", Model: "m", ThinkingEnabled: true, ThinkingType: "adaptive", ReasoningEffort: "high"}.Apply(&req)
	if !req.ThinkingEnabled || req.ThinkingType != "adaptive" || req.ReasoningEffort != "high" {
		t.Fatalf("thinking parameters must be copied: %+v", req)
	}
	if req.MaxTokens != 1024+thinkingHeadroomTokens {
		t.Errorf("reasoning tokens count against max_tokens, so thinking needs headroom, got %d", req.MaxTokens)
	}

	req = LLMRequest{}
	ModelRef{ProviderID: "p", Model: "m", ThinkingEnabled: true}.Apply(&req)
	if req.MaxTokens != 0 {
		t.Errorf("an unset MaxTokens means the provider default and must stay unset, got %d", req.MaxTokens)
	}
}

func TestModelRefIsZero(t *testing.T) {
	for ref, want := range map[ModelRef]bool{
		{}:                            true,
		{ProviderID: "p"}:             true,
		{Model: "m"}:                  true,
		{ProviderID: "p", Model: "m"}: false,
	} {
		if got := ref.IsZero(); got != want {
			t.Errorf("%+v.IsZero() = %v, want %v", ref, got, want)
		}
	}
}
