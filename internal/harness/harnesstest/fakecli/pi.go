package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// pi speaks `pi --mode rpc`.
type pi struct {
	callNo  int
	message obj
}

func (p *pi) serve() {
	opened(strings.Join(os.Args[1:], " "))
	if pretends("old") {
		fail("Error: Unknown option: --mode")
	}
	sessionID = newSessionID()
	if id := option("--session"); id != "" {
		if _, err := os.Stat(sessionFile(id)); err != nil {
			fail("No session found matching '" + id + "'")
		}
		sessionID = id
	}
	send(obj{"type": "extension_ui_request", "id": "ui", "method": "setStatus", "statusKey": "x"})
	lines(func(line []byte) {
		var cmd struct {
			ID, Type, Message string
			Images            []obj
			Cancelled         bool
		}
		if json.Unmarshal(line, &cmd) != nil {
			return
		}
		reply := func(data obj) {
			send(obj{"id": cmd.ID, "type": "response", "command": cmd.Type, "success": true, "data": data})
		}
		switch cmd.Type {
		case "get_state":
			reply(obj{"sessionId": sessionID, "model": obj{"id": "m", "contextWindow": 1_000_000}})
		case "get_available_models":
			models := []obj{{"id": "big", "name": "Big", "provider": "For work", "reasoning": true,
				"thinkingLevelMap": obj{"off": nil, "minimal": nil, "medium": nil}}}
			if pretends("loggedout") {
				models = []obj{}
			}
			reply(obj{"models": models})
		case "extension_ui_response":
			answers <- map[bool]string{true: "cancelled"}[cmd.Cancelled]
		case "abort":
			interrupt <- struct{}{}
			reply(nil)
		case "clear_queue":
			reply(obj{})
		case "prompt":
			switch {
			case strings.Contains(cmd.Message, "AUTH"):
				send(obj{"id": cmd.ID, "type": "response", "command": "prompt", "success": false, "error": "No API key found for the selected model.\n\nUse /login to log into a provider."})
			case strings.Contains(cmd.Message, "HANDLED"):
				reply(obj{"disposition": "handled"})
			default:
				// A run an extension started before ends first.
				send(obj{"type": "agent_settled", "aborted": false})
				reply(obj{"disposition": "started"})
				go turn(cmd.Message, len(cmd.Images))
			}
		}
	})
}

func (p *pi) loggedOut() {}

func (p *pi) begin() {
	send(obj{"type": "agent_start"})
	user := obj{"role": "user", "content": []obj{{"type": "text", "text": "the prompt"}}}
	send(obj{"type": "message_start", "message": user})
	send(obj{"type": "message_end", "message": user})
}

func (p *pi) settle(aborted bool) {
	send(obj{"type": "agent_end", "willRetry": false})
	send(obj{"type": "agent_settled", "aborted": aborted})
}

func (p *pi) end()         { p.settle(false) }
func (p *pi) interrupted() { p.settle(true) }

func (p *pi) assistant(text, stop string, blocks ...obj) {
	send(obj{"type": "message_start", "message": obj{"role": "assistant", "content": []obj{}}})
	content := blocks
	if text != "" {
		for _, part := range words(text) {
			p.update(obj{"type": "text_delta", "contentIndex": 0, "delta": part})
		}
		content = append([]obj{{"type": "text", "text": text}}, blocks...)
	}
	p.message = obj{"role": "assistant", "content": content, "stopReason": stop,
		"usage": obj{"input": 100, "cacheRead": 50, "cacheWrite": 5, "output": 25}}
	if stop == "error" {
		p.message["errorMessage"] = "529 overloaded"
	}
	send(obj{"type": "message_end", "message": p.message})
}

func (p *pi) update(ev obj) {
	send(obj{"type": "message_update", "assistantMessageEvent": ev})
}

func (p *pi) turnEnd() { send(obj{"type": "turn_end", "message": p.message}) }

func (p *pi) say(text string) {
	p.assistant(text, "stop")
	p.turnEnd()
}

func (p *pi) toolUse(text, name string) string {
	p.callNo++
	id := fmt.Sprint("call_", p.callNo)
	if name == "Bash" {
		name = "bash"
	}
	p.assistant(text, "toolUse", obj{"type": "toolCall", "id": id, "name": name, "arguments": obj{"command": "ls"}})
	send(obj{"type": "tool_execution_start", "toolCallId": id, "toolName": name, "args": obj{"command": "ls"}})
	return id
}

// permission: Pi has none, but an extension may show a dialog.
func (p *pi) permission() string {
	send(obj{"type": "extension_ui_request", "id": "dialog", "method": "confirm", "title": "Sure?"})
	return <-answers
}

func (p *pi) toolResult(call, text string) {
	send(obj{"type": "tool_execution_end", "toolCallId": call, "result": obj{"content": []obj{{"type": "text", "text": text}}}, "isError": false})
	p.turnEnd()
}

func (p *pi) special(text string) bool {
	if !strings.Contains(text, "RETRY") {
		return false
	}
	p.assistant("", "error")
	p.turnEnd()
	send(obj{"type": "agent_end", "willRetry": true})
	if strings.Contains(text, "RETRYFAIL") {
		p.end()
		return true
	}
	send(obj{"type": "auto_retry_start", "attempt": 1})
	p.say("recovered")
	p.end()
	return true
}

var serverField = regexp.MustCompile(`(?m)^\s+(command|args|env): (.*),$`)

// toolServer reads the few lines of the extension that matter.
func (p *pi) toolServer() (command string, args, env []string) {
	source, _ := os.ReadFile(option("--extension"))
	for _, field := range serverField.FindAllStringSubmatch(string(source), -1) {
		switch field[1] {
		case "command":
			_ = json.Unmarshal([]byte(field[2]), &command)
		case "args":
			_ = json.Unmarshal([]byte(field[2]), &args)
		case "env":
			name := strings.Split(field[2], `"`)[1]
			env = []string{name + "=" + os.Getenv(name)}
		}
	}
	return command, args, env
}
