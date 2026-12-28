package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
)

type stubNamedTool struct{ name string }

func (t stubNamedTool) Name() string                                  { return t.name }
func (stubNamedTool) Description() string                             { return "stub" }
func (stubNamedTool) Parameters() json.RawMessage                     { return nil }
func (stubNamedTool) Execute(context.Context, string) (string, error) { return "", nil }

func TestReplaceToolPrefix(t *testing.T) {
	a := NewAgent(Definition{ID: "a"}, &agenttest.FakeLLM{}, nil,
		WithTools(
			stubNamedTool{name: "mcp__remote__old"},
			stubNamedTool{name: "mcp__other__keep"},
			stubNamedTool{name: "Read"},
		))
	a.SetMCPServers([]MCPServer{{Name: "remote"}})
	if got := a.MCPServers(); len(got) != 1 || got[0].Name != "remote" {
		t.Fatalf("MCPServers = %v", got)
	}

	a.ReplaceToolPrefix("mcp__remote__", []tools.Tool{stubNamedTool{name: "mcp__remote__new"}})

	if a.HasTool("mcp__remote__old") {
		t.Error("old MCP tool survived the refresh")
	}
	if !a.HasTool("mcp__remote__new") {
		t.Error("new MCP tool was not registered")
	}
	if !a.HasTool("mcp__other__keep") || !a.HasTool("Read") {
		t.Error("refresh touched tools outside the prefix")
	}
}
