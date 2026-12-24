package pi

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/wire"
)

// event is the union of the records Pi writes, as far as they are used.
type event struct {
	Type string `json:"type"`
	ID   string `json:"id"`

	Command string          `json:"command"` // response
	Success bool            `json:"success"`
	Error   string          `json:"error"`
	Data    json.RawMessage `json:"data"`

	Method string `json:"method"` // extension_ui_request

	Message assistant `json:"message"` // message_start, message_end, turn_end

	Update struct { // message_update
		Type  string `json:"type"`
		Delta string `json:"delta"`
	} `json:"assistantMessageEvent"`

	ToolCallID string          `json:"toolCallId"` // tool_execution_*
	ToolName   string          `json:"toolName"`
	Args       json.RawMessage `json:"args"`
	Result     struct {
		Content json.RawMessage `json:"content"`
	} `json:"result"`
	IsError bool `json:"isError"`

	Aborted bool `json:"aborted"` // agent_settled
}

type assistant struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	Usage        struct {
		Input      int `json:"input"`
		Output     int `json:"output"`
		CacheRead  int `json:"cacheRead"`
		CacheWrite int `json:"cacheWrite"`
	} `json:"usage"`
}

// text joins the text blocks of content, which may also be a plain string.
func text(raw json.RawMessage) string {
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		var plain string
		_ = json.Unmarshal(raw, &plain)
		return plain
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

// toolNames are Pi's names of tools that SoloQueue has too.
var toolNames = map[string]string{
	"bash": "Bash", "read": "Read", "edit": "Edit", "write": "Write", "grep": "Grep", "find": "Glob", "web_search": "WebSearch",
}

func toolName(name string) string {
	if known := toolNames[name]; known != "" {
		return known
	}
	return wire.ToolName(name)
}

// turn translates the events of one prompt.
type turn struct {
	*wire.Turn
	proc *harness.Process

	mu       sync.Mutex
	accepted bool  // Pi took the prompt; what settles before belongs to another run
	streamed bool  // text of the current message arrived as deltas
	failed   error // the last model message was an error
}

func newTurn(proc *harness.Process, sink func(harness.Event)) *turn {
	return &turn{Turn: wire.NewTurn(sink), proc: proc}
}

func (t *turn) accept() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.accepted = true
}

func (t *turn) handle(ev *event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch ev.Type {
	case "message_start":
		if ev.Message.Role == "assistant" {
			t.streamed, t.failed = false, nil
			t.Emit(harness.Event{Kind: harness.EventStep})
		}
	case "message_update":
		switch ev.Update.Type {
		case "text_delta":
			t.streamed = true
			t.Emit(harness.Event{Kind: harness.EventText, Text: ev.Update.Delta})
		case "thinking_delta":
			t.Emit(harness.Event{Kind: harness.EventThinking, Text: ev.Update.Delta})
		default:
			t.Emit(harness.Event{Kind: harness.EventActivity})
		}
	case "message_end":
		if ev.Message.Role == "assistant" {
			t.messageLocked(&ev.Message)
		}
	case "tool_execution_start":
		t.proc.TrackSoon()
		t.Emit(harness.Event{Kind: harness.EventToolStart, CallID: ev.ToolCallID, Name: toolName(ev.ToolName), Args: wire.JSON(ev.Args)})
	case "tool_execution_end":
		t.proc.TrackSoon()
		t.Emit(harness.Event{Kind: harness.EventToolEnd, CallID: ev.ToolCallID, Text: text(ev.Result.Content), Failed: ev.IsError})
	case "turn_end": // after the tools of the message
		u := ev.Message.Usage
		if input := u.Input + u.CacheRead + u.CacheWrite; input > 0 {
			t.Emit(harness.Event{Kind: harness.EventUsage, Usage: harness.Usage{InputTokens: input, CachedTokens: u.CacheRead, OutputTokens: u.Output}})
		}
	case "agent_settled":
		// agent_end may still be followed by a retry or a compaction.
		switch {
		case !t.accepted:
		case t.failed != nil:
			t.Finish(t.failed)
		case ev.Aborted:
			t.Finish(errors.New("Pi: the turn was aborted"))
		default:
			t.Finish(nil)
		}
	default:
		t.Emit(harness.Event{Kind: harness.EventActivity})
	}
}

func (t *turn) messageLocked(m *assistant) {
	if m.StopReason == "error" {
		reason := m.ErrorMessage
		if reason == "" {
			reason = "the model call failed without a reason"
		}
		t.failed = failure(reason)
		return
	}
	if full := text(m.Content); !t.streamed && full != "" {
		t.Emit(harness.Event{Kind: harness.EventText, Text: full})
	}
}
