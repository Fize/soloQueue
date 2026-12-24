// Package mcpbridge offers a few SoloQueue tools to a running harness over MCP.
//
// The harness starts `soloqueue __internal_harness_mcp` as a stdio MCP server.
// That program only relays bytes to this process, which holds the tools. A
// token decides which conversation a connection belongs to, so nothing the
// model sends can select another errand, directory or memory.
package mcpbridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

const (
	handshakeTimeout = 5 * time.Second
	maxTokenLine     = 256
	maxMessage       = 8 << 20
	callTimeout      = 10 * time.Minute
)

// Tool is what can be offered; tools.Tool satisfies it.
type Tool interface {
	Name() string
	Description() string
	Parameters() json.RawMessage
	Execute(ctx context.Context, args string) (string, error)
}

// Bridge accepts relay connections on a loopback port. It starts listening
// with the first grant.
type Bridge struct {
	command string

	mu     sync.Mutex
	ln     net.Listener
	grants map[string]*Grant
	closed bool
}

// New returns a bridge whose relay is started as command; empty means the
// running executable.
func New(command string) *Bridge {
	return &Bridge{command: command, grants: make(map[string]*Grant)}
}

// Grant gives one harness conversation access to its tools. Calls only work
// while a turn is running and use that turn's context.
type Grant struct {
	bridge *Bridge
	token  string
	server harness.ToolServer

	mu      sync.Mutex
	tools   []Tool
	turn    context.Context // nil between turns
	conns   map[net.Conn]struct{}
	revoked bool
}

// Grant registers a new conversation. The caller ends it with Revoke.
func (b *Bridge) Grant(tools []Tool) (*Grant, error) {
	command := b.command
	if command == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("locate the SoloQueue executable: %w", err)
		}
		command = exe
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, net.ErrClosed
	}
	if b.ln == nil {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("listen for harness tools: %w", err)
		}
		b.ln = ln
		go b.accept(ln)
	}
	g := &Grant{bridge: b, token: hex.EncodeToString(secret), tools: tools, conns: make(map[net.Conn]struct{})}
	g.server = harness.ToolServer{Command: command, Arg: Subcommand, EnvName: envName, EnvValue: b.ln.Addr().String() + " " + g.token}
	b.grants[g.token] = g
	return g, nil
}

// Close ends every connection and refuses new grants.
func (b *Bridge) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.closed = true
	if b.ln != nil {
		_ = b.ln.Close()
	}
	grants := make([]*Grant, 0, len(b.grants))
	for _, g := range b.grants {
		grants = append(grants, g)
	}
	b.mu.Unlock()
	for _, g := range grants {
		g.Revoke()
	}
}

func (b *Bridge) accept(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			b.mu.Lock()
			closed := b.closed
			b.mu.Unlock()
			if closed {
				return
			}
			time.Sleep(100 * time.Millisecond) // e.g. out of file descriptors
			continue
		}
		go b.serve(conn)
	}
}

func (b *Bridge) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(handshakeTimeout))
	reader := bufio.NewReader(conn)
	// The limit is enforced before the token is known to be valid.
	token := make([]byte, 0, maxTokenLine)
	for {
		c, err := reader.ReadByte()
		if err != nil || len(token) == maxTokenLine {
			return
		}
		if c == '\n' {
			break
		}
		token = append(token, c)
	}
	_ = conn.SetReadDeadline(time.Time{})
	b.mu.Lock()
	g := b.grants[string(token)]
	b.mu.Unlock()
	if g == nil || !g.attach(conn) {
		return
	}
	defer g.detach(conn)
	g.serve(reader, conn)
}

// Server describes the MCP server to the harness.
func (g *Grant) Server() harness.ToolServer { return g.server }

// SetTools replaces the implementations, for example after the agent that owns
// them was rebuilt.
func (g *Grant) SetTools(tools []Tool) {
	g.mu.Lock()
	g.tools = tools
	g.mu.Unlock()
}

// Begin opens a turn. Calls run under ctx until the returned function ends it.
func (g *Grant) Begin(ctx context.Context) (end func()) {
	turn, cancel := context.WithCancel(ctx)
	g.mu.Lock()
	g.turn = turn
	g.mu.Unlock()
	return func() {
		g.mu.Lock()
		if g.turn == turn {
			g.turn = nil
		}
		g.mu.Unlock()
		cancel()
	}
}

// Revoke invalidates the token and drops its connections.
func (g *Grant) Revoke() {
	g.bridge.mu.Lock()
	delete(g.bridge.grants, g.token)
	g.bridge.mu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revoked, g.turn = true, nil
	for conn := range g.conns {
		_ = conn.Close()
	}
}

func (g *Grant) attach(conn net.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.revoked {
		return false
	}
	g.conns[conn] = struct{}{}
	return true
}

func (g *Grant) detach(conn net.Conn) {
	g.mu.Lock()
	delete(g.conns, conn)
	g.mu.Unlock()
}

// serve speaks newline-delimited JSON-RPC. mcp-go's own stdio server keeps one
// global session per process and cannot serve several clients.
func (g *Grant) serve(in io.Reader, out io.Writer) {
	srv := server.NewMCPServer("soloqueue", "1", server.WithToolCapabilities(false))
	g.mu.Lock()
	for _, t := range g.tools {
		tool := mcp.NewToolWithRawSchema(t.Name(), t.Description(), t.Parameters())
		srv.AddTool(tool, g.call)
	}
	g.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	var calls sync.WaitGroup
	defer calls.Wait()
	defer cancel()
	var writeMu sync.Mutex
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 64<<10), maxMessage)
	for lines.Scan() {
		if strings.TrimSpace(lines.Text()) == "" {
			continue
		}
		msg := json.RawMessage(append([]byte(nil), lines.Bytes()...))
		handle := func() {
			response := srv.HandleMessage(ctx, msg)
			if response == nil { // a notification
				return
			}
			data, err := json.Marshal(response)
			if err != nil {
				return
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			_, _ = out.Write(append(data, '\n'))
		}
		var head struct {
			Method string `json:"method"`
		}
		if json.Unmarshal(msg, &head) == nil && head.Method == string(mcp.MethodToolsCall) {
			calls.Add(1)
			go func() {
				defer calls.Done()
				handle()
			}()
			continue
		}
		handle()
	}
}

func (g *Grant) call(ctx context.Context, req mcp.CallToolRequest) (res *mcp.CallToolResult, _ error) {
	g.mu.Lock()
	turn := g.turn
	var tool Tool
	for _, t := range g.tools {
		if t.Name() == req.Params.Name {
			tool = t
		}
	}
	g.mu.Unlock()
	if tool == nil {
		return mcp.NewToolResultError("this tool is not available"), nil
	}
	if turn == nil {
		return mcp.NewToolResultError("no SoloQueue turn is running, so the call was refused"), nil
	}
	// The values and the end of the turn count, and so does a lost connection.
	callCtx, cancel := context.WithCancel(turn)
	defer cancel()
	defer context.AfterFunc(ctx, cancel)()
	if s, ok := tool.(interface{ ProgressSupervised() bool }); !ok || !s.ProgressSupervised() {
		var stop context.CancelFunc
		callCtx, stop = context.WithTimeout(callCtx, callTimeout)
		defer stop()
	}

	args := []byte("{}")
	if req.Params.Arguments != nil {
		var err error
		if args, err = json.Marshal(req.Params.Arguments); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
	}
	defer func() {
		if p := recover(); p != nil {
			res = mcp.NewToolResultError(fmt.Sprintf("the tool failed unexpectedly: %v", p))
		}
	}()
	text, err := tool.Execute(callCtx, string(args))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(text), nil
}
