package claude

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

// message is the subset of the stream-json protocol that is used.
type message struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	// ParentToolUseID is set on everything a subagent produced.
	ParentToolUseID string `json:"parent_tool_use_id"`

	Message struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Model   string          `json:"model"`
		Usage   *usage          `json:"usage"`
	} `json:"message"`
	Event struct {
		Type    string `json:"type"`
		Message struct {
			ID    string `json:"id"`
			Usage *usage `json:"usage"`
		} `json:"message"`
		Delta struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
		Usage *usage `json:"usage"`
	} `json:"event"`

	// system/background_tasks_changed
	Tasks []struct {
		TaskID string `json:"task_id"`
	} `json:"tasks"`

	// control traffic
	RequestID string `json:"request_id"`
	Request   struct {
		Subtype  string          `json:"subtype"`
		ToolName string          `json:"tool_name"`
		Input    json.RawMessage `json:"input"`
	} `json:"request"`
	Response struct {
		RequestID string `json:"request_id"`
		Subtype   string `json:"subtype"`
		Error     string `json:"error"`
	} `json:"response"`

	// result
	IsError              bool     `json:"is_error"`
	Result               string   `json:"result"`
	Errors               []string `json:"errors"`
	StartupFailureReason string   `json:"startup_failure_reason"`
	ModelUsage           map[string]struct {
		ContextWindow int `json:"contextWindow"`
	} `json:"modelUsage"`
}

type usage struct {
	InputTokens   int `json:"input_tokens"`
	CacheRead     int `json:"cache_read_input_tokens"`
	CacheCreation int `json:"cache_creation_input_tokens"`
	OutputTokens  int `json:"output_tokens"`
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// blocks decodes content, which is either a string or a list of blocks.
func blocks(raw json.RawMessage) []contentBlock {
	var list []contentBlock
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		return []contentBlock{{Type: "text", Text: text}}
	}
	return nil
}

func resultText(raw json.RawMessage) string {
	var parts []string
	for _, b := range blocks(raw) {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		} else {
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

// failure turns an error result into an error. is_error decides: an expired
// login still reports subtype "success".
func (m *message) failure() error {
	text := strings.TrimSpace(m.Result)
	if text == "" {
		text = strings.TrimSpace(strings.Join(m.Errors, "; "))
	}
	if text == "" {
		text = m.Subtype
	}
	if m.StartupFailureReason == "resume_target_not_found" || strings.Contains(text, "No conversation found with session ID") {
		return harness.ErrResumeRejected
	}
	for _, hint := range []string{"Not logged in", "Please run /login", "claude auth login", "Failed to authenticate", "Invalid API key"} {
		if strings.Contains(text, hint) {
			return &harness.NotLoggedInError{ID: harness.Claude, Command: loginCommand, Detail: text}
		}
	}
	return errors.New("Claude Code: " + text)
}

// turn translates the messages of one prompt. All of it runs on the reader
// goroutine except the timer, finish and the accessors.
type turn struct {
	conv *conversation

	mu       sync.Mutex
	sink     func(harness.Event) // nil once detached
	finished bool
	failed   error
	res      harness.Result
	done     chan struct{}

	streamed   map[string]bool // messages whose text arrived as deltas
	current    string          // message id of the running step
	promptUsed harness.Usage

	background  int  // tasks still running
	everBackgnd bool // a task ran during this turn
	resultSeen  bool // a result arrived and nothing followed it
	pendingErr  error
	timer       *time.Timer
}

func newTurn(c *conversation, sink func(harness.Event)) *turn {
	return &turn{conv: c, sink: sink, done: make(chan struct{}), streamed: make(map[string]bool)}
}

func (t *turn) emitLocked(ev harness.Event) {
	if t.sink != nil && !t.finished {
		t.sink(ev)
	}
}

func (t *turn) detach() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sink = nil
	if t.timer != nil {
		t.timer.Stop()
	}
}

func (t *turn) finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finishLocked(err)
}

func (t *turn) finishLocked(err error) {
	if t.finished {
		return
	}
	t.finished, t.failed = true, err
	close(t.done)
}

func (t *turn) result() harness.Result {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.res
}

func (t *turn) err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.failed
}

func (t *turn) waitingForBackground() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.resultSeen && !t.finished
}

func (t *turn) hadBackground() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.everBackgnd
}

func (t *turn) handle(msg *message) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	if msg.ParentToolUseID != "" {
		t.emitLocked(harness.Event{Kind: harness.EventActivity})
		return
	}
	switch msg.Type {
	case "system":
		switch msg.Subtype {
		case "init":
			t.resumedLocked()
			t.emitLocked(harness.Event{Kind: harness.EventSession, Text: msg.SessionID})
		case "background_tasks_changed":
			t.background = len(msg.Tasks)
			t.everBackgnd = t.everBackgnd || t.background > 0
			t.settleLocked()
		}
	case "stream_event":
		t.streamLocked(msg)
	case "assistant":
		t.assistantLocked(msg)
	case "user":
		for _, b := range blocks(msg.Message.Content) {
			if b.Type == "tool_result" {
				t.conv.proc.TrackSoon()
				t.emitLocked(harness.Event{Kind: harness.EventToolEnd, CallID: b.ToolUseID, Text: resultText(b.Content), Failed: b.IsError})
			}
		}
	case "result":
		for _, m := range msg.ModelUsage {
			t.res.ContextWindow = max(t.res.ContextWindow, m.ContextWindow)
		}
		t.pendingErr = nil
		if msg.IsError {
			t.pendingErr = msg.failure()
		}
		t.resultSeen = true
		t.settleLocked()
	}
}

// resumedLocked notes that the CLI went on by itself after a result.
func (t *turn) resumedLocked() {
	t.resultSeen = false
	if t.timer != nil {
		t.timer.Stop()
		t.timer = nil
	}
}

// settleLocked ends the turn once nothing can follow the result. A finished
// background task makes the CLI run again and report a later result, which is
// the actual answer.
func (t *turn) settleLocked() {
	if !t.resultSeen {
		return
	}
	if !t.everBackgnd || t.pendingErr != nil {
		t.finishLocked(t.pendingErr)
		return
	}
	if t.background > 0 || t.timer != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(followUpGrace, func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.timer != timer {
			return
		}
		t.timer = nil
		if t.resultSeen && t.background == 0 {
			t.finishLocked(nil)
		}
	})
	t.timer = timer
}

func (t *turn) stepLocked(id string) {
	if id != t.current {
		t.current = id
		t.emitLocked(harness.Event{Kind: harness.EventStep})
	}
}

func (t *turn) streamLocked(msg *message) {
	ev := &msg.Event
	switch ev.Type {
	case "message_start":
		t.resumedLocked()
		t.stepLocked(ev.Message.ID)
		t.promptUsed = harness.Usage{}
		if u := ev.Message.Usage; u != nil {
			t.promptUsed = harness.Usage{InputTokens: u.InputTokens + u.CacheRead + u.CacheCreation, CachedTokens: u.CacheRead}
		}
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			t.streamed[t.current] = true
			t.emitLocked(harness.Event{Kind: harness.EventText, Text: ev.Delta.Text})
		case "thinking_delta":
			t.emitLocked(harness.Event{Kind: harness.EventThinking, Text: ev.Delta.Thinking})
		default:
			t.emitLocked(harness.Event{Kind: harness.EventActivity})
		}
	case "message_delta":
		if ev.Usage != nil {
			used := t.promptUsed
			used.OutputTokens = ev.Usage.OutputTokens
			t.emitLocked(harness.Event{Kind: harness.EventUsage, Usage: used})
		}
	}
}

func (t *turn) assistantLocked(msg *message) {
	// The CLI's own notices ("Not logged in") come from a synthetic model and
	// are repeated in the result.
	if msg.Message.Model == "<synthetic>" {
		return
	}
	t.resumedLocked()
	t.stepLocked(msg.Message.ID)
	for _, b := range blocks(msg.Message.Content) {
		switch b.Type {
		case "text":
			if !t.streamed[msg.Message.ID] {
				t.emitLocked(harness.Event{Kind: harness.EventText, Text: b.Text})
			}
		case "tool_use":
			t.conv.proc.TrackSoon()
			t.emitLocked(harness.Event{Kind: harness.EventToolStart, CallID: b.ID, Name: strings.TrimPrefix(b.Name, toolPrefix), Args: compactJSON(b.Input)})
		}
	}
}

// toolPrefix is what the CLI puts before the names of SoloQueue's own tools.
const toolPrefix = "mcp__" + harness.ToolServerName + "__"

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	if !json.Valid(raw) {
		return fmt.Sprintf("%q", string(raw))
	}
	return string(raw)
}
