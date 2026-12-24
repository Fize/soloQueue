// Package pi drives Pi through `pi --mode rpc`, commands and events as JSON
// lines over stdio.
//
// Verified with Pi 1.10.0; see docs/design/local-l2-harness.md.
package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/wire"
)

const loginCommand = "pi auth login <provider>"

// Driver implements harness.Driver.
type Driver struct{}

var _ harness.Driver = Driver{}

type obj = map[string]any

// extension offers SoloQueue's tools: Pi takes MCP servers from its settings
// or from an extension, and the user's settings are not ours to change. The
// secret stays in the environment.
func extension(t harness.ToolServer) []byte {
	text := func(s string) string { data, _ := json.Marshal(s); return string(data) }
	return []byte(`export default function (pi) {
  if (!pi.registerMcpServer) throw new Error("SoloQueue needs Pi 0.99.0 or newer; run ` + "`pi update self`" + `");
  pi.registerMcpServer(` + text(harness.ToolServerName) + `, {
    command: ` + text(t.Command) + `,
    args: [` + text(t.Arg) + `],
    env: { ` + text(t.EnvName) + `: process.env[` + text(t.EnvName) + `] },
    exposure: "direct",
    timeout: ` + strconv.Itoa(int(harness.ToolTimeout.Seconds())) + `,
  });
}
`)
}

func arguments(spec harness.SessionSpec, extension string) []string {
	args := []string{"--mode", "rpc"}
	if spec.ResumeID != "" {
		args = append(args, "--session", spec.ResumeID)
	} else if spec.Ephemeral {
		args = append(args, "--no-session")
	}
	if spec.Model != "" {
		args = append(args, "--model", spec.Model)
	}
	if spec.Effort != "" {
		args = append(args, "--thinking", spec.Effort)
	}
	if spec.SystemPrompt != "" {
		args = append(args, "--append-system-prompt", spec.SystemPrompt)
	}
	if extension != "" {
		args = append(args, "--extension", extension)
	}
	return args
}

// Open starts the CLI and asks for the session it opened.
func (Driver) Open(ctx context.Context, spec harness.SessionSpec, procs *harness.Processes) (harness.Conversation, error) {
	c, err := start(spec, procs)
	if err != nil {
		return nil, err
	}
	if err := c.Handshake(ctx, c.open); err != nil {
		return nil, err
	}
	return c, nil
}

// thinkingLevels are Pi's levels in ascending order.
var thinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

type model struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Provider  string             `json:"provider"`
	Reasoning bool               `json:"reasoning"`
	Levels    map[string]*string `json:"thinkingLevelMap"`
}

// efforts follows Pi: null rules a level out, and the two highest exist only
// when they are listed.
func (m model) efforts() []string {
	if !m.Reasoning {
		return nil
	}
	var out []string
	for _, level := range thinkingLevels {
		mapped, listed := m.Levels[level]
		if (listed && mapped == nil) || (!listed && (level == "xhigh" || level == "max")) {
			continue
		}
		out = append(out, level)
	}
	return out
}

// Check implements harness.Driver.
func (Driver) Check(ctx context.Context, path string, procs *harness.Processes) ([]harness.Model, error) {
	c, err := start(harness.SessionSpec{Path: path, WorkDir: procs.Dir(), Ephemeral: true}, procs)
	if err != nil {
		return nil, err
	}
	var list struct {
		Models []model `json:"models"`
	}
	if err := c.Handshake(ctx, func(ctx context.Context) error {
		return c.command(ctx, obj{"type": "get_available_models"}, &list)
	}); err != nil {
		return nil, err
	}
	c.Close()
	if len(list.Models) == 0 {
		return nil, &harness.NotLoggedInError{ID: harness.Pi, Command: loginCommand, Detail: "no models available"}
	}
	models := make([]harness.Model, len(list.Models))
	for i, m := range list.Models {
		models[i] = harness.Model{ID: m.Provider + "/" + m.ID, Name: m.Name, Description: m.Provider, Efforts: m.efforts()}
	}
	return models, nil
}

func start(spec harness.SessionSpec, procs *harness.Processes) (*conversation, error) {
	path, err := harness.Lookup(harness.Pi, spec.Path, "pi")
	if err != nil {
		return nil, err
	}
	env, ext := harness.Environ(), ""
	if t := spec.Tools; t.Enabled() {
		env = append(env, t.EnvName+"="+t.EnvValue)
		if ext, err = procs.File(".js", extension(t)); err != nil {
			return nil, fmt.Errorf("prepare the SoloQueue extension for Pi: %w", err)
		}
	}
	proc, err := procs.Start(path, arguments(spec, ext), spec.WorkDir, env)
	if err != nil {
		return nil, fmt.Errorf("start Pi: %w", err)
	}
	c := &conversation{Conn: wire.NewConn(harness.Pi, proc)}
	c.Explain = explain
	go c.Read(c.handle)
	return c, nil
}

type conversation struct {
	*wire.Conn
	session string
	window  int

	mu   sync.Mutex
	turn *turn
}

func (c *conversation) command(ctx context.Context, body obj, result any) error {
	raw, err := c.Request(ctx, func(id string) any { body["id"] = id; return body })
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func (c *conversation) open(ctx context.Context) error {
	var state struct {
		SessionID string `json:"sessionId"`
		Model     struct {
			ContextWindow int `json:"contextWindow"`
		} `json:"model"`
	}
	if err := c.command(ctx, obj{"type": "get_state"}, &state); err != nil {
		return err
	}
	c.session, c.window = state.SessionID, state.Model.ContextWindow
	return nil
}

// Prompt implements harness.Conversation.
func (c *conversation) Prompt(ctx context.Context, in harness.Input, sink func(harness.Event)) (harness.Result, error) {
	t := newTurn(c.Proc, sink)
	t.SetWindow(c.window)
	c.mu.Lock()
	c.turn = t
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.turn = nil
		c.mu.Unlock()
	}()
	// An extension may have started a run of its own since the last turn; the
	// prompt then follows it instead of being refused.
	body := obj{"type": "prompt", "message": in.Text, "streamingBehavior": "followUp"}
	if len(in.Images) > 0 {
		images := make([]obj, len(in.Images))
		for i, img := range in.Images {
			images[i] = obj{"type": "image", "data": img.Data, "mimeType": img.MimeType}
		}
		body["images"] = images
	}
	return c.Run(ctx, t.Turn, func(ctx context.Context) error {
		t.Emit(harness.Event{Kind: harness.EventSession, Text: c.session})
		var accepted struct {
			Disposition string `json:"disposition"`
		}
		if err := c.command(ctx, body, &accepted); err != nil {
			return err
		}
		if accepted.Disposition == "handled" { // by an extension, without a run
			t.Finish(nil)
		}
		return nil
	}, func() { c.interrupt(t) })
}

// interrupt stops the running turn and its commands. The session stays usable.
func (c *conversation) interrupt(t *turn) {
	ctx, cancel := context.WithTimeout(context.Background(), wire.InterruptGrace)
	defer cancel()
	if c.command(ctx, obj{"type": "clear_queue"}, nil) == nil && c.command(ctx, obj{"type": "abort"}, nil) == nil && c.AwaitEnd(ctx, t.Turn) {
		return
	}
	c.Close()
}

func (c *conversation) handle(line []byte) {
	var ev event
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	switch ev.Type {
	case "response":
		var err error
		if !ev.Success {
			err = failure(ev.Error)
		}
		if ev.Command == "prompt" && ev.Success {
			// Before the reply is handed over: the run may end right after it.
			if t := c.current(); t != nil {
				t.accept()
			}
		}
		c.Reply(ev.ID, ev.Data, err)
	case "extension_ui_request":
		switch ev.Method {
		case "select", "confirm", "input", "editor":
			// Nobody sees the dialog. Extensions treat this as "no".
			go func() { _ = c.Send(obj{"type": "extension_ui_response", "id": ev.ID, "cancelled": true}) }()
		}
	default:
		if t := c.current(); t != nil {
			t.handle(&ev)
		}
	}
}

func (c *conversation) current() *turn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turn
}

func failure(text string) error {
	for _, hint := range []string{"No API key found", "No models available", "Use /login"} {
		if strings.Contains(text, hint) {
			return &harness.NotLoggedInError{ID: harness.Pi, Command: loginCommand, Detail: wire.FirstLine(text)}
		}
	}
	return errors.New("Pi: " + strings.TrimSpace(text))
}

func explain(stderr string) error {
	switch {
	case strings.Contains(stderr, "No session found matching"):
		return harness.ErrResumeRejected
	case strings.Contains(stderr, "Unknown option"):
		return fmt.Errorf("this version of Pi is not supported (%s). Update it with `pi update self`; SoloQueue was tested with 1.10.0", wire.FirstLine(stderr))
	}
	return nil
}
