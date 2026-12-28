package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/process"
)

// acp speaks the Agent Client Protocol. Under the names opencode, agy and
// codebuddy it behaves like those built-in CLIs; under any other name it is an
// agent with only the basics.
type acp struct {
	kind string // opencode, agy or codebuddy for a built-in harness

	prompt   json.RawMessage // id of the running prompt
	servers  json.RawMessage
	callNo   int
	messages int
	model    string
	told     bool // the session has earlier messages
	idle     bool
	// openlog is one session's start line, written when the first prompt
	// arrives. Writing it as one record keeps concurrent processes from
	// interleaving their lines in starts.log.
	openlog string
	logged  bool
}

func (a *acp) builtin() bool { return a.kind != "" }

func (a *acp) record(part string) { a.openlog += part }

func (a *acp) flush() {
	if a.logged || a.openlog == "" {
		return
	}
	a.logged = true
	appendFile("starts.log", "\n"+a.openlog)
}

func (a *acp) serve() {
	if pretends("old") && !a.builtin() {
		fail("unknown option acp")
	}
	_ = os.WriteFile(filepath.Join(state, "config.json"), []byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), 0o644)
	lines(func(line []byte) {
		var m struct {
			ID     json.RawMessage
			Method string
			Result struct {
				Outcome struct{ Outcome, OptionID string }
			}
			Params struct {
				SessionID, ConfigID, ModelID, Value, Cwd string
				McpServers                               json.RawMessage
				Prompt                                   []struct {
					Type, Text, Data string
					Annotations      struct{ Audience []string }
				}
			}
		}
		if json.Unmarshal(line, &m) != nil {
			return
		}
		reply := func(result obj) { send(obj{"jsonrpc": "2.0", "id": m.ID, "result": result}) }
		refuse := func(code int, text string) {
			send(obj{"jsonrpc": "2.0", "id": m.ID, "error": obj{"code": code, "message": text}})
		}
		switch m.Method {
		case "":
			answers <- map[string]string{"once": "allow", "always": "allow for ever"}[m.Result.Outcome.OptionID]
		case "initialize":
			version, sessions := "2.6.7", obj{"resume": obj{}, "delete": obj{}}
			switch a.kind {
			case "opencode":
			case "agy":
				version, sessions = "1.5.20", obj{"resume": obj{}}
			case "codebuddy":
				version, sessions = "2.191.6", nil
			default:
				sessions = nil
			}
			if pretends("options") {
				sessions = obj{"options": obj{}}
			}
			if pretends("old") {
				if a.kind == "opencode" {
					version = "1.19.5"
				} else {
					version = "0.9.0"
				}
			}
			reply(obj{"protocolVersion": 1, "agentInfo": obj{"name": "fake", "version": version},
				"agentCapabilities": obj{"loadSession": true, "promptCapabilities": obj{"image": true}, "sessionCapabilities": sessions}})
		case "session/options":
			a.model = "big"
			reply(a.options())
		case "session/new", "session/load", "session/resume":
			if pretends("options") {
				refuse(-32602, "unexpected session creation")
				return
			}
			if pretends("loggedout") {
				refuse(-32000, "Authentication required")
				return
			}
			if m.Method == "session/new" {
				sessionID = newSessionID()
			} else if _, err := os.Stat(sessionFile(m.Params.SessionID)); err != nil {
				refuse(-32602, "Invalid params: session not found: "+m.Params.SessionID)
				return
			} else {
				sessionID = m.Params.SessionID
				a.update(obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "replayed"}})
			}
			a.servers = m.Params.McpServers
			a.told = m.Method != "session/new"
			a.record(strings.Join(os.Args[1:], " ") + " " + m.Method)
			if a.told {
				a.record(" " + sessionID)
			}
			result := a.options()
			result["sessionId"] = sessionID
			reply(result)
		case "session/set_config_option":
			a.record(" " + m.Params.ConfigID + "=" + m.Params.Value)
			if m.Params.ConfigID == "model" {
				a.model = m.Params.Value
			}
			reply(a.options())
		case "session/set_model":
			a.record(" model=" + m.Params.ModelID)
			reply(obj{})
		case "session/delete":
			a.flush()
			_ = os.Remove(sessionFile(m.Params.SessionID))
			reply(obj{})
		case "session/cancel":
			interrupt <- struct{}{}
		case "_session/steering":
			if a.idle {
				reply(obj{"outcome": "promptRequired"})
			} else {
				refuse(-32602, "Invalid params: image content has no data or uri")
			}
		case "session/prompt":
			var text string
			images := 0
			for _, b := range m.Params.Prompt {
				switch {
				case b.Type == "image":
					images++
				case len(b.Annotations.Audience) > 0:
					a.record(" instructions=" + strings.ReplaceAll(b.Text, "\n", " "))
				default:
					text += b.Text
				}
			}
			a.flush()
			a.prompt, a.idle = m.ID, false
			go turn(text, images)
		}
	})
}

func (a *acp) options() obj {
	models := []obj{{"value": "big", "name": "Big", "description": "For work"}}
	if !a.builtin() {
		return obj{"models": obj{"currentModelId": "big", "availableModels": []obj{{"modelId": "big", "name": "Big", "description": "For work"}}}}
	}
	current := "other"
	if a.model != "" {
		current = a.model
	}
	list := []obj{{"id": "model", "category": "model", "type": "select", "currentValue": current, "options": []obj{{"group": "g", "name": "G", "options": models}}}}
	effort := "effort"
	if a.kind != "opencode" {
		effort = "thought_level"
	}
	if a.model != "" {
		list = append(list, obj{"id": effort, "category": "thought_level", "type": "select", "currentValue": "default",
			"options": []obj{{"value": "low", "name": "Low"}, {"value": "high", "name": "High"}, {"value": "default", "name": "Default"}}})
	} else {
		list = append(list, obj{"id": effort, "category": "thought_level", "type": "select", "currentValue": "default", "options": []obj{}})
	}
	return obj{"configOptions": list}
}

func (a *acp) update(u obj) {
	send(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": sessionID, "update": u}})
}

func (a *acp) loggedOut() {
	send(obj{"jsonrpc": "2.0", "id": a.prompt, "error": obj{"code": -32000, "message": "provider authentication required"}})
}

func (a *acp) begin() { a.update(obj{"sessionUpdate": "session_info_update", "title": "x"}) }

func (a *acp) stop(reason string) {
	a.update(obj{"sessionUpdate": "usage_update", "used": 180, "size": 1_000_000})
	a.idle = true
	send(obj{"jsonrpc": "2.0", "id": a.prompt, "result": obj{"stopReason": reason,
		"usage": obj{"inputTokens": 200, "cachedReadTokens": 50, "outputTokens": 25, "totalTokens": 275}}})
}

func (a *acp) end()         { a.stop("end_turn") }
func (a *acp) interrupted() { a.stop("cancelled") }

func (a *acp) say(text string) {
	a.messages++
	for _, part := range words(text) {
		a.update(obj{"sessionUpdate": "agent_message_chunk", "messageId": fmt.Sprint("m", a.messages), "content": obj{"type": "text", "text": part}})
	}
}

func (a *acp) toolUse(text, name string) string {
	if text != "" {
		a.say(text)
	}
	a.callNo++
	id := fmt.Sprint("call_", a.callNo)
	kind := "execute"
	if name == "Bash" {
		name = "shell"
	} else {
		name, kind = strings.Replace(strings.TrimPrefix(name, "mcp__"), "__", "_", 1), "other"
	}
	call := obj{"toolCallId": id, "title": "ls", "kind": kind, "rawInput": obj{"command": "ls"}}
	if a.kind == "opencode" {
		call["name"] = name
	} else if kind == "other" {
		call["title"] = name
	}
	first := obj{"sessionUpdate": "tool_call", "status": "pending", "rawInput": obj{}}
	second := obj{"sessionUpdate": "tool_call_update", "status": "in_progress"}
	for k, v := range call {
		second[k] = v
		if k != "rawInput" {
			first[k] = v
		}
	}
	a.update(first)
	a.update(second)
	a.update(second)
	return id
}

func (a *acp) permission() string {
	send(obj{"jsonrpc": "2.0", "id": 0, "method": "session/request_permission", "params": obj{"sessionId": sessionID,
		"toolCall": obj{"toolCallId": fmt.Sprint("call_", a.callNo)},
		"options":  []obj{{"optionId": "always", "kind": "allow_always"}, {"optionId": "once", "kind": "allow_once"}, {"optionId": "no", "kind": "reject_once"}}}})
	return <-answers
}

func (a *acp) toolResult(call, text string) {
	a.update(obj{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": "completed",
		"content": []obj{{"type": "content", "content": obj{"type": "text", "text": text}}}})
}

func (a *acp) special(text string) bool {
	child := func(status string) {
		send(obj{"jsonrpc": "2.0", "method": "opencode/session/child_update", "params": obj{"rootSessionId": sessionID,
			"childSessionId": "kid", "type": "status", "status": status}})
	}
	switch {
	case strings.Contains(text, "BGSHELL"):
		cmd := exec.Command(os.Args[0], "child")
		process.Configure(cmd)
		if err := process.Start(cmd); err != nil {
			panic(err)
		}
		_ = os.WriteFile(filepath.Join(state, "child.pid"), []byte(fmt.Sprint(cmd.Process.Pid)), 0o644)
		call := a.toolUse("", "Bash")
		a.update(obj{"sessionUpdate": "tool_call_update", "toolCallId": call, "status": "completed",
			"rawOutput": obj{"metadata": obj{"status": "running", "shellID": "sh_1"}},
			"content":   []obj{{"type": "content", "content": obj{"type": "text", "text": fmt.Sprintf("Command moved to the background.\nPID: %d\nOutput: x", cmd.Process.Pid)}}}})
		a.say("started")
		a.end()
		if strings.Contains(text, "BGSHELLFOREVER") {
			return true
		}
		time.Sleep(600 * time.Millisecond)
		_ = process.Kill(cmd)
		_ = cmd.Wait()
		a.wake()
	case strings.Contains(text, "BG"), strings.Contains(text, "SUBAGENT"):
		child("created")
		child("running")
		a.toolResult(a.toolUse("", "subagent"), "in the background")
		a.say("started")
		a.end()
		send(obj{"jsonrpc": "2.0", "method": "session/update", "params": obj{"sessionId": "kid",
			"update": obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": "the subagent talks"}}}})
		time.Sleep(600 * time.Millisecond)
		child("completed")
		a.wake()
	default:
		return false
	}
	return true
}

// wake lets the model answer again without a prompt, after a slow start.
func (a *acp) wake() {
	time.Sleep(100 * time.Millisecond)
	a.idle = false
	time.Sleep(2500 * time.Millisecond)
	a.say("done")
	a.idle = true
}

func (a *acp) toolServer() (command string, args, env []string) {
	if a.kind == "opencode" {
		var config struct {
			MCP struct {
				Servers map[string]struct {
					Command  []string
					Codemode *bool
				}
			}
		}
		_ = json.Unmarshal([]byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), &config)
		if s := config.MCP.Servers["soloqueue"]; len(s.Command) > 0 && s.Codemode != nil && !*s.Codemode {
			return s.Command[0], s.Command[1:], nil
		}
		return "", nil, nil
	}
	var servers []struct {
		Command string
		Args    []string
		Env     []struct{ Name, Value string }
	}
	_ = json.Unmarshal(a.servers, &servers)
	if len(servers) == 0 {
		return "", nil, nil
	}
	for _, e := range servers[0].Env {
		env = append(env, e.Name+"="+e.Value)
	}
	return servers[0].Command, servers[0].Args, env
}
