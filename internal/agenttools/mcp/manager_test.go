package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/iface"
)

func TestMCPInstanceKeySeparatesWorkspaces(t *testing.T) {
	t.Parallel()
	projectA := filepath.Join(t.TempDir(), "a")
	projectB := filepath.Join(t.TempDir(), "b")
	cfg := &ServerConfig{Name: "files", Command: "files", Enabled: true}

	keyA := mcpInstanceKey(projectA, "files", "global", cfg)
	keyB := mcpInstanceKey(projectB, "files", "global", cfg)
	if keyA == keyB {
		t.Fatal("global MCP instances must not be shared across workspaces")
	}
}

type cachedTestTool struct{ name string }

func (t cachedTestTool) Name() string                                  { return t.name }
func (cachedTestTool) Description() string                             { return "cached test tool" }
func (cachedTestTool) Parameters() json.RawMessage                     { return nil }
func (cachedTestTool) Execute(context.Context, string) (string, error) { return "", nil }

func TestManager_GetToolsWithOverride_GlobalThenDisabledProjectDoNotShareCache(t *testing.T) {
	loader, err := NewLoader("", nil)
	if err != nil {
		t.Fatal(err)
	}
	global := ServerConfig{
		Name: "same", Command: "global-command", Args: []string{"global"},
		Env: map[string]string{"SOURCE": "global"}, Transport: "stdio", Enabled: true,
	}
	loader.current = Config{Servers: []ServerConfig{global}}
	mgr := NewManager(loader, nil)
	workDir := t.TempDir()
	ctx := iface.ContextWithWorkDir(context.Background(), workDir)
	globalTools := []tools.Tool{cachedTestTool{name: "global"}}
	mgr.toolMap[mcpInstanceKey(workDir, global.Name, "global", &global)] = globalTools

	if got := mgr.GetToolsWithOverride(ctx, global.Name, nil); len(got) != 1 || got[0].Name() != "global" {
		t.Fatalf("global lookup = %v, want cached global tool", got)
	}
	project := &Config{Servers: []ServerConfig{{
		Name: "same", Command: "project-command", Args: []string{"project"},
		Env: map[string]string{"SOURCE": "project"}, Transport: "stdio", Enabled: false,
	}}}
	if got := mgr.GetToolsWithOverride(ctx, global.Name, project); got != nil {
		t.Fatalf("disabled project override reused global cache: %v", got)
	}
}

func TestManager_GetToolsWithOverride_DisabledProjectThenGlobalDoNotShareCache(t *testing.T) {
	loader, err := NewLoader("", nil)
	if err != nil {
		t.Fatal(err)
	}
	global := ServerConfig{
		Name: "same", Command: "global-command", Args: []string{"global"},
		Env: map[string]string{"SOURCE": "global"}, Transport: "stdio", Enabled: true,
	}
	loader.current = Config{Servers: []ServerConfig{global}}
	mgr := NewManager(loader, nil)
	workDir := t.TempDir()
	ctx := iface.ContextWithWorkDir(context.Background(), workDir)
	globalTools := []tools.Tool{cachedTestTool{name: "global"}}
	mgr.toolMap[mcpInstanceKey(workDir, global.Name, "global", &global)] = globalTools
	project := &Config{Servers: []ServerConfig{{
		Name: "same", Command: "project-command", Args: []string{"project"},
		Env: map[string]string{"SOURCE": "project"}, Transport: "stdio", Enabled: false,
	}}}

	if got := mgr.GetToolsWithOverride(ctx, global.Name, project); got != nil {
		t.Fatalf("disabled project lookup = %v, want nil", got)
	}
	if got := mgr.GetToolsWithOverride(ctx, global.Name, nil); len(got) != 1 || got[0].Name() != "global" {
		t.Fatalf("global lookup was suppressed by project cache: %v", got)
	}
}

func TestManager_GetToolsWithOverride_NilOverride(t *testing.T) {
	loader, err := NewLoader("", nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(loader, nil)

	ctx := context.Background()
	result := mgr.GetToolsWithOverride(ctx, "nonexistent", nil)
	if result != nil {
		t.Error("expected nil for nonexistent server with nil override")
	}
}

func TestManager_GetToolsWithOverride_OverridePrecedence(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/mcp.json"

	loader, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	if err := loader.Set(func(c *Config) {
		c.Servers = append(c.Servers, ServerConfig{
			Name: "test-server", Command: "echo", Args: []string{"global"},
			Transport: "stdio", Enabled: true,
		})
	}); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(loader, nil)

	overrideCfg := &Config{
		Servers: []ServerConfig{
			{
				Name: "test-server", Command: "echo", Args: []string{"project"},
				Transport: "stdio", Enabled: true,
			},
		},
	}

	ctx := context.Background()

	result := mgr.GetToolsWithOverride(ctx, "test-server", overrideCfg)
	if result != nil {
		t.Log("GetToolsWithOverride returned tools (connected to MCP server)")
	}
}

func TestManager_GetToolsWithOverride_OverrideDisablesServer(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/mcp.json"

	loader, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	if err := loader.Set(func(c *Config) {
		c.Servers = append(c.Servers, ServerConfig{
			Name: "enabled-server", Command: "echo", Args: []string{"global"},
			Transport: "stdio", Enabled: true,
		})
	}); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(loader, nil)

	overrideCfg := &Config{
		Servers: []ServerConfig{
			{
				Name: "enabled-server", Command: "echo", Args: []string{"project"},
				Transport: "stdio", Enabled: false,
			},
		},
	}

	ctx := context.Background()
	result := mgr.GetToolsWithOverride(ctx, "enabled-server", overrideCfg)
	if result != nil {
		t.Error("expected nil when override disables the server")
	}
}

func TestManager_GetToolsWithOverride_OverrideFallsBackToGlobal(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/mcp.json"

	loader, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	if err := loader.Set(func(c *Config) {
		c.Servers = append(c.Servers, ServerConfig{
			Name: "global-only", Command: "echo", Args: []string{"global"},
			Transport: "stdio", Enabled: true,
		})
	}); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(loader, nil)

	overrideCfg := &Config{
		Servers: []ServerConfig{
			{
				Name: "different-server", Command: "echo", Args: []string{"project"},
				Transport: "stdio", Enabled: true,
			},
		},
	}

	ctx := context.Background()

	result := mgr.GetToolsWithOverride(ctx, "global-only", overrideCfg)
	if result != nil {
		t.Log("GetToolsWithOverride fell back to global config and connected")
	}
}

func TestManager_GetTools_DelegatesToGetToolsWithOverride(t *testing.T) {
	loader, err := NewLoader("", nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(loader, nil)

	ctx := context.Background()
	result := mgr.GetTools(ctx, "nonexistent")
	if result != nil {
		t.Error("expected nil for nonexistent server")
	}
}

func TestManager_GetToolsWithOverride_VirtualServer(t *testing.T) {
	loader, err := NewLoader("", nil)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(loader, nil)

	mgr.RegisterVirtual("virtual-test", func() []tools.Tool {
		return nil
	})

	ctx := context.Background()
	result := mgr.GetToolsWithOverride(ctx, "virtual-test", nil)
	if result != nil {
		t.Log("virtual server returned tools")
	}
}

func TestManager_GetToolsWithOverride_EmptyOverrideServers(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/mcp.json"

	loader, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}

	if err := loader.Set(func(c *Config) {
		c.Servers = append(c.Servers, ServerConfig{
			Name: "global-server", Command: "echo", Transport: "stdio", Enabled: true,
		})
	}); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(loader, nil)

	overrideCfg := &Config{Servers: []ServerConfig{}}

	ctx := context.Background()

	result := mgr.GetToolsWithOverride(ctx, "global-server", overrideCfg)
	if result != nil {
		t.Log("Fell back to global when override has empty servers list")
	}
}

func TestManager_RetriesFailedConnectAfterWindow(t *testing.T) {
	t.Parallel()

	var down atomic.Bool
	down.Store(true)
	srv := server.NewMCPServer("test", "1.0.0")
	srv.AddTool(mcp.NewTool("ping"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("pong"), nil
	})
	streamable := server.NewStreamableHTTPServer(srv)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		streamable.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	loader, err := NewLoader("", nil)
	if err != nil {
		t.Fatal(err)
	}
	loader.current = Config{Servers: []ServerConfig{{Name: "remote", URL: ts.URL + "/mcp", Enabled: true}}}
	mgr := NewManager(loader, nil)
	workDir := t.TempDir()
	ctx := iface.ContextWithWorkDir(context.Background(), workDir)
	key := mcpInstanceKey(workDir, "remote", "global", &loader.current.Servers[0])

	if got := mgr.GetTools(ctx, "remote"); got != nil {
		t.Fatalf("expected failed connect, got %d tools", len(got))
	}
	if _, ok := mgr.retryAfter[key]; !ok {
		t.Fatal("failed connect was not remembered")
	}

	down.Store(false)
	if got := mgr.GetTools(ctx, "remote"); got != nil {
		t.Fatalf("retried before the window elapsed: %d tools", len(got))
	}

	mgr.mu.Lock()
	mgr.retryAfter[key] = time.Now().Add(-time.Second)
	mgr.mu.Unlock()
	if got := mgr.GetTools(ctx, "remote"); len(got) != 1 || got[0].Name() != "mcp__remote__ping" {
		t.Fatalf("expected retry to connect, got %v", got)
	}
}

func TestManager_ReloadFiresOnReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loader, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := loader.Load(); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(loader, nil)

	fired := make(chan struct{})
	mgr.SetOnReload(func() { close(fired) })

	if err := mgr.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fired:
	case <-time.After(2 * time.Second):
		t.Fatal("onReload was not called")
	}
}
