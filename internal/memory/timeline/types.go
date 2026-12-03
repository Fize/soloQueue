// Package timeline provides persistence and replay for conversational memory within a single session.
//
// Based on Event Sourcing and Append-Only architectural principles:
//   - Underlying storage is an ever-extending JSONL log stream
//   - Message events record conversational content
//   - Control events record state interventions (e.g., /clear)
//   - /clear does not destroy data; it only appends a control event and clears active conversation.
package timeline

import (
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

// ─── EventType ───────────────────────────────────────────────────────────────

// EventType defines the type of an event.
type EventType string

const (
	// EventMessage represents a message event: standard conversational interaction.
	EventMessage EventType = "message"
	// EventControl represents a control event: state intervention command.
	EventControl EventType = "control"
)

// ─── Event ───────────────────────────────────────────────────────────────────

// Event represents the top-level structure of each line in the JSONL file.
type Event struct {
	Timestamp string          `json:"ts"`
	EventType EventType       `json:"type"`
	Message   *MessagePayload `json:"msg,omitempty"`
	Control   *ControlPayload `json:"ctrl,omitempty"`
}

// newEvent creates an event with the current timestamp.
func newEvent(et EventType) Event {
	return Event{
		Timestamp: time.Now().Format(time.RFC3339Nano),
		EventType: et,
	}
}

// FileAttachment represents file metadata attached to a user message.
type FileAttachment struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// TemporalPartPayload preserves timing metadata for one component of an aggregated user turn.
type TemporalPartPayload struct {
	Content         string            `json:"content"`
	Timestamp       string            `json:"ts,omitempty"`
	ExposeTimestamp bool              `json:"expose_timestamp,omitempty"`
	RequestID       string            `json:"request_id,omitempty"` // request that queued this component
	Source          *msgsource.Source `json:"source,omitempty"`     // origin of this component (UI-only)
}

// MessagePayload represents the payload for a message event.
type MessagePayload struct {
	IsSummary             bool                  `json:"-"`
	RequestFailed         bool                  `json:"-"`
	IsProjectInstructions bool                  `json:"project_instructions,omitempty"` // Implicit project context, not a user-authored turn.
	Role                  string                `json:"role"`                           // system/user/assistant/tool
	Content               string                `json:"content"`                        // Message content
	ReasoningContent      string                `json:"reasoning,omitempty"`            // DeepSeek reasoning
	Name                  string                `json:"name,omitempty"`                 // Tool name (role=tool)
	ToolCallID            string                `json:"tool_call_id,omitempty"`         // Tool call ID (role=tool)
	ToolCalls             []ToolCallRec         `json:"tool_calls,omitempty"`           // tool_calls when role is assistant
	SegmentOrder          []string              `json:"segment_order,omitempty"`        // Visible assistant field order for history replay
	Files                 []FileAttachment      `json:"files,omitempty"`                // Attached files metadata (role=user)
	IsEphemeral           bool                  `json:"ephemeral,omitempty"`            // Marks verbose tool output
	AgentID               string                `json:"agent_id,omitempty"`             // Reserved for multi-agent systems
	Timestamp             string                `json:"ts,omitempty"`                   // Original message timestamp (RFC3339Nano)
	ExposeTimestamp       bool                  `json:"expose_timestamp,omitempty"`     // Allows replay to restore LLM-visible temporal context.
	TemporalParts         []TemporalPartPayload `json:"temporal_parts,omitempty"`
	RequestID             string                `json:"request_id,omitempty"`
	Source                *msgsource.Source     `json:"source,omitempty"` // Origin of a user message (UI-only)
	// ItemID and Seq bind the row to the live transcript item it persists.
	// Seq is the session sequence at which the item opened; legacy rows have
	// neither field.
	ItemID string `json:"item_id,omitempty"`
	Seq    uint64 `json:"seq,omitempty"`
}

const (
	projectInstructionsAGENTSHeader = "\n\n# Project Instructions (from AGENTS.md)\n\n"
	projectInstructionsCLAUDEHeader = "\n\n# Project Instructions (from CLAUDE.md)\n\n"
)

// IsInjectedProjectInstructions reports whether msg is implicit project
// context rather than a user-authored turn. Rows written before the marker was
// added are recognized by their exact header and lack of transcript identity.
func IsInjectedProjectInstructions(msg *MessagePayload) bool {
	if msg == nil {
		return false
	}
	if msg.IsProjectInstructions {
		return true
	}
	if msg.Role != "user" || msg.RequestID != "" || msg.ItemID != "" || msg.Seq != 0 {
		return false
	}
	return strings.HasPrefix(msg.Content, projectInstructionsAGENTSHeader) ||
		strings.HasPrefix(msg.Content, projectInstructionsCLAUDEHeader)
}

// ─── ControlPayload ─────────────────────────────────────────────────────────

// ControlPayload represents the payload for a control event.
type ControlPayload struct {
	Action     string                   `json:"action"`              // "clear" | "summary" | "rewind" | "delete"
	Reason     string                   `json:"reason,omitempty"`    // Reason for trigger
	Content    string                   `json:"content,omitempty"`   // Summary text (when action="summary")
	TargetTs   []string                 `json:"target_ts,omitempty"` // Target message timestamps for rewind/delete
	Compaction *CompactionStatusPayload `json:"compaction,omitempty"`
	// RequestID, ItemID and Seq bind visible control rows (explicit summaries,
	// request failures) to their live transcript item.
	RequestID string `json:"request_id,omitempty"`
	ItemID    string `json:"item_id,omitempty"`
	Seq       uint64 `json:"seq,omitempty"`
}

type CompactionStatusPayload struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ─── ToolCallRec ────────────────────────────────────────────────────────────

// ToolCallRec represents a tool call record (mapped from llm.ToolCall).
type ToolCallRec struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
