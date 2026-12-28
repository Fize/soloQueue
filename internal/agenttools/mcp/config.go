package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
)

// ServerConfig defines one MCP server in mcp.json. A server with a URL uses
// streamable HTTP; a server with a Command is spawned over stdio.
type ServerConfig struct {
	Name      string            `json:"name"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Transport string            `json:"transport,omitempty"`
	Enabled   bool              `json:"enabled"`
}

// transportKind resolves which wire transport serves this entry.
func (s ServerConfig) transportKind() (string, error) {
	kind := strings.ToLower(strings.TrimSpace(s.Transport))
	switch kind {
	case "sse":
		return "", fmt.Errorf("server %q: SSE transport is deprecated; use a streamable HTTP url", s.Name)
	case "", "stdio", "http":
	default:
		return "", fmt.Errorf("server %q: unknown transport %q", s.Name, s.Transport)
	}
	if s.URL == "" {
		if s.Command == "" {
			return "", fmt.Errorf("server %q: needs a command or a url", s.Name)
		}
		if kind == "http" {
			return "", fmt.Errorf("server %q: transport http needs a url", s.Name)
		}
		return "stdio", nil
	}
	if s.Command != "" {
		return "", fmt.Errorf("server %q: set either command or url, not both", s.Name)
	}
	if kind == "stdio" {
		return "", fmt.Errorf("server %q: transport stdio needs a command", s.Name)
	}
	if !strings.HasPrefix(s.URL, "http://") && !strings.HasPrefix(s.URL, "https://") {
		return "", fmt.Errorf("server %q: url must start with http:// or https://", s.Name)
	}
	return "http", nil
}

// endpoint returns a log-safe identifier: the command, or scheme and host of the url.
func (s ServerConfig) endpoint() string {
	if s.URL == "" {
		return s.Command
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Validate reports every server entry that cannot be resolved to a transport.
func (c Config) Validate() error {
	var errs []error
	for _, s := range c.Servers {
		if s.Name == "" {
			errs = append(errs, errors.New("server with empty name"))
			continue
		}
		if _, err := s.transportKind(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Config is the top-level mcp.json structure.
// Custom JSON marshal/unmarshal supports both the standard mcpServers map format
// (Claude Desktop convention) and the legacy servers array format.
type Config struct {
	Servers []ServerConfig `json:"-"`
}

// serverConfigFromMap is used when decoding the mcpServers map format,
// where "enabled" is optional and defaults to true. "type" is accepted as
// an alias of "transport" because that is what other MCP clients write.
type serverConfigFromMap struct {
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Transport string            `json:"transport,omitempty"`
	Type      string            `json:"type,omitempty"`
	Enabled   *bool             `json:"enabled,omitempty"`
}

func (c *Config) UnmarshalJSON(data []byte) error {
	// Try standard mcpServers map format first.
	var mcpWrapper struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &mcpWrapper); err == nil && len(mcpWrapper.MCPServers) > 0 {
		servers := make([]ServerConfig, 0, len(mcpWrapper.MCPServers))
		for name, raw := range mcpWrapper.MCPServers {
			var wire serverConfigFromMap
			if err := json.Unmarshal(raw, &wire); err != nil {
				return fmt.Errorf("mcpServers.%s: %w", name, err)
			}
			enabled := true
			if wire.Enabled != nil {
				enabled = *wire.Enabled
			}
			transport := wire.Transport
			if transport == "" {
				transport = wire.Type
			}
			if transport == "" && wire.URL == "" {
				transport = "stdio"
			}
			servers = append(servers, ServerConfig{
				Name:      name,
				Command:   wire.Command,
				Args:      wire.Args,
				Env:       wire.Env,
				URL:       wire.URL,
				Headers:   wire.Headers,
				Transport: transport,
				Enabled:   enabled,
			})
		}
		sort.Slice(servers, func(i, j int) bool {
			return servers[i].Name < servers[j].Name
		})
		c.Servers = servers
		return nil
	}

	// Fall back to legacy servers array format.
	var serversWrapper struct {
		Servers []ServerConfig `json:"servers"`
	}
	if err := json.Unmarshal(data, &serversWrapper); err != nil {
		return err
	}
	if serversWrapper.Servers == nil {
		serversWrapper.Servers = []ServerConfig{}
	}
	c.Servers = serversWrapper.Servers
	return nil
}

func (c Config) MarshalJSON() ([]byte, error) {
	mcpServers := make(map[string]serverConfigFromMap, len(c.Servers))
	for _, s := range c.Servers {
		enabled := s.Enabled
		mcpServers[s.Name] = serverConfigFromMap{
			Command:   s.Command,
			Args:      s.Args,
			Env:       s.Env,
			URL:       s.URL,
			Headers:   s.Headers,
			Transport: s.Transport,
			Enabled:   &enabled,
		}
	}
	return json.Marshal(map[string]any{"mcpServers": mcpServers})
}

// DefaultConfig returns an empty config with a non-nil Servers slice.
func DefaultConfig() Config {
	return Config{
		Servers: []ServerConfig{},
	}
}

// ReadConfigFile parses a protocol-compatible MCP definition file without
// creating or modifying it.
func ReadConfigFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	if cfg.Servers == nil {
		cfg.Servers = []ServerConfig{}
	}
	return cfg, nil
}
