// Package claude drives Claude Code through its bidirectional stream-json mode
// (`claude -p --input-format stream-json --output-format stream-json`).
//
// Verified with Claude Code 2.1.358; see docs/design/local-l2-harness.md.
package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

const (
	openTimeout = 60 * time.Second
	// interruptGrace is how long an interrupted turn may take to report its
	// end before the program is closed instead.
	interruptGrace = 5 * time.Second
	loginCommand   = "claude auth login"
)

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
		}}})
		args = append(args, "--mcp-config", string(config))
	}
	return args
}

// Open starts the CLI and waits for its handshake.
func (Driver) Open(ctx context.Context, spec harness.SessionSpec, procs *harness.Processes) (harness.Conversation, error) {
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
	c := &conversation{proc: proc, replies: make(map[string]chan error), readerDone: make(chan struct{})}
	go c.read()

	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	if err := c.request(ctx, map[string]any{"subtype": "initialize"}); err != nil {
		cause := context.Cause(ctx)
		c.Close()
		if startup := c.startupError(); startup != nil {
			return nil, startup
		}
		if errors.Is(cause, context.DeadlineExceeded) {
			return nil, fmt.Errorf("Claude Code did not start within %s", openTimeout)
		}
		if cause != nil {
			return nil, cause
		}
		return nil, fmt.Errorf("Claude Code handshake failed: %w", err)
	}
	return c, nil
}

type conversation struct {
	proc *harness.Process

	writeMu sync.Mutex

	mu         sync.Mutex
	turn       *turn
	replies    map[string]chan error
	seq        int
	dead       bool
	failure    error // terminal failure reported outside a turn
	readerDone chan struct{}
}

func (c *conversation) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.dead
}

func (c *conversation) Close() {
	c.mu.Lock()
	c.dead = true
	c.mu.Unlock()
	c.proc.Stop()
	<-c.readerDone
}

func (c *conversation) send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.proc.Stdin.Write(append(data, '\n'))
	return err
}

// request sends a control request and waits for its response.
func (c *conversation) request(ctx context.Context, body map[string]any) error {
	reply := make(chan error, 1)
	c.mu.Lock()
	c.seq++
	id := "soloqueue-" + strconv.Itoa(c.seq)
	c.replies[id] = reply
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.replies, id)
		c.mu.Unlock()
	}()
	sent := make(chan error, 1)
	go func() {
		sent <- c.send(map[string]any{"type": "control_request", "request_id": id, "request": body})
	}()
	for {
		select {
		case err := <-sent:
			if err != nil {
				return err
			}
			sent = nil
		case err := <-reply:
			return err
		case <-c.readerDone:
			return c.exitError()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Prompt implements harness.Conversation.
func (c *conversation) Prompt(ctx context.Context, in harness.Input, sink func(harness.Event)) (harness.Result, error) {
	t := newTurn(c, sink)
	c.mu.Lock()
	if c.dead {
		c.mu.Unlock()
		return harness.Result{}, c.exitError()
	}
	c.turn = t
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.turn = nil
		c.mu.Unlock()
		t.detach()
	}()

	content := make([]map[string]any, 0, len(in.Images)+1)
	for _, img := range in.Images {
		content = append(content, map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": img.MimeType, "data": img.Data,
		}})
	}
	content = append(content, map[string]any{"type": "text", "text": in.Text})
	// Written beside the reader: a long prompt and pending output could fill
	// both pipes otherwise.
	go func() {
		if err := c.send(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}}); err != nil {
			select {
			case <-c.readerDone: // the exit explains more than a broken pipe
			case <-time.After(2 * time.Second):
				t.finish(fmt.Errorf("send the message to Claude Code: %w", err))
			}
		}
	}()

	select {
	case <-t.done:
	case <-c.readerDone:
		t.finish(c.exitError())
	case <-ctx.Done():
		c.interrupt(t)
		return t.result(), context.Cause(ctx)
	}
	return t.result(), t.err()
}

// interrupt stops the running turn. Between a result and the end of its
// background tasks no turn is active in the CLI, so only closing stops those.
func (c *conversation) interrupt(t *turn) {
	if !t.waitingForBackground() {
		ctx, cancel := context.WithTimeout(context.Background(), interruptGrace)
		defer cancel()
		if c.request(ctx, map[string]any{"subtype": "interrupt"}) == nil {
			select {
			case <-t.done:
				if !t.hadBackground() {
					return
				}
			case <-c.readerDone:
			case <-ctx.Done():
			}
		}
	}
	c.Close()
}

func (c *conversation) read() {
	defer close(c.readerDone)
	reader := bufio.NewReaderSize(c.proc.Stdout, 64<<10)
	for {
		line, err := reader.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] == '{' {
			var msg message
			if json.Unmarshal(line, &msg) == nil {
				c.handle(&msg)
			}
		}
		if err != nil {
			break
		}
	}
	c.mu.Lock()
	c.dead = true
	c.mu.Unlock()
	// Commands of a crashed CLI would stay behind.
	go c.proc.Stop()
	select {
	case <-c.proc.Done():
	case <-time.After(2 * time.Second):
	}
}

func (c *conversation) handle(msg *message) {
	switch msg.Type {
	case "control_response":
		c.mu.Lock()
		reply := c.replies[msg.Response.RequestID]
		c.mu.Unlock()
		if reply != nil {
			var err error
			if msg.Response.Subtype != "success" {
				err = fmt.Errorf("Claude Code rejected the request: %s", msg.Response.Error)
			}
			select {
			case reply <- err:
			default:
			}
		}
		return
	case "control_request":
		c.answer(msg)
	}
	c.mu.Lock()
	t := c.turn
	if t == nil && msg.Type == "result" && msg.IsError {
		c.failure = msg.failure()
	}
	c.mu.Unlock()
	if t != nil {
		t.handle(msg)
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
	go func() { _ = c.send(map[string]any{"type": "control_response", "response": response}) }()
}

// startupError explains a CLI that ended before a prompt was sent.
func (c *conversation) startupError() error {
	c.mu.Lock()
	failure := c.failure
	c.mu.Unlock()
	if failure != nil {
		return failure
	}
	stderr := c.proc.Stderr()
	switch {
	case strings.Contains(stderr, "No conversation found with session ID"):
		return harness.ErrResumeRejected
	case strings.Contains(stderr, "unknown option"):
		return fmt.Errorf("this version of Claude Code is not supported (%s). Update it with `claude update`; SoloQueue was tested with 2.1.358", firstLine(stderr))
	case stderr != "":
		return fmt.Errorf("Claude Code did not start: %s", stderr)
	}
	return nil
}

func (c *conversation) exitError() error {
	if err := c.startupError(); err != nil {
		return err
	}
	return fmt.Errorf("Claude Code ended unexpectedly (%s). Files may already have been changed; nothing was run again", c.proc.ExitState())
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}
