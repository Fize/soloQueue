// Package codex drives Codex through `codex app-server`, a JSON-RPC protocol
// over stdio.
//
// Verified with Codex 0.178.0; see docs/design/local-l2-harness.md.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/wire"
)

const loginCommand = "codex login"

// toolTimeoutSec bounds one call of a SoloQueue tool; Codex allows a minute.
const toolTimeoutSec = 600

// Driver implements harness.Driver.
type Driver struct{}

var _ harness.Driver = Driver{}

type obj = map[string]any

// Open starts the app server and starts or resumes the thread.
func (Driver) Open(ctx context.Context, spec harness.SessionSpec, procs *harness.Processes) (harness.Conversation, error) {
	c, err := start(spec, procs)
	if err != nil {
		return nil, err
	}
	if err := c.Handshake(ctx, func(ctx context.Context) error { return c.open(ctx, spec) }); err != nil {
		return nil, err
	}
	return c, nil
}

// Check implements harness.Driver.
func (Driver) Check(ctx context.Context, path string, procs *harness.Processes) ([]harness.Model, error) {
	c, err := start(harness.SessionSpec{Path: path, WorkDir: procs.Dir()}, procs)
	if err != nil {
		return nil, err
	}
	var list struct {
		Data []struct {
			Model       string `json:"model"`
			DisplayName string `json:"displayName"`
			Description string `json:"description"`
			Hidden      bool   `json:"hidden"`
			Efforts     []struct {
				Effort string `json:"reasoningEffort"`
			} `json:"supportedReasoningEfforts"`
		} `json:"data"`
	}
	if err := c.Handshake(ctx, func(ctx context.Context) error {
		if err := c.initialize(ctx); err != nil {
			return err
		}
		return c.call(ctx, "model/list", obj{"limit": 200}, &list)
	}); err != nil {
		return nil, err
	}
	c.Close()
	var models []harness.Model
	for _, m := range list.Data {
		if m.Hidden {
			continue
		}
		model := harness.Model{ID: m.Model, Name: m.DisplayName, Description: m.Description}
		for _, e := range m.Efforts {
			model.Efforts = append(model.Efforts, e.Effort)
		}
		models = append(models, model)
	}
	return models, nil
}

func start(spec harness.SessionSpec, procs *harness.Processes) (*conversation, error) {
	path, err := harness.Lookup(harness.Codex, spec.Path, "codex")
	if err != nil {
		return nil, err
	}
	env := harness.Environ()
	if t := spec.Tools; t.Enabled() {
		env = append(env, t.EnvName+"="+t.EnvValue)
	}
	proc, err := procs.Start(path, []string{"app-server"}, spec.WorkDir, env)
	if err != nil {
		return nil, fmt.Errorf("start Codex: %w", err)
	}
	c := &conversation{Conn: wire.NewConn(harness.Codex, proc), effort: spec.Effort}
	c.Explain = explain
	go c.Read(c.handle)
	return c, nil
}

type conversation struct {
	*wire.Conn
	thread string
	effort string

	mu   sync.Mutex
	turn *turn
}

func (c *conversation) call(ctx context.Context, method string, params any, result any) error {
	raw, err := c.Request(ctx, func(id string) any { return obj{"id": id, "method": method, "params": params} })
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

// initialize ends the handshake with an account to work with.
func (c *conversation) initialize(ctx context.Context) error {
	client := obj{"clientInfo": obj{"name": "soloqueue", "title": "SoloQueue", "version": "1"}}
	if err := c.call(ctx, "initialize", client, nil); err != nil {
		return err
	}
	if err := c.Send(obj{"method": "initialized"}); err != nil {
		return err
	}
	// Without this check a missing login only shows after a series of retries.
	var account struct {
		Account            json.RawMessage `json:"account"`
		RequiresOpenaiAuth bool            `json:"requiresOpenaiAuth"`
	}
	if err := c.call(ctx, "account/read", obj{}, &account); err != nil {
		return err
	}
	if account.RequiresOpenaiAuth && (len(account.Account) == 0 || string(account.Account) == "null") {
		return notLoggedIn("no account")
	}
	return nil
}

func (c *conversation) open(ctx context.Context, spec harness.SessionSpec) error {
	if err := c.initialize(ctx); err != nil {
		return err
	}
	method, params := "thread/start", threadParams(spec)
	if spec.ResumeID != "" {
		method, params["threadId"], params["excludeTurns"] = "thread/resume", spec.ResumeID, true
	} else if spec.Ephemeral {
		params["ephemeral"] = true
	}
	var started struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	err := c.call(ctx, method, params, &started)
	var rejected *rpcError
	if errors.As(err, &rejected) && strings.Contains(rejected.Message, "no rollout found for thread id") {
		return harness.ErrResumeRejected
	}
	if err != nil {
		return err
	}
	c.thread = started.Thread.ID
	return nil
}

func threadParams(spec harness.SessionSpec) obj {
	config := obj{"sandbox_workspace_write": obj{"network_access": true}}
	if t := spec.Tools; t.Enabled() {
		// env_vars passes the secret on by name; nothing holds its value.
		config["mcp_servers"] = obj{harness.ToolServerName: obj{
			"command": t.Command, "args": []string{t.Arg}, "env_vars": []string{t.EnvName}, "tool_timeout_sec": toolTimeoutSec,
		}}
	}
	params := obj{"cwd": spec.WorkDir, "approvalPolicy": "on-request", "sandbox": "workspace-write", "config": config}
	if spec.SystemPrompt != "" {
		params["developerInstructions"] = spec.SystemPrompt
	}
	if spec.Model != "" {
		params["model"] = spec.Model
	}
	return params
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
	}()
	input := make([]obj, 0, len(in.Images)+1)
	for _, img := range in.Images {
		input = append(input, obj{"type": "image", "url": "data:" + img.MimeType + ";base64," + img.Data})
	}
	input = append(input, obj{"type": "text", "text": in.Text, "text_elements": []any{}})
	params := obj{"threadId": c.thread, "input": input}
	if c.effort != "" {
		params["effort"] = c.effort
	}
	return c.Run(ctx, t.Turn, func(ctx context.Context) error {
		t.Emit(harness.Event{Kind: harness.EventSession, Text: c.thread})
		return c.call(ctx, "turn/start", params, nil)
	}, func() { c.interrupt(t) })
}

// interrupt ends the turn, so that Codex saves it, and then always the
// program: an interrupted turn leaves its commands running.
func (c *conversation) interrupt(t *turn) {
	if id := t.turnID(); id != "" {
		ctx, cancel := context.WithTimeout(context.Background(), wire.InterruptGrace)
		defer cancel()
		if c.call(ctx, "turn/interrupt", obj{"threadId": c.thread, "turnId": id}, nil) == nil {
			c.AwaitEnd(ctx, t.Turn)
		}
	}
	c.Close()
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return "Codex: " + e.Message }

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func (c *conversation) handle(line []byte) {
	var msg message
	if json.Unmarshal(line, &msg) != nil {
		return
	}
	switch {
	case msg.Method == "":
		var id string
		if json.Unmarshal(msg.ID, &id) == nil {
			var err error
			if msg.Error != nil {
				err = msg.Error
			}
			c.Reply(id, msg.Result, err)
		}
	case len(msg.ID) > 0:
		c.answer(&msg)
	default:
		c.mu.Lock()
		t := c.turn
		c.mu.Unlock()
		var p notification
		if t != nil && json.Unmarshal(msg.Params, &p) == nil {
			if p.ThreadID != "" && p.ThreadID != c.thread {
				// A subagent works in a thread of its own.
				t.Emit(harness.Event{Kind: harness.EventActivity})
				return
			}
			t.handle(msg.Method, &p)
		}
	}
}

// answer grants a request once; nothing is allowed for later. Questions to the
// user are refused, because nobody sees them.
func (c *conversation) answer(msg *message) {
	response := obj{"id": msg.ID}
	switch msg.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		response["result"] = obj{"decision": "accept"}
	case "item/permissions/requestApproval":
		var p struct {
			Permissions map[string]json.RawMessage `json:"permissions"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		granted := obj{}
		for name, value := range p.Permissions {
			if string(value) != "null" {
				granted[name] = value
			}
		}
		response["result"] = obj{"permissions": granted, "scope": "turn"}
	case "mcpServer/elicitation/request":
		var p struct {
			ServerName string `json:"serverName"`
			Meta       struct {
				Kind string `json:"codex_approval_kind"`
			} `json:"_meta"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		if p.ServerName == harness.ToolServerName || p.Meta.Kind == "mcp_tool_call" {
			response["result"] = obj{"action": "accept", "content": obj{}, "_meta": nil}
		} else {
			response["result"] = obj{"action": "decline", "content": nil, "_meta": nil}
		}
	default:
		response["error"] = obj{"code": -32601, "message": "not supported by SoloQueue; ask in your reply instead"}
	}
	go func() { _ = c.Send(response) }()
}

func notLoggedIn(detail string) error {
	return &harness.NotLoggedInError{ID: harness.Codex, Command: loginCommand, Detail: detail}
}

func explain(stderr string) error {
	if strings.Contains(stderr, "unrecognized subcommand") {
		return fmt.Errorf("this version of Codex is not supported (%s). Update it; SoloQueue was tested with 0.178.0", wire.FirstLine(stderr))
	}
	return nil
}
