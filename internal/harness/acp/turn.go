package acp

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/wire"
)

// update is the union of the session updates that are used, and the tool call
// of a permission request.
type update struct {
	Kind      string          `json:"sessionUpdate"`
	MessageID string          `json:"messageId"`
	Content   json.RawMessage `json:"content"` // a block, or a list for tools

	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"` // not in the protocol; some CLIs send it
	Title      string          `json:"title"`
	ToolKind   string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`

	Used int `json:"used"`
	Size int `json:"size"`
}

// usage is the consumption of a whole turn, over all its model calls.
type usage struct {
	Input  int `json:"inputTokens"`
	Output int `json:"outputTokens"`
	Cached int `json:"cachedReadTokens"`
}

type block struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Path    string `json:"path"` // diff
	Content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func text(raw json.RawMessage) string {
	var b block
	_ = json.Unmarshal(raw, &b)
	return b.Text
}

// output is what a finished tool call returned.
func (u *update) output() string {
	var blocks []block
	_ = json.Unmarshal(u.Content, &blocks)
	var parts, changed []string
	for _, b := range blocks {
		switch {
		case b.Type == "diff":
			changed = append(changed, "changed "+b.Path)
		case b.Content.Type == "text":
			parts = append(parts, b.Content.Text)
		case b.Content.Type == "image":
			parts = append(parts, "[image]")
		}
	}
	if parts == nil {
		parts = changed
	}
	if parts == nil && len(u.RawOutput) > 0 && string(u.RawOutput) != "null" {
		var plain string
		if json.Unmarshal(u.RawOutput, &plain) == nil {
			return plain
		}
		return string(u.RawOutput)
	}
	return strings.Join(parts, "\n")
}

// Names of tools that SoloQueue has too, by the name a CLI uses and by the
// kind the protocol defines.
var (
	toolNames = map[string]string{
		"shell": "Bash", "bash": "Bash", "read": "Read", "write": "Write", "edit": "Edit", "patch": "Edit", "grep": "Grep", "glob": "Glob",
		"webfetch": "WebFetch", "websearch": "WebSearch", "subagent": "Task", "task": "Task",
	}
	toolKinds = map[string]string{
		"execute": "Bash", "read": "Read", "edit": "Edit", "delete": "Edit", "search": "Grep", "fetch": "WebFetch",
	}
)

// call is a tool call. The CLI reports it piece by piece, and SoloQueue once
// its arguments are complete, which is when it starts to run.
type call struct {
	id, name, title, kind string
	args                  json.RawMessage
	started               bool
}

func (c *call) merge(u *update) {
	for _, f := range []struct {
		to   *string
		from string
	}{{&c.name, u.Name}, {&c.title, u.Title}, {&c.kind, u.ToolKind}} {
		if f.from != "" {
			*f.to = f.from
		}
	}
	if len(u.RawInput) > 0 && string(u.RawInput) != "null" {
		c.args = u.RawInput
	}
}

func (c *call) toolName() string {
	name := c.name
	if name == "" && strings.Contains(c.title, harness.ToolServerName) {
		name = c.title
	}
	if name == "" {
		if known := toolKinds[c.kind]; known != "" {
			return known
		}
		if name = c.title; name == "" {
			return "Tool"
		}
	}
	if known := toolNames[strings.ToLower(name)]; known != "" {
		return known
	}
	return strings.TrimPrefix(wire.ToolName(name), harness.ToolServerName+"_")
}

func (c *call) arguments() string {
	if args := strings.TrimSpace(string(c.args)); args != "" && args != "{}" {
		return wire.JSON(c.args)
	}
	if c.title == "" || c.title == c.name {
		return "{}"
	}
	key := "title"
	if c.kind == "execute" {
		key = "command"
	}
	data, _ := json.Marshal(obj{key: c.title})
	return string(data)
}

// turn translates the updates of one prompt.
//
// The protocol does not say where one model call ends and the next begins. A
// step therefore starts with the first output after all tools of the last one
// ended, and with a new message.
type turn struct {
	*wire.Turn
	proc *harness.Process

	mu      sync.Mutex
	calls   map[string]*call
	open    int    // calls that have not ended
	tools   bool   // the step has tool calls
	written bool   // the step has text
	message string // id of the message written last
	used    int    // tokens in the context
	halted  bool
}

func newTurn(proc *harness.Process, sink func(harness.Event)) *turn {
	return &turn{Turn: wire.NewTurn(sink), proc: proc, calls: make(map[string]*call)}
}

func (t *turn) stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.halted = true
}

func (t *turn) stopping() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.halted
}

func (t *turn) stepLocked(needed bool) {
	if t.open == 0 && (t.tools || needed) {
		t.tools, t.written = false, false
		t.Emit(harness.Event{Kind: harness.EventStep})
	}
}

func (t *turn) handle(u *update) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch u.Kind {
	case "agent_message_chunk":
		s := text(u.Content)
		if s == "" {
			return
		}
		t.stepLocked(t.written && u.MessageID != t.message)
		t.written, t.message = true, u.MessageID
		t.Emit(harness.Event{Kind: harness.EventText, Text: s})
	case "agent_thought_chunk":
		if s := text(u.Content); s != "" {
			t.stepLocked(t.written)
			t.Emit(harness.Event{Kind: harness.EventThinking, Text: s})
		}
	case "tool_call", "tool_call_update":
		t.toolLocked(u)
	case "usage_update":
		t.used = u.Used
		t.SetWindow(u.Size)
	default:
		t.Emit(harness.Event{Kind: harness.EventActivity})
	}
}

func (t *turn) toolLocked(u *update) {
	c := t.calls[u.ToolCallID]
	switch {
	case c == nil:
		t.stepLocked(false)
		c = &call{id: u.ToolCallID}
		t.calls[u.ToolCallID] = c
		t.tools = true
		t.open++
	case c.id == "": // ended
		return
	}
	c.merge(u)
	switch u.Status {
	case "completed", "failed":
		t.startLocked(c)
		t.proc.TrackSoon()
		t.Emit(harness.Event{Kind: harness.EventToolEnd, CallID: c.id, Text: u.output(), Failed: u.Status == "failed"})
		c.id = ""
		t.open--
	case "in_progress":
		if c.started {
			t.Emit(harness.Event{Kind: harness.EventActivity})
		}
		t.startLocked(c)
	default:
		t.Emit(harness.Event{Kind: harness.EventActivity})
	}
}

func (t *turn) startLocked(c *call) {
	if !c.started {
		c.started = true
		t.proc.TrackSoon()
		t.Emit(harness.Event{Kind: harness.EventToolStart, CallID: c.id, Name: c.toolName(), Args: c.arguments()})
	}
}

// asked shows a tool call that waits for permission.
func (t *turn) asked(u *update) {
	t.mu.Lock()
	defer t.mu.Unlock()
	u.Status = ""
	t.toolLocked(u)
	if c := t.calls[u.ToolCallID]; c.id != "" {
		t.startLocked(c)
	}
}

// report tells the usage once, at the end. Only the size of the context is
// known for the last model call; the rest is counted over the whole turn, so
// the cached share of that call is not known.
func (t *turn) report(u usage) {
	t.mu.Lock()
	defer t.mu.Unlock()
	input := t.used - u.Output
	if input <= 0 {
		input = u.Input + u.Cached
	}
	if input > 0 {
		t.Emit(harness.Event{Kind: harness.EventUsage, Usage: harness.Usage{InputTokens: input, OutputTokens: u.Output, CacheUnknown: true}})
	}
}
