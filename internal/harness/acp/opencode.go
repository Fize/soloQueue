package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

const (
	configEnv   = "OPENCODE_CONFIG_CONTENT"
	childUpdate = "opencode/session/child_update"
)

// OpenCode returns the driver of OpenCode.
func OpenCode() Driver {
	return Driver{id: harness.OpenCode, command: []string{"opencode", "acp"}, quirks: quirks{
		login: "opencode auth login", minMajor: 2, update: "opencode upgrade",
		dropEnv: []string{"OPENCODE_SESSION_ID"}, tools: openCodeTools,
		meta: obj{"opencode/child-session-updates": true}, background: true,
	}}
}

// openCodeTools configures the server for this process only. OpenCode would let
// the model reach a server given through the protocol only from scripts it
// writes ("Code Mode"), and SoloQueue could not tell which tool a call serves.
// The server inherits its secret from the environment.
func openCodeTools(t harness.ToolServer) []string {
	config := obj{}
	if own := os.Getenv(configEnv); own != "" && json.Unmarshal([]byte(own), &config) != nil {
		return nil
	}
	mcp, ok := child(config, "mcp")
	if !ok {
		return nil
	}
	servers, ok := child(mcp, "servers")
	if !ok {
		return nil
	}
	servers[harness.ToolServerName] = obj{"type": "local", "command": []string{t.Command, t.Arg}, "codemode": false,
		"timeout": obj{"execution": harness.ToolTimeout.Milliseconds()}}
	data, err := json.Marshal(config)
	if err != nil {
		return nil
	}
	return []string{configEnv + "=" + string(data), t.EnvName + "=" + t.EnvValue}
}

func child(parent obj, key string) (obj, bool) {
	if parent[key] == nil {
		parent[key] = obj{}
	}
	o, ok := parent[key].(obj)
	return o, ok
}

// background is the work that goes on after OpenCode answered a prompt: its
// subagents always run beside the conversation, and so do long commands. When
// one ends, OpenCode wakes the model, which then gives the real answer.
type background struct {
	started  bool
	children map[string]bool
	shells   map[int]bool // process ids
}

// child notes when a subagent starts and ends.
func (c *conversation) child(params json.RawMessage) {
	var p struct {
		ID     string `json:"childSessionId"`
		Type   string `json:"type"`
		Status string `json:"status"`
	}
	t := c.current()
	if t == nil || json.Unmarshal(params, &p) != nil {
		return
	}
	t.Emit(harness.Event{Kind: harness.EventActivity})
	if p.Type != "status" {
		t.proc.TrackSoon()
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.work.started = true
	switch p.Status {
	case "created", "running":
		if c.work.children == nil {
			c.work.children = make(map[string]bool)
		}
		c.work.children[p.ID] = true
	default:
		delete(c.work.children, p.ID)
	}
}

var shellPID = regexp.MustCompile(`(?m)^PID: (\d+)$`)

// noteShell remembers a command that goes on in the background.
func (c *conversation) noteShell(u *update) {
	var out struct {
		Metadata struct {
			Status  string `json:"status"`
			ShellID string `json:"shellID"`
		} `json:"metadata"`
	}
	if json.Unmarshal(u.RawOutput, &out) != nil || out.Metadata.Status != "running" || out.Metadata.ShellID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.work.started = true
	if m := shellPID.FindStringSubmatch(u.output()); m != nil {
		if c.work.shells == nil {
			c.work.shells = make(map[int]bool)
		}
		pid, _ := strconv.Atoi(m[1])
		c.work.shells[pid] = true
	}
}

// working reports whether background work is going on.
func (c *conversation) working() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for pid := range c.work.shells {
		if !exists(pid) {
			delete(c.work.shells, pid)
		}
	}
	return len(c.work.children)+len(c.work.shells) > 0
}

func exists(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	defer func() { _ = p.Release() }()
	if runtime.GOOS == "windows" {
		return true // FindProcess fails when there is none
	}
	err = p.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

const (
	settlePoll = 250 * time.Millisecond
	// settleQuiet is how long the session has to be idle after the last work
	// ended. OpenCode takes about 0.1s to wake the model.
	settleQuiet = 2 * time.Second
)

// settle waits until the background work ended and the model said what it had
// to say about it.
func (c *conversation) settle(ctx context.Context) error {
	c.mu.Lock()
	started := c.work.started
	c.mu.Unlock()
	if !started {
		return nil
	}
	quiet := time.Now()
	for time.Since(quiet) < settleQuiet {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settlePoll):
		}
		if c.working() {
			quiet = time.Now()
			continue
		}
		busy, err := c.busy(ctx)
		if err != nil {
			return err
		}
		if busy {
			quiet = time.Now()
		}
	}
	return nil
}

// busy asks whether the model is running. OpenCode has no question for that,
// but it refuses to steer an idle session before it looks at the message, and
// a running one because this message is invalid. Neither changes anything.
func (c *conversation) busy(ctx context.Context) (bool, error) {
	err := c.call(ctx, "_session/steering", obj{"sessionId": c.session.ID,
		"prompt": []obj{{"type": "image", "data": "", "mimeType": "image/png"}}}, nil)
	var refused *rpcError
	if errors.As(err, &refused) {
		return refused.Code != codeNoMethod, nil
	}
	return false, err
}
