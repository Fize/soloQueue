package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Servers == nil {
		t.Error("DefaultConfig().Servers is nil")
	}
}

func TestLoader_LoadCreatesDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	l, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}

	if err := l.Load(); err != nil {
		t.Fatal(err)
	}

	cfg := l.Get()
	if cfg.Servers == nil {
		t.Error("Servers should not be nil after Load")
	}

	// Verify the file was created on disk.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk Config
	if err := json.Unmarshal(data, &onDisk); err != nil {
		t.Fatal(err)
	}
}

func TestLoader_LoadExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")

	input := Config{Servers: []ServerConfig{
		{Name: "test", Command: "echo", Args: []string{"hello"}, Transport: "stdio", Enabled: true},
	}}
	data, _ := json.MarshalIndent(input, "", "  ")
	os.WriteFile(path, data, 0o644)

	l, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}

	cfg := l.Get()
	if len(cfg.Servers) != 1 {
		t.Fatalf("expected 1 server, got %d", len(cfg.Servers))
	}
	s := cfg.Servers[0]
	if s.Name != "test" || s.Command != "echo" {
		t.Errorf("unexpected server config: %+v", s)
	}
}

func TestLoader_Set(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	l, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Load()

	if err := l.Set(func(c *Config) {
		c.Servers = append(c.Servers, ServerConfig{Name: "added", Command: "cmd", Transport: "stdio", Enabled: true})
	}); err != nil {
		t.Fatal(err)
	}

	cfg := l.Get()
	if len(cfg.Servers) != 1 || cfg.Servers[0].Name != "added" {
		t.Errorf("unexpected config after Set: %+v", cfg)
	}
}

func TestConfig_UnmarshalMCPServers(t *testing.T) {
	data := []byte(`{
  "mcpServers": {
    "playwright": {
      "command": "npx",
      "args": ["@playwright/mcp@latest"]
    },
    "github": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-github"],
      "env": {"GITHUB_TOKEN": "abc123"},
      "enabled": false
    }
  }
}`)

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}

	if len(cfg.Servers) != 2 {
		t.Fatalf("expected 2 servers, got %d", len(cfg.Servers))
	}

	// Servers are sorted by name after unmarshal.
	s0 := cfg.Servers[0]
	if s0.Name != "github" || s0.Enabled != false {
		t.Errorf("unexpected server 0: %+v", s0)
	}
	if s0.Env["GITHUB_TOKEN"] != "abc123" {
		t.Errorf("unexpected env: %v", s0.Env)
	}

	s1 := cfg.Servers[1]
	if s1.Name != "playwright" || s1.Command != "npx" || s1.Enabled != true {
		t.Errorf("unexpected server 1: %+v", s1)
	}
	if s1.Transport != "stdio" {
		t.Errorf("expected default transport stdio, got %q", s1.Transport)
	}
}

func TestConfig_UnmarshalServers(t *testing.T) {
	data := []byte(`{
  "servers": [
    {"name": "legacy", "command": "echo", "args": ["hi"], "transport": "sse", "enabled": false}
  ]
}`)

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}

	if len(cfg.Servers) != 1 || cfg.Servers[0].Name != "legacy" || cfg.Servers[0].Transport != "sse" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestConfig_MarshalMCPServers(t *testing.T) {
	cfg := Config{
		Servers: []ServerConfig{
			{Name: "test", Command: "echo", Args: []string{"hello"}, Transport: "stdio", Enabled: true},
		},
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	// Parse back to verify mcpServers key.
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}

	mcpServers, ok := raw["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("expected top-level 'mcpServers' key, got %s", data)
	}

	srv, ok := mcpServers["test"].(map[string]any)
	if !ok {
		t.Fatalf("expected 'test' key in mcpServers, got %v", mcpServers)
	}
	if srv["command"] != "echo" {
		t.Errorf("expected command 'echo', got %v", srv["command"])
	}

	// Verify round-trip via unmarshal.
	var parsed Config
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Servers) != 1 || parsed.Servers[0].Name != "test" {
		t.Errorf("round-trip failed: %+v", parsed)
	}
}

func TestConfig_UnmarshalHTTPServer(t *testing.T) {
	data := []byte(`{
  "mcpServers": {
    "cls": {
      "url": "http://10.0.0.8:8000/mcp",
      "headers": {"Authorization": "Bearer abc"},
      "type": "http"
    },
    "typed": {
      "url": "https://example.com/mcp",
      "enabled": false
    }
  }
}`)

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Servers) != 2 {
		t.Fatalf("expected 2 servers, got %d", len(cfg.Servers))
	}

	cls := cfg.Servers[0]
	if cls.URL != "http://10.0.0.8:8000/mcp" || cls.Headers["Authorization"] != "Bearer abc" || cls.Transport != "http" {
		t.Errorf("unexpected cls server: %+v", cls)
	}
	if cls.Command != "" {
		t.Errorf("expected empty command, got %q", cls.Command)
	}
	if typed := cfg.Servers[1]; typed.Transport != "" || typed.Enabled {
		t.Errorf("url entry should not gain a stdio transport: %+v", typed)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("valid HTTP servers rejected: %v", err)
	}
}

func TestConfig_MarshalKeepsHTTPAndStdioApart(t *testing.T) {
	cfg := Config{Servers: []ServerConfig{
		{Name: "local", Command: "npx", Args: []string{"-y", "x"}, Transport: "stdio", Enabled: true},
		{Name: "remote", URL: "http://127.0.0.1:8000/mcp", Headers: map[string]string{"X-Key": "v"}, Enabled: true},
	}}

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}

	var raw struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw.MCPServers["local"]["url"]; ok {
		t.Errorf("stdio entry gained a url: %s", data)
	}
	if _, ok := raw.MCPServers["remote"]["command"]; ok {
		t.Errorf("http entry gained a command: %s", data)
	}
	if raw.MCPServers["remote"]["headers"].(map[string]any)["X-Key"] != "v" {
		t.Errorf("headers not round-tripped: %s", data)
	}
}

func TestConfig_TransportKindErrors(t *testing.T) {
	cases := []struct {
		name string
		srv  ServerConfig
	}{
		{"sse deprecated", ServerConfig{Name: "a", Command: "echo", Transport: "sse"}},
		{"sse with url", ServerConfig{Name: "a", URL: "http://x/mcp", Transport: "sse"}},
		{"command and url", ServerConfig{Name: "a", Command: "echo", URL: "http://x/mcp"}},
		{"neither", ServerConfig{Name: "a"}},
		{"http without url", ServerConfig{Name: "a", Command: "echo", Transport: "http"}},
		{"stdio with url", ServerConfig{Name: "a", URL: "http://x/mcp", Transport: "stdio"}},
		{"bad scheme", ServerConfig{Name: "a", URL: "ftp://x/mcp"}},
		{"unknown transport", ServerConfig{Name: "a", Command: "echo", Transport: "grpc"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.srv.transportKind(); err == nil {
				t.Fatal("expected error")
			}
			if err := (Config{Servers: []ServerConfig{tc.srv}}).Validate(); err == nil {
				t.Fatal("expected Validate error")
			}
		})
	}
}

func TestConfig_TransportKindResolves(t *testing.T) {
	cases := []struct {
		name string
		srv  ServerConfig
		want string
	}{
		{"command", ServerConfig{Name: "a", Command: "echo"}, "stdio"},
		{"explicit stdio", ServerConfig{Name: "a", Command: "echo", Transport: "stdio"}, "stdio"},
		{"url", ServerConfig{Name: "a", URL: "http://x/mcp"}, "http"},
		{"explicit http", ServerConfig{Name: "a", URL: "http://x/mcp", Transport: "http"}, "http"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.srv.transportKind()
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLoader_SaveUsesPrivateMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows FileMode does not report Unix owner-only permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "mcp.json")
	l, err := NewLoader(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Load(); err != nil {
		t.Fatal(err)
	}
	if err := l.Set(func(c *Config) {
		c.Servers = []ServerConfig{{Name: "remote", URL: "http://x/mcp", Headers: map[string]string{"Authorization": "Bearer t"}, Enabled: true}}
	}); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("expected 0600, got %o", perm)
	}
}
