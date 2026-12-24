// Command fakecli imitates Claude Code 2.1.358, Codex 0.178.0, Pi 1.10.0,
// OpenCode 2.6.7, Antigravity CLI 1.5.20 or CodeBuddy Code 2.191.6 for tests,
// depending on the name it is started under; any other name is a plain ACP agent. The message shapes were
// captured from the real CLIs. A keyword in the prompt selects what happens:
//
//	(none)    replies with everything the session has been told so far
//	TOOL      asks for permission where the CLI does, runs a tool, replies
//	HANG      starts a command and waits for an interrupt
//	STUBBORN  like HANG, but ignores interrupts and SIGTERM
//	CRASH     starts a command and exits without a result
//	AUTH      fails the way an expired login does
//	CALL t {} calls SoloQueue's MCP tool t with the JSON on the rest of the line;
//	          several CALL lines run in order
//	COMMIT    creates a file in the working directory and commits it first
//	LONG      returns a tool result far larger than one pipe buffer
//
// Only some CLIs:
//
//	BG        Claude, OpenCode: ends its first answer while a background task runs
//	BGSHELL   OpenCode: the same with a command; BGSHELLFOREVER never ends
//	BGFOREVER Claude: starts a background task that never ends
//	SUBAGENT  Claude, Codex, OpenCode: emits a subagent's messages between its own
//	PATCH     Codex: changes two files
//	RETRY     Codex, Pi: loses the connection to the model once
//	HANDLED   Pi: an extension answers the prompt without a run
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

// cli is the protocol of one CLI. The scenarios below speak only through it.
type cli interface {
	serve() // reads stdin until it ends
	begin() // opens a turn
	say(text string)
	toolUse(text, name string) string // text, then a tool call; returns its id
	permission() string               // asks for the running tool; returns the answer
	toolResult(call, text string)
	end()         // the turn is done
	interrupted() // the turn was interrupted
	loggedOut()   // the turn fails for want of a login
	special(text string) bool
	toolServer() (command string, args, env []string) // SoloQueue's MCP server
}

var (
	outMu     sync.Mutex
	state     = stateDir()
	sessionID string
	fake      cli
	interrupt = make(chan struct{}, 8)
	answers   = make(chan string, 8)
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
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("fake-cli 9.8.7 (test)")
		return
	}
	switch strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") {
	case "claude":
		fake = &claude{}
	case "codex":
		fake = &codex{}
	case "pi":
		fake = &pi{}
	default:
		name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
		kind := ""
		if name == "opencode" || name == "agy" || name == "codebuddy" {
			kind = name
		}
		fake = &acp{kind: kind, idle: true}
	}
	fake.serve()
	time.Sleep(20 * time.Millisecond)
}

// stateDir is beside the executable, so tests can run side by side.
func stateDir() string {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return filepath.Join(filepath.Dir(exe), "state")
}

// pretends reports whether the test asked for this kind of installation.
func pretends(what string) bool {
	_, err := os.Stat(filepath.Join(state, what))
	return err == nil
}

func newSessionID() string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", time.Now().UnixNano()%1_000_000_000_000)
}

func opened(details string) {
	appendFile("starts.log", strings.ReplaceAll(details, "\n", " ")+"\n")
}

// lines calls handle with every line of stdin.
func lines(handle func([]byte)) {
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			return
		}
		handle(line)
	}
}

func turn(text string, images int) {
	turnMu.Lock()
	defer turnMu.Unlock()
	if strings.Contains(text, "AUTH") {
		fake.loggedOut()
		return
	}
	appendFile(sessionID+".session", strings.ReplaceAll(text, "\n", " ")+"\n")
	fake.begin()
	if strings.Contains(text, "COMMIT") {
		commit()
	}
	switch {
	case strings.Contains(text, "CALL "):
		var replies []string
		for _, line := range strings.Split(text, "\n") {
			if rest, ok := strings.CutPrefix(line, "CALL "); ok {
				tool, args, _ := strings.Cut(rest, " ")
				call := fake.toolUse("", "mcp__soloqueue__"+tool)
				reply := callTool(tool, args)
				fake.toolResult(call, reply)
				replies = append(replies, reply)
			}
		}
		fake.say(strings.Join(replies, " | "))
		fake.end()
	case fake.special(text):
	case strings.Contains(text, "TOOL"):
		call := fake.toolUse("let me look ", "Bash")
		fake.toolResult(call, "permission "+fake.permission())
		fake.say("tool finished")
		fake.end()
	case strings.Contains(text, "LONG"):
		fake.toolResult(fake.toolUse("", "Bash"), strings.Repeat("x", 300_000))
		fake.say("read it")
		fake.end()
	case strings.Contains(text, "CRASH"):
		fake.toolUse("about to run ", "Bash")
		child()
		time.Sleep(600 * time.Millisecond) // long enough to be recorded
		os.Exit(3)
	case strings.Contains(text, "STUBBORN"):
		signal.Ignore(syscall.SIGTERM)
		fake.toolUse("", "Bash")
		child()
		select {}
	case strings.Contains(text, "HANG"):
		fake.toolUse("working ", "Bash")
		cmd := child()
		<-interrupt
		if _, leavesItRunning := fake.(*codex); !leavesItRunning {
			_ = process.Kill(cmd)
			_ = cmd.Wait()
		}
		fake.interrupted()
	default:
		told, _ := os.ReadFile(sessionFile(sessionID))
		reply := "told: " + strings.Join(strings.Split(strings.TrimSpace(string(told)), "\n"), " | ")
		if images > 0 {
			reply += fmt.Sprintf(" (+%d image)", images)
		}
		fake.say(reply)
		fake.end()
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

// callTool starts the MCP server and calls one tool. The
// reply starts with the names of all offered tools.
func callTool(tool, args string) string {
	command, serverArgs, env := fake.toolServer()
	if command == "" {
		return "no MCP server"
	}
	cmd := exec.Command(command, serverArgs...)
	cmd.Env = append(os.Environ(), env...)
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

func send(v obj) {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	outMu.Lock()
	defer outMu.Unlock()
	_, _ = os.Stdout.Write(append(data, '\n'))
}

// words splits text the way a model streams it.
func words(text string) []string {
	var out []string
	for _, part := range strings.SplitAfter(text, " ") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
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
