package mcp

import (
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
)

// newTransport builds the wire transport for a server: a stdio subprocess or streamable HTTP.
func newTransport(cfg ServerConfig, executor *tools.Executor, workDir string) (transport.Interface, error) {
	kind, err := cfg.transportKind()
	if err != nil {
		return nil, err
	}
	if kind == "http" {
		return transport.NewStreamableHTTP(cfg.URL, transport.WithHTTPHeaders(cfg.Headers))
	}
	return newStdioProcessTransport(executor, tools.ProcessSpec{
		Command:          cfg.Command,
		Args:             cfg.Args,
		Env:              cfg.Env,
		WorkingDirectory: workDir,
	}), nil
}
