package mcpbridge

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

// Subcommand is the hidden SoloQueue command a harness starts as its MCP
// server.
const Subcommand = "__internal_harness_mcp"

// envName carries "address token" to the relay. It is an environment variable
// rather than an argument because other users can read command lines.
const envName = "SOLOQUEUE_HARNESS_MCP"

// RelayMain connects the MCP client on stdin/stdout to the SoloQueue process
// that started the harness. It returns the exit code.
func RelayMain() int {
	addr, token, ok := strings.Cut(os.Getenv(envName), " ")
	if !ok {
		fmt.Fprintln(os.Stderr, "this command is started by SoloQueue")
		return 2
	}
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "SoloQueue is not reachable:", err)
		return 1
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, token+"\n"); err != nil {
		fmt.Fprintln(os.Stderr, "SoloQueue is not reachable:", err)
		return 1
	}
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		// Answers to requests already sent may still arrive.
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	_, _ = io.Copy(os.Stdout, conn)
	return 0
}
