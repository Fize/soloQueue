package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/wire"
)

// notification is the union of the notification parameters that are used.
type notification struct {
	ThreadID  string    `json:"threadId"`
	ItemID    string    `json:"itemId"`
	Delta     string    `json:"delta"`
	Item      item      `json:"item"`
	WillRetry bool      `json:"willRetry"`
	Error     turnError `json:"error"`
	Turn      struct {
		ID     string     `json:"id"`
		Status string     `json:"status"`
		Error  *turnError `json:"error"`
	} `json:"turn"`
	TokenUsage struct {
		Last struct {
			Input  int `json:"inputTokens"`
			Cached int `json:"cachedInputTokens"`
			Output int `json:"outputTokens"`
		} `json:"last"`
		Window int `json:"modelContextWindow"`
	} `json:"tokenUsage"`
}

type turnError struct {
	Message string          `json:"message"`
	Info    json.RawMessage `json:"codexErrorInfo"`
}

type item struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Text string `json:"text"` // agentMessage

	Summary []string `json:"summary"` // reasoning

	Command        string `json:"command"` // commandExecution
	CommandActions []struct {
		Command string `json:"command"`
	} `json:"commandActions"`
	Output   string `json:"aggregatedOutput"`
	ExitCode *int   `json:"exitCode"`
	Status   string `json:"status"`

	Changes []struct { // fileChange
		Path string `json:"path"`
		Kind struct {
			Type string `json:"type"`
		} `json:"kind"`
		Diff string `json:"diff"`
	} `json:"changes"`

	Server    string          `json:"server"` // mcpToolCall, dynamicToolCall
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    *struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`

	Query  string `json:"query"`  // webSearch
	Prompt string `json:"prompt"` // collabAgentToolCall
	Path   string `json:"path"`   // imageView
}

// toolCall is an item as shown to the user.
type toolCall struct {
	id, name, args string
}

func arguments(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// calls translates an item into tool calls: none when it is not a tool, and one
// per file for a patch. Names are those of the native tools where one matches.
func (it *item) calls() []toolCall {
	one := func(name string, args any) []toolCall { return []toolCall{{it.ID, name, arguments(args)}} }
	switch it.Type {
	case "commandExecution":
		command := it.Command
		if len(it.CommandActions) == 1 && it.CommandActions[0].Command != "" {
			command = it.CommandActions[0].Command // without the `zsh -lc` around it
		}
		return one("Bash", obj{"command": command})
	case "fileChange":
		var list []toolCall
		for i, change := range it.Changes {
			call := toolCall{id: it.ID, name: "Edit", args: arguments(obj{"file_path": change.Path, "diff": change.Diff})}
			if i > 0 {
				call.id = fmt.Sprintf("%s-%d", it.ID, i+1)
			}
			switch change.Kind.Type {
			case "add":
				call.name, call.args = "Write", arguments(obj{"file_path": change.Path, "content": change.Diff})
			case "delete":
				call.args = arguments(obj{"file_path": change.Path, "delete": true})
			}
			list = append(list, call)
		}
		return list
	case "mcpToolCall":
		return []toolCall{{it.ID, wire.ToolName("mcp__" + it.Server + "__" + it.Tool), wire.JSON(it.Arguments)}}
	case "dynamicToolCall":
		return []toolCall{{it.ID, it.Tool, wire.JSON(it.Arguments)}}
	case "webSearch":
		return one("WebSearch", obj{"query": it.Query})
	case "collabAgentToolCall":
		return one("Task", obj{"action": it.Tool, "prompt": it.Prompt})
	case "imageView":
		return one("Read", obj{"file_path": it.Path})
	}
	return nil
}

func (it *item) result() (text string, failed bool) {
	failed = it.Status == "failed" || it.Status == "declined"
	switch {
	case it.Type == "commandExecution":
		text = it.Output
		if it.ExitCode != nil && *it.ExitCode != 0 {
			text = strings.TrimSuffix(text, "\n") + fmt.Sprintf("\n(exit code %d)", *it.ExitCode)
		}
	case it.Error != nil:
		text = it.Error.Message
	case it.Result != nil:
		var parts []string
		for _, block := range it.Result.Content {
			if block.Type == "text" {
				parts = append(parts, block.Text)
			} else {
				parts = append(parts, "["+block.Type+"]")
			}
		}
		text = strings.Join(parts, "\n")
	}
	if text = strings.TrimPrefix(text, "\n"); text == "" {
		text = it.Status
	}
	return text, failed
}

// turn translates the notifications of one prompt.
type turn struct {
	*wire.Turn
	proc *harness.Process

	mu       sync.Mutex
	id       string
	fresh    bool            // the next item belongs to a new model call
	used     bool            // the current step has text or a tool call
	streamed map[string]bool // items whose text arrived as deltas
	started  map[string]bool // reported tool calls
}

func newTurn(proc *harness.Process, sink func(harness.Event)) *turn {
	return &turn{Turn: wire.NewTurn(sink), proc: proc, fresh: true, streamed: make(map[string]bool), started: make(map[string]bool)}
}

func (t *turn) turnID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.id
}

func (t *turn) handle(method string, p *notification) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch method {
	case "turn/started":
		t.id = p.Turn.ID
	case "item/started":
		t.itemLocked(&p.Item)
	case "item/completed":
		t.itemLocked(&p.Item)
		t.completedLocked(&p.Item)
	case "item/agentMessage/delta":
		t.streamed[p.ItemID] = true
		t.Emit(harness.Event{Kind: harness.EventText, Text: p.Delta})
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		t.streamed[p.ItemID] = true
		t.Emit(harness.Event{Kind: harness.EventThinking, Text: p.Delta})
	case "item/reasoning/summaryPartAdded":
		if t.streamed[p.ItemID] {
			t.Emit(harness.Event{Kind: harness.EventThinking, Text: "\n\n"})
		}
	case "thread/tokenUsage/updated":
		t.SetWindow(p.TokenUsage.Window)
		if t.fresh { // a call that produced nothing to show
			t.Emit(harness.Event{Kind: harness.EventStep})
			t.used = false
		}
		last := p.TokenUsage.Last
		t.Emit(harness.Event{Kind: harness.EventUsage, Usage: harness.Usage{InputTokens: last.Input, CachedTokens: last.Cached, OutputTokens: last.Output}})
		t.fresh = true
	case "turn/completed":
		switch p.Turn.Status {
		case "completed":
			t.Finish(nil)
		case "interrupted":
			t.Finish(errors.New("Codex: the turn was interrupted"))
		default:
			t.Finish(p.Turn.Error.err())
		}
	default: // hooks, command output, retries after a lost connection
		t.Emit(harness.Event{Kind: harness.EventActivity})
	}
}

// itemLocked opens the step an item belongs to and reports a new tool call.
// Items carry no model call id: a call ends with its token usage, and text
// after a tool call or another text is shown as a message of its own.
func (t *turn) itemLocked(it *item) {
	calls := it.calls()
	text := it.Type == "agentMessage" || it.Type == "reasoning"
	if len(calls) == 0 && !text || t.started[it.ID] {
		return
	}
	t.started[it.ID] = true
	if t.fresh || text && t.used {
		t.Emit(harness.Event{Kind: harness.EventStep})
		t.fresh, t.used = false, false
	}
	if it.Type != "reasoning" {
		t.used = true
	}
	if len(calls) > 0 {
		t.proc.TrackSoon()
	}
	for _, call := range calls {
		t.Emit(harness.Event{Kind: harness.EventToolStart, CallID: call.id, Name: call.name, Args: call.args})
	}
}

func (t *turn) completedLocked(it *item) {
	switch it.Type {
	case "agentMessage":
		if !t.streamed[it.ID] {
			t.Emit(harness.Event{Kind: harness.EventText, Text: it.Text})
		}
	case "reasoning":
		if !t.streamed[it.ID] {
			t.Emit(harness.Event{Kind: harness.EventThinking, Text: strings.Join(it.Summary, "\n\n")})
		}
	default:
		calls := it.calls()
		if len(calls) == 0 {
			return
		}
		t.proc.TrackSoon()
		text, failed := it.result()
		for _, call := range calls {
			t.Emit(harness.Event{Kind: harness.EventToolEnd, CallID: call.id, Text: text, Failed: failed})
		}
	}
}

func (e *turnError) err() error {
	if e == nil {
		return errors.New("Codex: the turn failed without a reason")
	}
	if string(e.Info) == `"unauthorized"` {
		return notLoggedIn(e.Message)
	}
	return errors.New("Codex: " + e.Message)
}
