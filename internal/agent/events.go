package agent

import (
	"time"

	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/llm"
)

// AgentEvent is a sealed interface for streaming agent events.
// Exhaustive switch: the unexported agentEvent() method prevents external implementations.
type AgentEvent interface {
	iface.AgentEvent
	agentEvent() // seal
}

// ContentDeltaEvent carries an incremental LLM response fragment intended for
// the assistant's user-facing content stream. Control-plane status belongs in
// a dedicated structural event instead of this event.
type ContentDeltaEvent struct {
	RequestID  string
	DispatchID string // dispatch whose turn produced this fragment
	Iter       int
	Delta      string
}

// ReasoningDeltaEvent carries an incremental reasoning_content fragment.
type ReasoningDeltaEvent struct {
	RequestID  string
	DispatchID string // dispatch whose turn produced this fragment
	Iter       int
	Delta      string
}

// ToolCallDeltaEvent carries an incremental tool_call arguments fragment.
type ToolCallDeltaEvent struct {
	RequestID  string
	DispatchID string // dispatch whose turn produced this fragment
	Iter       int
	CallID     string
	Name       string
	ArgsDelta  string
}

// ToolExecStartEvent signals a tool execution start.
type ToolExecStartEvent struct {
	DispatchID     string
	TurnDispatchID string // dispatch whose turn issued this call
	RequestID      string
	Iter           int
	CallID         string
	Name           string
	Args           string // complete JSON arguments
	TargetAgentID  string // unique instance ID of target agent (UUID) for delegation tools
}

// ToolExecDoneEvent signals a tool execution completion.
type ToolExecDoneEvent struct {
	RequestID  string
	DispatchID string // dispatch whose turn issued this call
	Iter       int
	CallID     string
	Name       string
	Result     string
	Err        error
	Duration   time.Duration
}

// IterationDoneEvent signals the end of an LLM iteration.
type IterationDoneEvent struct {
	RequestID    string
	DispatchID   string // dispatch whose turn produced this iteration
	Iter         int
	FinishReason llm.FinishReason
	Usage        llm.Usage
	// TTFTMs is the delay from request to the first streamed token; GenMs is
	// the time from the first token to the end of the stream. Both are zero
	// when the model produced no token.
	TTFTMs int64
	GenMs  int64
}

// DoneEvent signals successful completion of the entire AskStream.
// Content is the final assistant response.
type DoneEvent struct {
	RequestID        string
	DispatchID       string // dispatch whose turn produced this response
	Content          string
	ReasoningContent string
}

// ErrorEvent signals that AskStream has terminated due to an error.
type ErrorEvent struct {
	RequestID  string
	DispatchID string // dispatch whose turn failed
	Err        error
}

// DelegationStartedEvent signals that async delegation has begun.
type DelegationStartedEvent struct {
	RequestID string
	Iter      int
	NumTasks  int
}

// DelegationCompletedEvent signals that all async delegations have completed.
type DelegationCompletedEvent struct {
	RequestID       string
	Iter            int
	TargetAgentID   string
	TargetAgentName string
	ResultContent   string // L3's full output, for frontend modal display
}

// PendingInputStartedEvent marks the iteration boundary where one aggregate
// of queued user inputs has been injected into the next LLM request.
type PendingInputStartedEvent struct {
	RequestID         string
	DispatchID        string // dispatch whose turn received the queued input
	PreviousRequestID string
	RequestIDs        []string
	Prompt            string
	ReceivedAt        time.Time
}

// RequestIDOfEvent returns the request identity attached to an AgentEvent.
// Events emitted by older/direct callers may have no request ID; callers must
// treat the empty value as an unscoped stream rather than inventing ownership.
func RequestIDOfEvent(ev AgentEvent) string {
	switch e := ev.(type) {
	case ContentDeltaEvent:
		return e.RequestID
	case ReasoningDeltaEvent:
		return e.RequestID
	case ToolCallDeltaEvent:
		return e.RequestID
	case ToolExecStartEvent:
		return e.RequestID
	case ToolExecDoneEvent:
		return e.RequestID
	case IterationDoneEvent:
		return e.RequestID
	case DoneEvent:
		return e.RequestID
	case ErrorEvent:
		return e.RequestID
	case DelegationStartedEvent:
		return e.RequestID
	case DelegationCompletedEvent:
		return e.RequestID
	case PendingInputStartedEvent:
		return e.RequestID
	default:
		return ""
	}
}

// DispatchIDOfEvent returns the dispatch whose turn produced the event.
//
// ToolExecStartEvent carries two identities: DispatchID is the dispatch the call
// created (delegation tools only), TurnDispatchID is the dispatch the emitting
// turn belongs to. Live stream keying needs the turn owner, so it is returned.
func DispatchIDOfEvent(ev AgentEvent) string {
	switch e := ev.(type) {
	case ContentDeltaEvent:
		return e.DispatchID
	case ReasoningDeltaEvent:
		return e.DispatchID
	case ToolCallDeltaEvent:
		return e.DispatchID
	case ToolExecStartEvent:
		return e.TurnDispatchID
	case ToolExecDoneEvent:
		return e.DispatchID
	case IterationDoneEvent:
		return e.DispatchID
	case DoneEvent:
		return e.DispatchID
	case ErrorEvent:
		return e.DispatchID
	case PendingInputStartedEvent:
		return e.DispatchID
	default:
		return ""
	}
}

// --- iface.AgentEvent marker (all types satisfy iface.AgentEvent) ---

func (ContentDeltaEvent) IsAgentEvent()        {}
func (ReasoningDeltaEvent) IsAgentEvent()      {}
func (ToolCallDeltaEvent) IsAgentEvent()       {}
func (ToolExecStartEvent) IsAgentEvent()       {}
func (ToolExecDoneEvent) IsAgentEvent()        {}
func (IterationDoneEvent) IsAgentEvent()       {}
func (DoneEvent) IsAgentEvent()                {}
func (ErrorEvent) IsAgentEvent()               {}
func (DelegationStartedEvent) IsAgentEvent()   {}
func (DelegationCompletedEvent) IsAgentEvent() {}
func (PendingInputStartedEvent) IsAgentEvent() {}

// --- agent-internal sealed marker ---

func (ContentDeltaEvent) agentEvent()        {}
func (ReasoningDeltaEvent) agentEvent()      {}
func (ToolCallDeltaEvent) agentEvent()       {}
func (ToolExecStartEvent) agentEvent()       {}
func (ToolExecDoneEvent) agentEvent()        {}
func (IterationDoneEvent) agentEvent()       {}
func (DoneEvent) agentEvent()                {}
func (ErrorEvent) agentEvent()               {}
func (DelegationStartedEvent) agentEvent()   {}
func (DelegationCompletedEvent) agentEvent() {}
func (PendingInputStartedEvent) agentEvent() {}

// --- iface.EventConsumer implementation ---
//
// Each event type implements the relevant consumer methods.
// returns (value, true); all others return (zero, false).

// ContentDeltaEvent → ContentDelta
func (e ContentDeltaEvent) ContentDelta() (string, bool) { return e.Delta, true }
func (e ContentDeltaEvent) DoneContent() (string, bool)  { return "", false }
func (e ContentDeltaEvent) Error() (error, bool)         { return nil, false }

// ReasoningDeltaEvent → none (not consumed by DelegateTool)
func (e ReasoningDeltaEvent) ContentDelta() (string, bool) { return "", false }
func (e ReasoningDeltaEvent) DoneContent() (string, bool)  { return "", false }
func (e ReasoningDeltaEvent) Error() (error, bool)         { return nil, false }

// ToolCallDeltaEvent → none
func (e ToolCallDeltaEvent) ContentDelta() (string, bool) { return "", false }
func (e ToolCallDeltaEvent) DoneContent() (string, bool)  { return "", false }
func (e ToolCallDeltaEvent) Error() (error, bool)         { return nil, false }

// ToolExecStartEvent → none
func (e ToolExecStartEvent) ContentDelta() (string, bool) { return "", false }
func (e ToolExecStartEvent) DoneContent() (string, bool)  { return "", false }
func (e ToolExecStartEvent) Error() (error, bool)         { return nil, false }

// ToolExecDoneEvent → none
func (e ToolExecDoneEvent) ContentDelta() (string, bool) { return "", false }
func (e ToolExecDoneEvent) DoneContent() (string, bool)  { return "", false }
func (e ToolExecDoneEvent) Error() (error, bool)         { return nil, false }

// IterationDoneEvent → none
func (e IterationDoneEvent) ContentDelta() (string, bool) { return "", false }
func (e IterationDoneEvent) DoneContent() (string, bool)  { return "", false }
func (e IterationDoneEvent) Error() (error, bool)         { return nil, false }

// DoneEvent → DoneContent
func (e DoneEvent) ContentDelta() (string, bool) { return "", false }
func (e DoneEvent) DoneContent() (string, bool)  { return e.Content, true }
func (e DoneEvent) Error() (error, bool)         { return nil, false }

// ErrorEvent → Error
func (e ErrorEvent) ContentDelta() (string, bool) { return "", false }
func (e ErrorEvent) DoneContent() (string, bool)  { return "", false }
func (e ErrorEvent) Error() (error, bool)         { return e.Err, true }

// DelegationStartedEvent → none
func (e DelegationStartedEvent) ContentDelta() (string, bool) { return "", false }
func (e DelegationStartedEvent) DoneContent() (string, bool)  { return "", false }
func (e DelegationStartedEvent) Error() (error, bool)         { return nil, false }

// DelegationCompletedEvent → none
func (e DelegationCompletedEvent) ContentDelta() (string, bool) { return "", false }
func (e DelegationCompletedEvent) DoneContent() (string, bool)  { return "", false }
func (e DelegationCompletedEvent) Error() (error, bool)         { return nil, false }

// PendingInputStartedEvent → none
func (e PendingInputStartedEvent) ContentDelta() (string, bool) { return "", false }
func (e PendingInputStartedEvent) DoneContent() (string, bool)  { return "", false }
func (e PendingInputStartedEvent) Error() (error, bool)         { return nil, false }
