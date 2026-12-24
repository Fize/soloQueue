// Command fakeclaude imitates the stream-json mode of Claude Code 2.1.358 for
// tests. The message shapes were captured from the real CLI. A keyword in the
// prompt selects what happens:
//
//	(none)    replies with everything the session has been told so far
//	TOOL      asks for permission, runs a tool, replies
//	HANG      starts a command and waits; an interrupt stops both
//	STUBBORN  like HANG, but ignores interrupts and SIGTERM
//	CRASH     starts a command and exits without a result
//	BG        reports a first result while a background task runs
//	BGFOREVER starts a background task that never ends
//	SUBAGENT  emits a subagent's messages between its own
//	AUTH      fails the way an expired login does
//	CALL t {} calls SoloQueue's MCP tool t with the JSON on the rest of the line;
//	          several CALL lines run in order
//	COMMIT    creates a file in the working directory and commits it first
//	LONG      returns a tool result far larger than one pipe buffer
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
	"github.com/xiaobaitu/soloqueue/internal/infra/process"
)

type obj = map[string]any

var (
	outMu     sync.Mutex
	state     = os.Getenv("FAKE_CLAUDE_STATE")
	sessionID string
	messageNo int
	decisions = make(chan obj, 8)
	interrupt = make(chan struct{}, 8)
	turnMu    sync.Mutex
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == mcpbridge.Subcommand {
		os.Exit(mcpbridge.RelayMain())
	}
	if len(os.Args) > 1 && os.Args[1] == "child" {
		time.Sleep(5 * time.Minute)
		return
	}
	args := strings.Join(os.Args[1:], " ")
	appendFile("starts.log", strings.ReplaceAll(args, "\n", " ")+"\n")
	if os.Getenv("CLAUDECODE") != "" {
		fail("nested session")
	}
	if os.Getenv("FAKE_CLAUDE_OLD") != "" {
		fail("error: unknown option '--include-partial-messages'")
	}
	if id := option("--resume"); id != "" {
		if _, err := os.Stat(sessionFile(id)); err != nil {
			fmt.Fprintln(os.Stderr, "No conversation found with session ID: "+id)
			send(obj{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": id,
				"errors": []string{"No conversation found with session ID: " + id}, "startup_failure_reason": "resume_target_not_found"})
			os.Exit(1)
		}
		sessionID = id
	} else {
		sessionID = fmt.Sprintf("00000000-0000-4000-8000-%012d", time.Now().UnixNano()%1_000_000_000_000)
	}

	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			time.Sleep(20 * time.Millisecond)
			os.Exit(0)
		}
		var msg struct {
			Type      string
			RequestID string `json:"request_id"`
			Request   struct{ Subtype string }
			Response  obj
			Message   struct {
				Content []struct{ Type, Text string }
			}
		}
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "control_request":
			if msg.Request.Subtype == "interrupt" {
				interrupt <- struct{}{}
			}
			send(obj{"type": "control_response", "response": obj{"subtype": "success", "request_id": msg.RequestID, "response": obj{}}})
		case "control_response":
			decisions <- msg.Response
		case "user":
			var text string
			images := 0
			for _, c := range msg.Message.Content {
				if c.Type == "image" {
					images++
				}
				text += c.Text
			}
			go turn(text, images)
		}
	}
}

func turn(text string, images int) {
	turnMu.Lock()
	defer turnMu.Unlock()
	if strings.Contains(text, "AUTH") {
		initialize()
		notice := "Not logged in · Please run /login"
		send(obj{"type": "assistant", "session_id": sessionID, "message": obj{"id": "synthetic", "model": "<synthetic>", "content": []obj{{"type": "text", "text": notice}}}})
		send(obj{"type": "result", "subtype": "success", "is_error": true, "result": notice, "session_id": sessionID})
		return
	}
	appendFile(sessionID+".session", strings.ReplaceAll(text, "\n", " ")+"\n")
	initialize()
	if strings.Contains(text, "COMMIT") {
		commit()
	}
	switch {
	case strings.Contains(text, "CALL "):
		var replies []string
		for _, line := range strings.Split(text, "\n") {
			if rest, ok := strings.CutPrefix(line, "CALL "); ok {
				tool, args, _ := strings.Cut(rest, " ")
				call := toolUse("", "mcp__soloqueue__"+tool)
				reply := callTool(tool, args)
				toolResult(call, reply)
				replies = append(replies, reply)
			}
		}
		say(strings.Join(replies, " | "))
		result()
	case strings.Contains(text, "BGFOREVER"):
		call := toolUse("", "Bash")
		child()
		tasks(1)
		toolResult(call, "running in background")
		say("started")
		result()
		select {}
	case strings.Contains(text, "BG"):
		call := toolUse("", "Bash")
		tasks(1)
		toolResult(call, "running in background")
		say("started")
		result()
		time.Sleep(100 * time.Millisecond)
		tasks(0)
		initialize()
		say("background finished")
		result()
	case strings.Contains(text, "SUBAGENT"):
		call := toolUse("", "Task")
		send(obj{"type": "assistant", "parent_tool_use_id": call, "session_id": sessionID, "message": obj{"id": "sub", "model": "m", "content": []obj{{"type": "text", "text": "inner text"}}}})
		toolResult(call, "report")
		say("done")
		result()
	case strings.Contains(text, "TOOL"):
		call := toolUse("let me look ", "Bash")
		send(obj{"type": "control_request", "request_id": "perm-1", "request": obj{"subtype": "can_use_tool", "tool_name": "Bash", "input": obj{"command": "ls"}}})
		answer, _ := (<-decisions)["response"].(obj)
		toolResult(call, fmt.Sprint("permission ", answer["behavior"]))
		say("tool finished")
		result()
	case strings.Contains(text, "LONG"):
		call := toolUse("", "Read")
		toolResult(call, strings.Repeat("x", 300_000))
		say("read it")
		result()
	case strings.Contains(text, "CRASH"):
		toolUse("about to run ", "Bash")
		child()
		time.Sleep(600 * time.Millisecond) // long enough to be recorded
		os.Exit(3)
	case strings.Contains(text, "STUBBORN"):
		signal.Ignore(syscall.SIGTERM)
		toolUse("", "Bash")
		child()
		select {}
	case strings.Contains(text, "HANG"):
		toolUse("working ", "Bash")
		cmd := child()
		<-interrupt
		_ = process.Kill(cmd)
		_ = cmd.Wait()
		send(obj{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": sessionID})
	default:
		told, _ := os.ReadFile(sessionFile(sessionID))
		reply := "told: " + strings.Join(strings.Split(strings.TrimSpace(string(told)), "\n"), " | ")
		if images > 0 {
			reply += fmt.Sprintf(" (+%d image)", images)
		}
		say(reply)
		result()
	}
}

func commit() {
	if err := os.WriteFile("made.txt", []byte("made"), 0o644); err != nil {
		panic(err)
	}
	for _, args := range [][]string{{"add", "made.txt"}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "work"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			panic(string(out))
		}
	}
}

// callTool starts the MCP server from --mcp-config and calls one tool. The
// reply starts with the names of all offered tools.
func callTool(tool, args string) string {
	var config struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
			Env     map[string]string
		}
	}
	if err := json.Unmarshal([]byte(option("--mcp-config")), &config); err != nil {
		return "no MCP server"
	}
	srv := config.MCPServers["soloqueue"]
	cmd := exec.Command(srv.Command, srv.Args...)
	for name, value := range srv.Env {
		cmd.Env = append(os.Environ(), name+"="+os.ExpandEnv(value))
	}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		return err.Error()
	}
	defer func() { _ = cmd.Wait() }()
	defer stdin.Close()
	replies := bufio.NewReader(stdout)
	ask := func(id int, method string, params any) json.RawMessage {
		data, _ := json.Marshal(obj{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		_, _ = stdin.Write(append(data, '\n'))
		line, err := replies.ReadBytes('\n')
		if err != nil {
			return nil
		}
		var reply struct{ Result json.RawMessage }
		_ = json.Unmarshal(line, &reply)
		return reply.Result
	}
	ask(1, "initialize", obj{"protocolVersion": "2025-06-18", "capabilities": obj{}, "clientInfo": obj{"name": "fake", "version": "1"}})
	_, _ = stdin.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n"))
	var listed struct{ Tools []struct{ Name string } }
	_ = json.Unmarshal(ask(2, "tools/list", obj{}), &listed)
	var names []string
	for _, t := range listed.Tools {
		names = append(names, t.Name)
	}
	var called struct {
		IsError bool
		Content []struct{ Text string }
	}
	_ = json.Unmarshal(ask(3, "tools/call", obj{"name": tool, "arguments": json.RawMessage(args)}), &called)
	text := "[" + strings.Join(names, ",") + "] "
	if called.IsError {
		text += "error: "
	}
	for _, c := range called.Content {
		text += c.Text
	}
	return text
}

func initialize() {
	send(obj{"type": "system", "subtype": "init", "session_id": sessionID, "model": "m"})
}

func tasks(n int) {
	list := make([]obj, n)
	for i := range list {
		list[i] = obj{"task_id": fmt.Sprint("b", i), "task_type": "local_bash"}
	}
	send(obj{"type": "system", "subtype": "background_tasks_changed", "tasks": list, "session_id": sessionID})
}

func begin() string {
	messageNo++
	id := fmt.Sprintf("msg_%d_%d", os.Getpid(), messageNo)
	event(obj{"type": "message_start", "message": obj{"id": id, "usage": obj{"input_tokens": 100, "cache_read_input_tokens": 50, "cache_creation_input_tokens": 5, "output_tokens": 1}}})
	return id
}

func stream(id, text string) {
	for _, part := range strings.SplitAfter(text, " ") {
		if part != "" {
			event(obj{"type": "content_block_delta", "delta": obj{"type": "text_delta", "text": part}})
		}
	}
	assistant(id, obj{"type": "text", "text": text})
}

func say(text string) {
	id := begin()
	event(obj{"type": "content_block_delta", "delta": obj{"type": "thinking_delta", "thinking": "hm"}})
	stream(id, text)
	end()
}

func toolUse(text, name string) string {
	id := begin()
	if text != "" {
		stream(id, text)
	}
	call := "toolu_" + id
	assistant(id, obj{"type": "tool_use", "id": call, "name": name, "input": obj{"command": "ls"}})
	end()
	return call
}

func end() {
	event(obj{"type": "message_delta", "usage": obj{"output_tokens": 25}})
}

func toolResult(call, text string) {
	send(obj{"type": "user", "session_id": sessionID, "message": obj{"role": "user", "content": []obj{{"type": "tool_result", "tool_use_id": call, "content": text, "is_error": false}}}})
}

func result() {
	send(obj{"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID, "modelUsage": obj{"m": obj{"contextWindow": 1_000_000}}})
}

func assistant(id string, block obj) {
	send(obj{"type": "assistant", "parent_tool_use_id": nil, "session_id": sessionID, "message": obj{"id": id, "model": "m", "content": []obj{block}}})
}

func event(ev obj) {
	send(obj{"type": "stream_event", "parent_tool_use_id": nil, "session_id": sessionID, "event": ev})
}

func send(v obj) {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	outMu.Lock()
	defer outMu.Unlock()
	_, _ = os.Stdout.Write(append(data, '\n'))
}

// child starts a command in a process group of its own, as the real CLI does.
func child() *exec.Cmd {
	cmd := exec.Command(os.Args[0], "child")
	process.Configure(cmd)
	if err := process.Start(cmd); err != nil {
		panic(err)
	}
	tmp := filepath.Join(state, "child.tmp")
	_ = os.WriteFile(tmp, []byte(fmt.Sprint(cmd.Process.Pid)), 0o644)
	_ = os.Rename(tmp, filepath.Join(state, "child.pid"))
	return cmd
}

func option(name string) string {
	for i, a := range os.Args {
		if a == name && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}

func sessionFile(id string) string { return filepath.Join(state, id+".session") }

func appendFile(name, text string) {
	f, err := os.OpenFile(filepath.Join(state, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		panic(err)
	}
	_, _ = f.WriteString(text)
	_ = f.Close()
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
