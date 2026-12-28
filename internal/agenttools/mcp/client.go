package mcp

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
)

// Client manages a single MCP server connection.
type Client struct {
	cfg      ServerConfig
	client   *mcpclient.Client
	tools    []mcp.Tool
	mu       sync.Mutex
	log      *logger.Logger
	executor *tools.Executor
	workDir  string
}

// NewClient creates a new Client for the given server config.
func NewClient(cfg ServerConfig, log *logger.Logger) *Client {
	return NewClientWithExecutor(cfg, tools.NewExecutor(), "", log)
}

// NewClientWithExecutor creates a protocol-compatible MCP client using the shared process launcher.
func NewClientWithExecutor(cfg ServerConfig, executor *tools.Executor, workDir string, log *logger.Logger) *Client {
	if executor == nil {
		executor = tools.NewExecutor()
	}
	return &Client{cfg: cfg, log: log, executor: executor, workDir: workDir}
}

// Connect starts the MCP server subprocess, initializes the session,
// and enumerates available tools.
func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.client != nil {
		return nil // already connected
	}

	t, err := newTransport(c.cfg, c.executor, c.workDir)
	if err != nil {
		return err
	}

	if err := t.Start(ctx); err != nil {
		return fmt.Errorf("start transport for %q: %w", c.cfg.Name, err)
	}

	client := mcpclient.NewClient(t)

	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{
		Name:    "soloqueue",
		Version: "1.0.0",
	}
	initReq.Params.Capabilities = mcp.ClientCapabilities{}

	initCtx, cancelInit := context.WithTimeout(ctx, initializeTimeout)
	defer cancelInit()
	if _, err := client.Initialize(initCtx, initReq); err != nil {
		client.Close()
		return fmt.Errorf("initialize %q: %w", c.cfg.Name, err)
	}

	mcpTools, err := listTools(ctx, client)
	if err != nil {
		client.Close()
		return fmt.Errorf("list tools for %q: %w", c.cfg.Name, err)
	}

	c.client = client
	c.tools = mcpTools

	if c.log != nil {
		c.log.Info(logger.CatMCP, "MCP server connected",
			"server", c.cfg.Name,
			"endpoint", c.cfg.endpoint(),
			"tools", len(c.tools),
		)
	}

	return nil
}

const (
	initializeTimeout = 60 * time.Second
	rpcTimeout        = 30 * time.Second
)

// listTools collects every page; a single ListTools call returns the first page only.
func listTools(ctx context.Context, client *mcpclient.Client) ([]mcp.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	collected := []mcp.Tool{}
	for tool, err := range client.IterTools(ctx, mcp.ListToolsRequest{}) {
		if err != nil {
			return nil, err
		}
		collected = append(collected, tool)
	}
	return collected, nil
}

// Disconnect closes the MCP client and terminates the subprocess.
func (c *Client) Disconnect() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.client == nil {
		return nil
	}

	err := c.client.Close()
	c.client = nil
	c.tools = nil

	if c.log != nil {
		c.log.Info(logger.CatMCP, "MCP server disconnected", "server", c.cfg.Name)
	}

	return err
}

// ListTools returns cached tool definitions.
func (c *Client) ListTools() []mcp.Tool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tools
}

// CallTool invokes a tool on the MCP server.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()

	c.mu.Lock()
	client := c.client
	c.mu.Unlock()

	if client == nil {
		return "", fmt.Errorf("MCP server %q not connected", c.cfg.Name)
	}

	req := mcp.CallToolRequest{}
	req.Params.Name = name
	req.Params.Arguments = args

	result, err := client.CallTool(ctx, req)
	if err != nil {
		// Attempt reconnect once on failure
		if c.log != nil {
			c.log.Warn(logger.CatMCP, "MCP tool call failed, attempting reconnect",
				"server", c.cfg.Name, "tool", name, "err", err.Error(),
			)
		}
		if reconnectErr := c.reconnect(ctx); reconnectErr != nil {
			return "", fmt.Errorf("call tool %q on %q: %w (reconnect also failed: %v)", name, c.cfg.Name, err, reconnectErr)
		}

		c.mu.Lock()
		client = c.client
		c.mu.Unlock()
		if client == nil {
			return "", fmt.Errorf("call tool %q on %q: server not reconnected", name, c.cfg.Name)
		}

		result, err = client.CallTool(ctx, req)
		if err != nil {
			return "", fmt.Errorf("call tool %q on %q after reconnect: %w", name, c.cfg.Name, err)
		}
	}

	content, err := extractTextContent(result)
	if err != nil {
		return "", fmt.Errorf("extract content from %q on %q: %w", name, c.cfg.Name, err)
	}

	if result.IsError {
		return "", fmt.Errorf("MCP tool %q on %q returned error: %s", name, c.cfg.Name, content)
	}

	return content, nil
}

func (c *Client) reconnect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.client != nil {
		_ = c.client.Close()
		c.client = nil
		c.tools = nil
	}

	t, err := newTransport(c.cfg, c.executor, c.workDir)
	if err != nil {
		return err
	}

	if err := t.Start(ctx); err != nil {
		return fmt.Errorf("restart transport: %w", err)
	}

	client := mcpclient.NewClient(t)

	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{
		Name:    "soloqueue",
		Version: "1.0.0",
	}
	initReq.Params.Capabilities = mcp.ClientCapabilities{}

	initCtx, cancelInit := context.WithTimeout(ctx, initializeTimeout)
	defer cancelInit()
	if _, err := client.Initialize(initCtx, initReq); err != nil {
		client.Close()
		return fmt.Errorf("reinitialize: %w", err)
	}

	mcpTools, err := listTools(ctx, client)
	if err != nil {
		client.Close()
		return fmt.Errorf("relist tools: %w", err)
	}

	c.client = client
	c.tools = mcpTools

	if c.log != nil {
		c.log.Info(logger.CatMCP, "MCP server reconnected",
			"server", c.cfg.Name,
			"tools", len(c.tools),
		)
	}

	return nil
}

// IsConnected returns whether the client is currently connected.
func (c *Client) IsConnected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.client != nil
}

func extractTextContent(result *mcp.CallToolResult) (string, error) {
	if result == nil {
		return "", nil
	}

	var texts []string
	for _, content := range result.Content {
		if tc, ok := content.(mcp.TextContent); ok {
			texts = append(texts, tc.Text)
		} else {
			texts = append(texts, summarizeNonText(content))
		}
	}

	return strings.Join(texts, "\n"), nil
}

// summarizeNonText keeps base64 payloads out of the model's context.
func summarizeNonText(content mcp.Content) string {
	switch c := content.(type) {
	case mcp.ImageContent:
		return fmt.Sprintf("[image content omitted: %s, %d base64 bytes]", c.MIMEType, len(c.Data))
	case mcp.AudioContent:
		return fmt.Sprintf("[audio content omitted: %s, %d base64 bytes]", c.MIMEType, len(c.Data))
	case mcp.EmbeddedResource:
		return "[embedded resource omitted]"
	default:
		return fmt.Sprintf("[%T content omitted]", content)
	}
}
