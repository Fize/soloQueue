package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// newTestHTTPServer serves one echo tool over streamable HTTP and records request headers.
func newTestHTTPServer(t *testing.T) (*httptest.Server, func() map[string]string) {
	t.Helper()

	srv := server.NewMCPServer("test", "1.0.0")
	srv.AddTool(mcp.NewTool("echo", mcp.WithDescription("echoes"), mcp.WithString("text", mcp.Required())),
		func(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return mcp.NewToolResultText("echo:" + req.GetString("text", "")), nil
		})

	streamable := server.NewStreamableHTTPServer(srv)

	var mu sync.Mutex
	var seen map[string]string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = map[string]string{"Authorization": r.Header.Get("Authorization")}
		mu.Unlock()
		streamable.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	return ts, func() map[string]string {
		mu.Lock()
		defer mu.Unlock()
		return seen
	}
}

func TestClient_ConnectHTTPTransport(t *testing.T) {
	ts, headers := newTestHTTPServer(t)
	cfg := ServerConfig{
		Name:    "remote",
		URL:     ts.URL + "/mcp",
		Headers: map[string]string{"Authorization": "Bearer secret"},
		Enabled: true,
	}

	client := NewClientWithExecutor(cfg, nil, t.TempDir(), nil)
	if err := client.Connect(context.Background()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = client.Disconnect() }()

	tools := client.ListTools()
	if len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("expected echo tool, got %+v", tools)
	}
	if got := headers()["Authorization"]; got != "Bearer secret" {
		t.Errorf("server saw Authorization=%q", got)
	}

	out, err := client.CallTool(context.Background(), "echo", map[string]any{"text": "hi"})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if out != "echo:hi" {
		t.Errorf("unexpected tool output %q", out)
	}
}

func TestClient_ConnectRejectsSSE(t *testing.T) {
	cfg := ServerConfig{Name: "old", Command: "echo", Transport: "sse", Enabled: true}
	client := NewClientWithExecutor(cfg, nil, t.TempDir(), nil)
	if err := client.Connect(context.Background()); err == nil {
		_ = client.Disconnect()
		t.Fatal("expected SSE config to be rejected")
	}
}

func TestNewTransportSelectsKind(t *testing.T) {
	stdio, err := newTransport(ServerConfig{Name: "local", Command: "echo"}, nil, t.TempDir())
	if err != nil {
		t.Fatalf("stdio transport: %v", err)
	}
	if _, ok := stdio.(*stdioProcessTransport); !ok {
		t.Errorf("expected stdio transport, got %T", stdio)
	}

	httpTransport, err := newTransport(ServerConfig{Name: "remote", URL: "http://127.0.0.1:1/mcp"}, nil, "")
	if err != nil {
		t.Fatalf("http transport: %v", err)
	}
	if _, ok := httpTransport.(*transport.StreamableHTTP); !ok {
		t.Errorf("expected streamable HTTP transport, got %T", httpTransport)
	}
}

func TestExtractTextContentOmitsBinary(t *testing.T) {
	result := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.TextContent{Type: "text", Text: "caption"},
		mcp.ImageContent{Type: "image", Data: "AAAA", MIMEType: "image/png"},
	}}

	got, err := extractTextContent(result)
	if err != nil {
		t.Fatal(err)
	}
	want := "caption\n[image content omitted: image/png, 4 base64 bytes]"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
