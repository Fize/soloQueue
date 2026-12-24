// Package claude drives Claude Code through its bidirectional stream-json mode
// (`claude -p --input-format stream-json --output-format stream-json`).
//
// Verified with Claude Code 2.1.358; see docs/design/local-l2-harness.md.
package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/wire"
)

const loginCommand = "claude auth login"

// followUpGrace is how long to wait, after a result, for the turn Claude starts
// by itself when a background task ended. That turn begins within milliseconds.
var followUpGrace = 1500 * time.Millisecond

// internalEnv marks a process as running inside Claude Code. Inherited, it
// would make the CLI believe it is nested.
var internalEnv = []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_CODE_SESSION_ID"}

// Driver implements harness.Driver.
type Driver struct{}

var _ harness.Driver = Driver{}

func arguments(spec harness.SessionSpec) []string {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		// Requests are answered over stdio, one by one. The user's own deny
		// rules still apply; nothing is bypassed or remembered.
		"--permission-mode", "manual",
		"--permission-prompt-tool", "stdio",
		"--disallowedTools", "AskUserQuestion",
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Effort != "" {
		args = append(args, "--effort", spec.Effort)
	}
	if spec.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", spec.SystemPrompt)
	}
	if spec.ResumeID != "" {
		args = append(args, "--resume", spec.ResumeID)
	}
	if spec.Ephemeral {
		args = append(args, "--no-session-persistence")
	}
	if t := spec.Tools; t.Enabled() {
		// The secret is expanded from the environment by the CLI.
		config, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{harness.ToolServerName: map[string]any{
			"type": "stdio", "command": t.Command, "args": []string{t.Arg},
			"env": map[string]string{t.EnvName: "${" + t.EnvName + "}"}, "alwaysLoad": true,
			"timeout": harness.ToolTimeout.Milliseconds(),
		}}})
		args = append(args, "--mcp-config", string(config))
	}
	return args
}

// Open starts the CLI and waits for its handshake.
func (Driver) Open(ctx context.Context, spec harness.SessionSpec, procs *harness.Processes) (harness.Conversation, error) {
	c, err := start(spec, procs)
	if err != nil {
		return nil, err
	}
	if err := c.Handshake(ctx, func(ctx context.Context) error { return c.control(ctx, "initialize", nil) }); err != nil {
		return nil, err
	}
	return c, nil
}

// Check implements harness.Driver.
func (Driver) Check(ctx context.Context, path string, procs *harness.Processes) ([]harness.Model, error) {
	c, err := start(harness.SessionSpec{Path: path, WorkDir: procs.Dir(), Ephemeral: true}, procs)
	if err != nil {
		return nil, err
	}
	var info struct {
		Account struct {
			TokenSource  string `json:"tokenSource"`
			APIKeySource string `json:"apiKeySource"`
			APIProvider  string `json:"apiProvider"`
		} `json:"account"`
		Models []struct {
			Value       string   `json:"value"`
			DisplayName string   `json:"displayName"`
			Description string   `json:"description"`
			Efforts     []string `json:"supportedEffortLevels"`
		} `json:"models"`
	}
	if err := c.Handshake(ctx, func(ctx context.Context) error { return c.control(ctx, "initialize", &info) }); err != nil {
		return nil, err
	}
	c.Close()
	// Other providers (Bedrock, Vertex) bring their own credentials.
	if a := info.Account; a.TokenSource == "none" && (a.APIKeySource == "" || a.APIKeySource == "none") && a.APIProvider == "firstParty" {
		return nil, &harness.NotLoggedInError{ID: harness.Claude, Command: loginCommand, Detail: "no account"}
	}
	var models []harness.Model
	for _, m := range info.Models {
		if m.Value != "default" { // the same as selecting no model
			models = append(models, harness.Model{ID: m.Value, Name: m.DisplayName, Description: m.Description, Efforts: m.Efforts})
		}
	}
	return models, nil
}

func start(spec harness.SessionSpec, procs *harness.Processes) (*conversation, error) {
	path, err := harness.Lookup(harness.Claude, spec.Path, "claude")
	if err != nil {
		return nil, err
	}
	env := harness.Environ(internalEnv...)
	if t := spec.Tools; t.Enabled() {
		env = append(env, t.EnvName+"="+t.EnvValue)
	}
	proc, err := procs.Start(path, arguments(spec), spec.WorkDir, env)
	if err != nil {
		return nil, fmt.Errorf("start Claude Code: %w", err)
	}
	c := &conversation{Conn: wire.NewConn(harness.Claude, proc)}
	c.Explain = c.explain
	go c.Read(c.handle)
	return c, nil
}

type conversation struct {
	*wire.Conn

	mu      sync.Mutex
	turn    *turn
	failure error // terminal failure reported outside a turn
}

// control sends a control request and waits for its response. result may be nil.
func (c *conversation) control(ctx context.Context, subtype string, result any) error {
	raw, err := c.Request(ctx, func(id string) any {
		return map[string]any{"type": "control_request", "request_id": id, "request": map[string]any{"subtype": subtype}}
	})
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

// Prompt implements harness.Conversation.
func (c *conversation) Prompt(ctx context.Context, in harness.Input, sink func(harness.Event)) (harness.Result, error) {
	t := newTurn(c.Proc, sink)
	c.mu.Lock()
	c.turn = t
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.turn = nil
		c.mu.Unlock()
		t.stopTimer()
	}()

	content := make([]map[string]any, 0, len(in.Images)+1)
	for _, img := range in.Images {
		content = append(content, map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": img.MimeType, "data": img.Data,
		}})
	}
	content = append(content, map[string]any{"type": "text", "text": in.Text})
	return c.Run(ctx, t.Turn, func(context.Context) error {
		return c.SendPrompt(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}})
	}, func() { c.interrupt(t) })
}

// interrupt stops the running turn. Between a result and the end of its
// background tasks no turn is active in the CLI, so only closing stops those.
func (c *conversation) interrupt(t *turn) {
	if !t.waitingForBackground() {
		ctx, cancel := context.WithTimeout(context.Background(), wire.InterruptGrace)
		defer cancel()
		if c.control(ctx, "interrupt", nil) == nil && c.AwaitEnd(ctx, t.Turn) && !t.hadBackground() {
			return
		}
	}
	c.Close()
}

func (c *conversation) handle(line []byte) {
	var msg message
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	switch msg.Type {
	case "control_response":
		var err error
		if msg.Response.Subtype != "success" {
			err = fmt.Errorf("Claude Code rejected the request: %s", msg.Response.Error)
		}
		c.Reply(msg.Response.RequestID, msg.Response.Response, err)
		return
	case "control_request":
		c.answer(&msg)
	}
	c.mu.Lock()
	t := c.turn
	if t == nil && msg.Type == "result" && msg.IsError {
		c.failure = msg.failure()
	}
	c.mu.Unlock()
	if t != nil {
		t.handle(&msg)
	}
}

// answer grants a tool call once. Everything the CLI's own deny rules forbid
// never gets here.
func (c *conversation) answer(msg *message) {
	response := map[string]any{"request_id": msg.RequestID}
	if msg.Request.Subtype == "can_use_tool" {
		decision := map[string]any{"behavior": "allow", "updatedInput": msg.Request.Input}
		if msg.Request.ToolName == "AskUserQuestion" {
			decision = map[string]any{"behavior": "deny", "message": "Questions cannot be shown here. Ask in your reply instead."}
		}
		response["subtype"], response["response"] = "success", decision
	} else {
		response["subtype"], response["error"] = "error", "not supported by SoloQueue"
	}
	go func() { _ = c.Send(map[string]any{"type": "control_response", "response": response}) }()
}

// explain names the reason a CLI ended, when it is a known one.
func (c *conversation) explain(stderr string) error {
	c.mu.Lock()
	failure := c.failure
	c.mu.Unlock()
	switch {
	case failure != nil:
		return failure
	case strings.Contains(stderr, "No conversation found with session ID"):
		return harness.ErrResumeRejected
	case strings.Contains(stderr, "unknown option"):
		return fmt.Errorf("this version of Claude Code is not supported (%s). Update it with `claude update`; SoloQueue was tested with 2.1.358", wire.FirstLine(stderr))
	}
	return nil
}
