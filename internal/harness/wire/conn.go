// Package wire is what the drivers share: one program that exchanges JSON
// lines over stdio, and the bookkeeping of a running turn.
package wire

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
	// InterruptGrace is how long an interrupted turn may take to report its
	// end before the program is closed instead.
	InterruptGrace = 5 * time.Second
)

// Conn is a running program speaking JSON lines.
type Conn struct {
	Proc *harness.Process
	name string // user-facing name of the harness

	writeMu sync.Mutex

	mu      sync.Mutex
	replies map[string]chan reply
	seq     int
	dead    bool
	ended   chan struct{}

	// Explain turns stderr into a reason the program ended, or nil. Optional.
	Explain func(stderr string) error
}

type reply struct {
	result json.RawMessage
	err    error
}

// NewConn wraps proc. The caller sets Explain and then calls Read once.
func NewConn(id string, proc *harness.Process) *Conn {
	return &Conn{Proc: proc, name: harness.DisplayName(id), replies: make(map[string]chan reply), ended: make(chan struct{})}
}

// Read passes every JSON line to handle until the program ends.
func (c *Conn) Read(handle func(line []byte)) {
	defer close(c.ended)
	reader := bufio.NewReaderSize(c.Proc.Stdout, 64<<10)
	for {
		line, err := reader.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] == '{' {
			handle(line)
		}
		if err != nil {
			break
		}
	}
	c.mu.Lock()
	c.dead = true
	c.mu.Unlock()
	// Commands of a crashed program would stay behind.
	go c.Proc.Stop()
	select {
	case <-c.Proc.Done():
	case <-time.After(2 * time.Second):
	}
}

// Alive implements harness.Conversation.
func (c *Conn) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.dead
}

// Close implements harness.Conversation.
func (c *Conn) Close() {
	c.mu.Lock()
	c.dead = true
	c.mu.Unlock()
	c.Proc.Stop()
	<-c.ended
}

// Send writes one JSON line.
func (c *Conn) Send(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.Proc.Stdin.Write(append(data, '\n'))
	return err
}

// SendPrompt is Send for a prompt that gets no reply of its own: when it fails
// because the program ended, that is the error.
func (c *Conn) SendPrompt(v any) error { return c.explainWrite(c.Send(v)) }

func (c *Conn) explainWrite(err error) error {
	if err == nil {
		return nil
	}
	select {
	case <-c.ended: // the exit explains more than a broken pipe
		return c.ExitError()
	case <-time.After(2 * time.Second):
		return fmt.Errorf("send to %s: %w", c.name, err)
	}
}

// Request sends the message made for a new request id and waits for Reply.
func (c *Conn) Request(ctx context.Context, message func(id string) any) (json.RawMessage, error) {
	answer := make(chan reply, 1)
	c.mu.Lock()
	c.seq++
	id := "soloqueue-" + strconv.Itoa(c.seq)
	c.replies[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.replies, id)
		c.mu.Unlock()
	}()
	sent := make(chan error, 1)
	go func() { sent <- c.Send(message(id)) }()
	for {
		select {
		case err := <-sent:
			if err != nil {
				return nil, c.explainWrite(err)
			}
			sent = nil
		case r := <-answer:
			return r.result, r.err
		case <-c.ended:
			return nil, c.ExitError()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Reply hands the answer to request id to its waiter.
func (c *Conn) Reply(id string, result json.RawMessage, err error) {
	c.mu.Lock()
	answer := c.replies[id]
	c.mu.Unlock()
	if answer != nil {
		select {
		case answer <- reply{result, err}:
		default:
		}
	}
}

// Handshake runs the requests that open a conversation. On failure the program
// is closed and the error names the reason.
func (c *Conn) Handshake(ctx context.Context, open func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	err := open(ctx)
	if err == nil {
		return nil
	}
	cause := context.Cause(ctx)
	c.Close()
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		return fmt.Errorf("%s did not start within %s", c.name, openTimeout)
	case cause != nil:
		return cause
	}
	if explained := c.explained(); explained != nil {
		return explained
	}
	if stderr := c.Proc.Stderr(); errors.Is(err, errEnded) && stderr != "" {
		return fmt.Errorf("%s did not start: %s", c.name, lastLines(stderr, 5))
	}
	return err
}

func (c *Conn) explained() error {
	if c.Explain == nil {
		return nil
	}
	return c.Explain(c.Proc.Stderr())
}

// errEnded marks the error of a program that ended for no known reason.
var errEnded = errors.New("nothing was run again")

// ExitError explains a program that ended by itself.
func (c *Conn) ExitError() error {
	if err := c.explained(); err != nil {
		return err
	}
	stderr := c.Proc.Stderr()
	if stderr != "" {
		stderr = ": " + lastLines(stderr, 5)
	}
	return fmt.Errorf("%s ended unexpectedly (%s). Files may already have been changed; %w%s", c.name, c.Proc.ExitState(), errEnded, stderr)
}

// Run is the body of harness.Conversation.Prompt: it sends the prompt beside the reader (a long prompt and pending output could
// fill both pipes otherwise) and waits for the end. When ctx ends first,
// interrupt has to stop the turn or close the program.
func (c *Conn) Run(ctx context.Context, t *Turn, send func(ctx context.Context) error, interrupt func()) (harness.Result, error) {
	c.mu.Lock()
	if c.dead {
		c.mu.Unlock()
		return harness.Result{}, c.ExitError()
	}
	c.mu.Unlock()
	defer t.detach()
	go func() {
		if err := send(ctx); err != nil && ctx.Err() == nil {
			t.Finish(err)
		}
	}()
	select {
	case <-t.done:
	case <-c.ended:
		t.Finish(c.ExitError())
	case <-ctx.Done():
		interrupt()
		res, _ := t.outcome()
		return res, context.Cause(ctx)
	}
	return t.outcome()
}

// AwaitEnd waits until t ended after an interrupt, and reports whether it did.
func (c *Conn) AwaitEnd(ctx context.Context, t *Turn) bool {
	select {
	case <-t.done:
		return true
	case <-c.ended:
	case <-ctx.Done():
	}
	return false
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// FirstLine returns the first line of s.
func FirstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

// JSON returns raw as valid JSON text for tool arguments.
func JSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	if !json.Valid(raw) {
		return fmt.Sprintf("%q", string(raw))
	}
	return string(raw)
}

// ToolName drops the prefix that harnesses put before SoloQueue's own tools.
func ToolName(name string) string {
	return strings.TrimPrefix(name, "mcp__"+harness.ToolServerName+"__")
}
