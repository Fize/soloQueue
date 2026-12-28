package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	mcpc "github.com/xiaobaitu/soloqueue/internal/agenttools/mcp"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
)

type stubRefreshTool struct{ name string }

func (t stubRefreshTool) Name() string                                  { return t.name }
func (stubRefreshTool) Description() string                             { return "stub" }
func (stubRefreshTool) Parameters() json.RawMessage                     { return nil }
func (stubRefreshTool) Execute(context.Context, string) (string, error) { return "", nil }

func TestRefreshLiveMCPToolsSwapsLiveAgentTools(t *testing.T) {
	srv := server.NewMCPServer("test", "1.0.0")
	srv.AddTool(mcp.NewTool("echo"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("hi"), nil
	})
	streamable := server.NewStreamableHTTPServer(srv)
	ts := httptest.NewServer(http.HandlerFunc(streamable.ServeHTTP))
	t.Cleanup(ts.Close)

	path := filepath.Join(t.TempDir(), "mcp.json")
	cfg := `{"mcpServers":{"remote":{"url":"` + ts.URL + `/mcp","enabled":true}}}`
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := mcpc.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	rt := &Stack{
		AgentRegistry: agent.NewRegistry(nil),
		MCPManager:    mcpc.NewManager(loader, nil),
	}
	a := agent.NewAgent(agent.Definition{ID: "l1"}, &agenttest.FakeLLM{}, nil,
		agent.WithTools(stubRefreshTool{name: "mcp__remote__stale"}))
	a.SetMCPServers([]agent.MCPServer{{Name: "remote"}})
	if err := rt.AgentRegistry.Register(a); err != nil {
		t.Fatal(err)
	}

	refreshLiveMCPTools(rt)

	if a.HasTool("mcp__remote__stale") {
		t.Error("stale tool survived the refresh")
	}
	if !a.HasTool("mcp__remote__echo") {
		t.Error("refreshed tool was not registered")
	}
}

var _ tools.Tool = stubRefreshTool{}

func newRefreshStack(t *testing.T, cfgJSON string) *Stack {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := mcpc.NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	return &Stack{AgentRegistry: agent.NewRegistry(nil), MCPManager: mcpc.NewManager(loader, nil)}
}

func TestRefreshLiveMCPToolsDropsRemovedServer(t *testing.T) {
	rt := newRefreshStack(t, `{"mcpServers":{}}`)
	a := agent.NewAgent(agent.Definition{ID: "l1"}, &agenttest.FakeLLM{}, nil,
		agent.WithTools(stubRefreshTool{name: "mcp__remote__stale"}))
	a.SetMCPServers([]agent.MCPServer{{Name: "remote"}})
	if err := rt.AgentRegistry.Register(a); err != nil {
		t.Fatal(err)
	}

	refreshLiveMCPTools(rt)

	if a.HasTool("mcp__remote__stale") {
		t.Error("tools of a removed server survived the refresh")
	}
}

func TestRefreshLiveMCPToolsKeepsUnreachableServer(t *testing.T) {
	rt := newRefreshStack(t, `{"mcpServers":{"remote":{"url":"http://127.0.0.1:9/mcp","enabled":true}}}`)
	a := agent.NewAgent(agent.Definition{ID: "l1"}, &agenttest.FakeLLM{}, nil,
		agent.WithTools(stubRefreshTool{name: "mcp__remote__stale"}))
	a.SetMCPServers([]agent.MCPServer{{Name: "remote"}})
	if err := rt.AgentRegistry.Register(a); err != nil {
		t.Fatal(err)
	}

	refreshLiveMCPTools(rt)

	if !a.HasTool("mcp__remote__stale") {
		t.Error("a configured but unreachable server lost its tools")
	}
}
