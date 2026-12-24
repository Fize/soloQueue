package mcpbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

type fakeTool struct {
	name string
	run  func(ctx context.Context, args string) (string, error)
}

func (f fakeTool) Name() string                { return f.name }
func (f fakeTool) Description() string         { return "does " + f.name }
func (f fakeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (f fakeTool) Execute(ctx context.Context, args string) (string, error) {
	return f.run(ctx, args)
}

type client struct {
	t    *testing.T
	conn net.Conn
	in   *bufio.Reader
}

func dial(t *testing.T, g *Grant, token string) *client {
	t.Helper()
	addr, own, _ := strings.Cut(g.Server().EnvValue, " ")
	if token == "" {
		token = own
	}
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, token+"\n")
	return &client{t: t, conn: conn, in: bufio.NewReader(conn)}
}

func (c *client) ask(method, params string) (string, error) {
	_, _ = io.WriteString(c.conn, `{"jsonrpc":"2.0","id":1,"method":"`+method+`","params":`+params+"}\n")
	return c.in.ReadString('\n')
}

func (c *client) call(name string) string {
	c.t.Helper()
	line, err := c.ask("tools/call", `{"name":"`+name+`","arguments":{"a":1}}`)
	if err != nil {
		c.t.Fatal(err)
	}
	return line
}

func grant(t *testing.T, b *Bridge, tools ...Tool) *Grant {
	t.Helper()
	g, err := b.Grant(tools)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestConversationsOnlyReachTheirOwnTools(t *testing.T) {
	b := New("x")
	defer b.Close()
	echo := func(who string) Tool {
		return fakeTool{who, func(_ context.Context, args string) (string, error) { return who + " got " + args, nil }}
	}
	one, two := grant(t, b, echo("one")), grant(t, b, echo("two"))
	defer one.Begin(context.Background())()
	defer two.Begin(context.Background())()
	c1, c2 := dial(t, one, ""), dial(t, two, "")
	if list, _ := c1.ask("tools/list", "{}"); !strings.Contains(list, `"does one"`) || strings.Contains(list, "two") {
		t.Fatalf("tools of one: %s", list)
	}
	if got := c1.call("one"); !strings.Contains(got, `one got {\"a\":1}`) {
		t.Fatalf("one: %s", got)
	}
	if got := c2.call("two"); !strings.Contains(got, "two got") {
		t.Fatalf("two: %s", got)
	}
	if got := c1.call("two"); strings.Contains(got, "two got") {
		t.Fatalf("one reached the tool of two: %s", got)
	}
}

func TestCallsNeedAValidTokenAndARunningTurn(t *testing.T) {
	b := New("x")
	defer b.Close()
	calls := 0
	g := grant(t, b, fakeTool{"tool", func(context.Context, string) (string, error) {
		calls++
		return "ran", nil
	}})
	if line, err := dial(t, g, strings.Repeat("0", 64)).ask("tools/list", "{}"); err == nil {
		t.Fatalf("a wrong token was answered: %s", line)
	}
	if line, err := dial(t, g, strings.Repeat("0", 5000)).ask("tools/list", "{}"); err == nil {
		t.Fatalf("an endless token was answered: %s", line)
	}
	c := dial(t, g, "")
	if got := c.call("tool"); !strings.Contains(got, "no SoloQueue turn is running") {
		t.Fatalf("before the turn: %s", got)
	}
	end := g.Begin(context.Background())
	if got := c.call("tool"); !strings.Contains(got, "ran") {
		t.Fatalf("during the turn: %s", got)
	}
	end()
	if got := c.call("tool"); !strings.Contains(got, "no SoloQueue turn is running") || calls != 1 {
		t.Fatalf("after the turn: %s (%d calls)", got, calls)
	}
	defer g.Begin(context.Background())()
	g.Revoke()
	if line, err := c.ask("tools/list", "{}"); err == nil {
		t.Fatalf("a revoked connection was answered: %s", line)
	}
	if line, err := dial(t, g, "").ask("tools/list", "{}"); err == nil {
		t.Fatalf("a revoked token was accepted: %s", line)
	}
}

func TestCallsEndWithTheTurnAndFailuresAreReported(t *testing.T) {
	b := New("x")
	defer b.Close()
	type key struct{}
	started := make(chan struct{})
	g := grant(t, b,
		fakeTool{"wait", func(ctx context.Context, _ string) (string, error) {
			close(started)
			<-ctx.Done()
			return "", errors.New("stopped with " + ctx.Value(key{}).(string))
		}},
		fakeTool{"panic", func(context.Context, string) (string, error) { panic("boom") }})
	end := g.Begin(context.WithValue(context.Background(), key{}, "turn values"))
	c := dial(t, g, "")
	if got := c.call("panic"); !strings.Contains(got, `"isError":true`) || !strings.Contains(got, "boom") {
		t.Fatalf("panic: %s", got)
	}
	go func() {
		<-started
		end()
	}()
	if got := c.call("wait"); !strings.Contains(got, "stopped with turn values") {
		t.Fatalf("wait: %s", got)
	}
}
