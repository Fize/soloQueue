// Package llmtypes defines the minimal LLM client contract (LLMMessage, LLMRequest, LLMResponse, LLMClient).
// In a subpackage to prevent import cycles with test packages.
package llmtypes

import (
	"context"

	"github.com/xiaobaitu/soloqueue/internal/llm"
)

// LLMMessage is a single message in the LLM conversation history.
type LLMMessage struct {
	Category         string `json:"category,omitempty"`
	Role             string
	Content          string
	Images           []llm.ImageContent // Multimodal images (used only in user messages)
	ReasoningContent string             // DeepSeek thinking mode; must be returned when tool_calls are present
	Name             string
	ToolCallID       string         // required when role="tool"
	ToolCalls        []llm.ToolCall // optional for role="assistant"
}

// LLMRequest is the input for LLMClient.Chat / ChatStream.
type LLMRequest struct {
	ProviderID  string
	Model       string
	Messages    []LLMMessage
	Temperature float64
	MaxTokens   int

	// Extended sampling parameters
	TopP             float64
	FrequencyPenalty float64
	PresencePenalty  float64
	StopSequences    []string

	ReasoningEffort string // "high" | "max" | ""
	ThinkingEnabled bool
	ThinkingType    string // "enabled" (DeepSeek) | "adaptive" (MiniMax M3)

	Tools      []llm.ToolDef // empty = no tools
	ToolChoice string        // "" | "none" | "auto" | "required"

	ResponseJSON bool // response_format: json_object
	IncludeUsage bool // stream_options.include_usage

	Vision bool // false = discard image data, fall back to text
}

// thinkingHeadroomTokens is added to MaxTokens when thinking is on: providers
// count reasoning tokens against max_tokens, so a short answer budget would be
// spent on thinking and the answer cut off.
const thinkingHeadroomTokens = 8192

// ModelRef names the model for one kind of call and how it should think. It is
// resolved from configuration for each call, so a hot-reloaded setting reaches
// work that was started before the change.
type ModelRef struct {
	ProviderID string
	// Model is the name the provider knows (the API model), not the config ID.
	Model           string
	ThinkingEnabled bool
	ThinkingType    string
	ReasoningEffort string
}

// IsZero reports that no model is configured.
func (m ModelRef) IsZero() bool { return m.ProviderID == "" || m.Model == "" }

// Apply sets the model and its thinking parameters on req. Thinking disabled is
// sent explicitly (ThinkingEnabled false), which providers that default to
// thinking require.
func (m ModelRef) Apply(req *LLMRequest) {
	req.ProviderID = m.ProviderID
	req.Model = m.Model
	req.ThinkingEnabled = m.ThinkingEnabled
	req.ThinkingType = m.ThinkingType
	req.ReasoningEffort = m.ReasoningEffort
	if m.ThinkingEnabled && req.MaxTokens > 0 {
		req.MaxTokens += thinkingHeadroomTokens
	}
}

// LLMResponse is the return value of LLMClient.Chat.
type LLMResponse struct {
	Content          string
	ReasoningContent string // For deepseek-reasoner only
	ToolCalls        []llm.ToolCall
	FinishReason     llm.FinishReason
	Usage            llm.Usage
}

// LLMClient is the minimal concurrent-safe interface for LLM calls.
type LLMClient interface {
	Chat(ctx context.Context, req LLMRequest) (*LLMResponse, error)
	ChatStream(ctx context.Context, req LLMRequest) (<-chan llm.Event, error)
}
