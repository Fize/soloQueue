// Package acp drives any coding CLI that speaks the Agent Client Protocol
// (version 1): JSON-RPC lines over stdio. Experimental.
//
// Verified with OpenCode 2.6.7, Antigravity CLI 1.5.20 and CodeBuddy Code
// 2.191.6; see docs/design/local-l2-harness.md.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/wire"
)

type obj = map[string]any

// JSON-RPC error codes of the protocol.
const (
	codeNoMethod   = -32601
	codeNoLogin    = -32000
	codeNoResource = -32002
)

// Driver implements harness.Driver for one CLI.
type Driver struct {
	id      string
	command []string
	quirks  quirks
}

var _ harness.Driver = Driver{}

// quirks is what one CLI needs beyond the protocol. The zero value is a CLI
// that is only known from the user's settings.
type quirks struct {
	login string // signs in; "" is unknown
	// minMajor is the oldest usable version, and update installs a new one.
	minMajor int
	update   string
	dropEnv  []string
	// tools offers SoloQueue's tools through the environment, or returns nil
	// to use the protocol's own way.
	tools func(harness.ToolServer) []string
	// meta is added to the client capabilities.
	meta obj
	// background: work may go on after the response to a prompt; see settle.
	background bool
}

// New returns the driver of a CLI the user configured. command is the program
// and the arguments that make it speak the protocol.
func New(id string, command []string) Driver { return Driver{id: id, command: command} }

// Open starts the CLI and opens or resumes a session.
func (d Driver) Open(ctx context.Context, spec harness.SessionSpec, procs *harness.Processes) (harness.Conversation, error) {
	c, err := d.start(spec, procs)
	if err != nil {
		return nil, err
	}
	if err := c.Handshake(ctx, func(ctx context.Context) error { return c.open(ctx, spec) }); err != nil {
		return nil, err
	}
	return c, nil
}

func (d Driver) start(spec harness.SessionSpec, procs *harness.Processes) (*conversation, error) {
	path, err := harness.Lookup(d.id, spec.Path, d.command[0])
	if err != nil {
		return nil, err
	}
	c := &conversation{driver: d, ephemeral: spec.Ephemeral, instructions: spec.SystemPrompt, mcpServers: []obj{}}
	env := harness.Environ(d.quirks.dropEnv...)
	if t := spec.Tools; t.Enabled() {
		var extra []string
		if d.quirks.tools != nil {
			extra = d.quirks.tools(t)
		}
		if extra != nil {
			env = append(env, extra...)
		} else {
			c.mcpServers = append(c.mcpServers, obj{"name": harness.ToolServerName, "command": t.Command, "args": []string{t.Arg},
				"env": []obj{{"name": t.EnvName, "value": t.EnvValue}}})
		}
	}
	proc, err := procs.Start(path, d.command[1:], spec.WorkDir, env)
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", harness.DisplayName(d.id), err)
	}
	c.Conn = wire.NewConn(d.id, proc)
	go c.Read(c.handle)
	return c, nil
}

type conversation struct {
	*wire.Conn
	driver       Driver
	ephemeral    bool
	instructions string // sent with the first message of a new session
	mcpServers   []obj
	features     features
	session      *session
	created      []string // sessions to delete on Close

	remove sync.Once

	mu     sync.Mutex
	turn   *turn
	window int
	work   background
}

// features are the parts of the agent's capabilities that matter here.
type features struct {
	Load    bool `json:"loadSession"`
	Prompts struct {
		Image bool `json:"image"`
	} `json:"promptCapabilities"`
	Session struct {
		SystemPrompt *struct{} `json:"systemPrompt"`
		Options      *struct{} `json:"options"`
		Resume       *struct{} `json:"resume"`
		Delete       *struct{} `json:"delete"`
	} `json:"sessionCapabilities"`
}

// rpcError is a JSON-RPC error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (e *rpcError) Error() string {
	var details struct {
		Details string `json:"details"`
	}
	if json.Unmarshal(e.Data, &details); details.Details != "" {
		return e.Message + ": " + details.Details
	}
	return e.Message
}

func (e *rpcError) unknownSession() bool {
	text := strings.ToLower(e.Error())
	return e.Code == codeNoResource || strings.Contains(text, "not found") || strings.Contains(text, "does not exist") || strings.Contains(text, "unknown session")
}

func (c *conversation) name() string { return harness.DisplayName(c.driver.id) }

// explain names the CLI and recognizes a missing login.
func (c *conversation) explain(err error) error {
	var rpc *rpcError
	if !errors.As(err, &rpc) {
		return err
	}
	if rpc.Code == codeNoLogin {
		return &harness.NotLoggedInError{ID: c.driver.id, Command: c.driver.quirks.login, Detail: rpc.Error()}
	}
	return fmt.Errorf("%s: %w", c.name(), rpc)
}

// call sends a request and waits for its result.
func (c *conversation) call(ctx context.Context, method string, params obj, result any) error {
	raw, err := c.Request(ctx, func(id string) any {
		return obj{"jsonrpc": "2.0", "id": id, "method": method, "params": params}
	})
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func (c *conversation) initialize(ctx context.Context) error {
	capabilities := obj{}
	if c.driver.quirks.meta != nil {
		capabilities["_meta"] = c.driver.quirks.meta
	}
	var hello struct {
		Version  int      `json:"protocolVersion"`
		Features features `json:"agentCapabilities"`
		Agent    struct {
			Version string `json:"version"`
		} `json:"agentInfo"`
	}
	if err := c.call(ctx, "initialize", obj{"protocolVersion": 1, "clientCapabilities": capabilities,
		"clientInfo": obj{"name": "soloqueue", "title": "SoloQueue", "version": "1"}}, &hello); err != nil {
		return c.explain(err)
	}
	if hello.Version != 1 {
		return fmt.Errorf("%s speaks version %d of the Agent Client Protocol; SoloQueue needs version 1", c.name(), hello.Version)
	}
	var major int
	if q := c.driver.quirks; q.minMajor > 0 {
		if _, err := fmt.Sscanf(hello.Agent.Version, "%d.", &major); err == nil && major < q.minMajor {
			return fmt.Errorf("%s %s is not supported. Update it with `%s`; SoloQueue needs version %d or later", c.name(), hello.Agent.Version, q.update, q.minMajor)
		}
	}
	c.features = hello.Features
	return nil
}

func (c *conversation) open(ctx context.Context, spec harness.SessionSpec) error {
	if err := c.initialize(ctx); err != nil {
		return err
	}
	var err error
	if spec.ResumeID == "" {
		c.session, err = c.newSession(ctx, spec.WorkDir)
	} else {
		if c.features.Session.SystemPrompt == nil {
			c.instructions = ""
		} // legacy sessions already have instructions
		c.session, err = c.resume(ctx, spec.ResumeID, spec.WorkDir)
	}
	if err == nil && spec.Model != "" {
		err = c.setModel(ctx, c.session, spec.Model)
	}
	if err == nil && spec.Effort != "" {
		err = c.setEffort(ctx, c.session, spec.Effort)
	}
	return c.explain(err)
}

func (c *conversation) setup(params obj) obj {
	if c.features.Session.SystemPrompt != nil && c.instructions != "" {
		params["systemPrompt"] = obj{"mode": "append", "content": []obj{{"type": "text", "text": c.instructions}}}
		c.instructions = ""
	}
	return params
}

func (c *conversation) newSession(ctx context.Context, dir string) (*session, error) {
	s := &session{}
	if err := c.call(ctx, "session/new", c.setup(obj{"cwd": dir, "mcpServers": c.mcpServers}), s); err != nil {
		return nil, err
	}
	if s.ID == "" {
		return nil, errors.New(c.name() + " opened a session without an id")
	}
	if c.ephemeral {
		c.mu.Lock()
		c.created = append(c.created, s.ID)
		c.mu.Unlock()
	}
	return s, nil
}

func (c *conversation) resume(ctx context.Context, id, dir string) (*session, error) {
	method := "session/resume"
	if c.features.Session.Resume == nil {
		if !c.features.Load {
			return nil, harness.ErrResumeRejected
		}
		method = "session/load" // also replays the messages, which nobody reads
	}
	s := &session{}
	err := c.call(ctx, method, c.setup(obj{"sessionId": id, "cwd": dir, "mcpServers": c.mcpServers}), s)
	var rpc *rpcError
	if errors.As(err, &rpc) && rpc.unknownSession() {
		return nil, harness.ErrResumeRejected
	}
	s.ID = id
	return s, err
}

// Close implements harness.Conversation. The protocol has no session that is
// not kept, so a temporary one is deleted where the CLI can do that.
func (c *conversation) Close() {
	c.remove.Do(func() {
		c.mu.Lock()
		sessions, busy := c.created, c.turn != nil
		c.mu.Unlock()
		if busy || c.features.Session.Delete == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for _, id := range sessions {
			if !c.Alive() || c.call(ctx, "session/delete", obj{"sessionId": id}, nil) != nil {
				return
			}
		}
	})
	c.Conn.Close()
}

// Prompt implements harness.Conversation.
func (c *conversation) Prompt(ctx context.Context, in harness.Input, sink func(harness.Event)) (harness.Result, error) {
	if len(in.Images) > 0 && !c.features.Prompts.Image {
		return harness.Result{}, fmt.Errorf("%s does not accept images", c.name())
	}
	t := newTurn(c.Proc, sink)
	c.mu.Lock()
	t.SetWindow(c.window)
	c.turn = t
	c.work = background{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.turn = nil
		c.mu.Unlock()
	}()
	var content []obj
	if c.instructions != "" {
		// The protocol has no system prompt. The audience tells a CLI that
		// understands it that the user did not write this.
		content = append(content, obj{"type": "text", "text": c.instructions, "annotations": obj{"audience": []string{"assistant"}}})
		c.instructions = ""
	}
	if in.Text != "" {
		content = append(content, obj{"type": "text", "text": in.Text})
	}
	for _, img := range in.Images {
		content = append(content, obj{"type": "image", "data": img.Data, "mimeType": img.MimeType})
	}
	return c.Run(ctx, t.Turn, func(ctx context.Context) error {
		t.Emit(harness.Event{Kind: harness.EventSession, Text: c.session.ID})
		var end struct {
			StopReason string `json:"stopReason"`
			Usage      usage  `json:"usage"`
		}
		// The response also ends a turn that was cancelled, so keep waiting.
		if err := c.call(context.WithoutCancel(ctx), "session/prompt", obj{"sessionId": c.session.ID, "prompt": content}, &end); err != nil {
			t.Finish(c.explain(err))
			return nil
		}
		t.report(end.Usage)
		if end.StopReason == "end_turn" && c.driver.quirks.background {
			if err := c.settle(ctx); err != nil {
				t.Finish(c.explain(err))
				return nil
			}
		}
		t.Finish(c.stopped(end.StopReason))
		return nil
	}, func() { c.interrupt(t) })
}

func (c *conversation) stopped(reason string) error {
	switch reason {
	case "end_turn", "":
		return nil
	case "cancelled":
		return errors.New(c.name() + ": the turn was cancelled")
	case "refusal":
		return errors.New(c.name() + ": the model refused to continue")
	case "max_tokens":
		return errors.New(c.name() + ": the reply reached the output limit of the model")
	case "max_turn_requests":
		return errors.New(c.name() + ": the turn reached its limit of model requests")
	}
	return fmt.Errorf("%s stopped: %s", c.name(), reason)
}

// interrupt stops the running turn. The session stays usable unless work is
// left in the background, which a cancelled turn does not end.
func (c *conversation) interrupt(t *turn) {
	t.stop()
	if !c.working() && c.Send(obj{"jsonrpc": "2.0", "method": "session/cancel", "params": obj{"sessionId": c.session.ID}}) == nil {
		ctx, cancel := context.WithTimeout(context.Background(), wire.InterruptGrace)
		defer cancel()
		if c.AwaitEnd(ctx, t.Turn) && !c.working() {
			return
		}
	}
	c.Conn.Close()
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

func (c *conversation) handle(line []byte) {
	var m message
	if json.Unmarshal(line, &m) != nil {
		return
	}
	request := len(m.ID) > 0 && string(m.ID) != "null"
	switch {
	case m.Method == "":
		var id string
		if json.Unmarshal(m.ID, &id) != nil {
			return
		}
		var err error
		if m.Error != nil {
			err = m.Error
		}
		c.Reply(id, m.Result, err)
	case m.Method == "session/request_permission" && request:
		c.answer(m.ID, "result", obj{"outcome": c.permit(m.Params)})
	case request:
		c.answer(m.ID, "error", obj{"code": codeNoMethod, "message": "not supported by SoloQueue"})
	case m.Method == "session/update":
		c.update(m.Params)
	case m.Method == childUpdate:
		c.child(m.Params)
	}
}

func (c *conversation) answer(id json.RawMessage, field string, value obj) {
	// Beside the reader: the CLI may be writing instead of reading.
	go func() { _ = c.Send(obj{"jsonrpc": "2.0", "id": id, field: value}) }()
}

// permit allows a request this one time, as SoloQueue does for every harness.
// "Always" would change the user's own settings, so it is never chosen.
func (c *conversation) permit(params json.RawMessage) obj {
	var ask struct {
		SessionID string `json:"sessionId"`
		Call      update `json:"toolCall"`
		Options   []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	t := c.current()
	if json.Unmarshal(params, &ask) == nil && t != nil && !t.stopping() {
		for _, o := range ask.Options {
			if o.Kind == "allow_once" {
				if ask.SessionID == c.session.ID {
					t.asked(&ask.Call)
				}
				return obj{"outcome": "selected", "optionId": o.ID}
			}
		}
	}
	return obj{"outcome": "cancelled"}
}

func (c *conversation) update(params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Update    update `json:"update"`
	}
	t := c.current()
	if t == nil || json.Unmarshal(params, &p) != nil {
		return
	}
	if p.SessionID != c.session.ID {
		t.Emit(harness.Event{Kind: harness.EventActivity}) // a subagent
		return
	}
	if u := &p.Update; u.Kind == "usage_update" && u.Size > 0 {
		c.mu.Lock()
		c.window = u.Size
		c.mu.Unlock()
	} else if c.driver.quirks.background && u.Status == "completed" {
		c.noteShell(u)
	}
	t.handle(&p.Update)
}

func (c *conversation) current() *turn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turn
}

// ModelOptions exposes the snapshot already received during session setup.
func (c *conversation) ModelOptions() []harness.Model {
	return c.session.catalog("")
}
