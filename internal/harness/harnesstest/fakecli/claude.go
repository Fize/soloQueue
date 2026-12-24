package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// claude speaks bidirectional stream-json.
type claude struct{ messageNo int }

func (c *claude) serve() {
	opened(strings.Join(os.Args[1:], " "))
	if os.Getenv("CLAUDECODE") != "" {
		fail("nested session")
	}
	if pretends("old") {
		fail("error: unknown option '--include-partial-messages'")
	}
	sessionID = newSessionID()
	if id := option("--resume"); id != "" {
		if _, err := os.Stat(sessionFile(id)); err != nil {
			fmt.Fprintln(os.Stderr, "No conversation found with session ID: "+id)
			send(obj{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": id,
				"errors": []string{"No conversation found with session ID: " + id}, "startup_failure_reason": "resume_target_not_found"})
			os.Exit(1)
		}
		sessionID = id
	}
	lines(func(line []byte) {
		var msg struct {
			Type      string
			RequestID string `json:"request_id"`
			Request   struct{ Subtype string }
			Response  struct{ Response struct{ Behavior string } }
			Message   struct {
				Content []struct{ Type, Text string }
			}
		}
		if json.Unmarshal(line, &msg) != nil {
			return
		}
		switch msg.Type {
		case "control_request":
			if msg.Request.Subtype == "interrupt" {
				interrupt <- struct{}{}
			}
			info := obj{}
			if msg.Request.Subtype == "initialize" {
				account := obj{"subscriptionType": "max", "apiProvider": "firstParty"}
				if pretends("loggedout") {
					account = obj{"tokenSource": "none", "apiProvider": "firstParty"}
				}
				info = obj{"account": account, "models": []obj{
					{"value": "default", "displayName": "Default (recommended)", "supportedEffortLevels": []string{"low"}},
					{"value": "big", "displayName": "Big", "description": "For work", "supportedEffortLevels": []string{"low", "high"}},
				}}
			}
			send(obj{"type": "control_response", "response": obj{"subtype": "success", "request_id": msg.RequestID, "response": info}})
		case "control_response":
			answers <- msg.Response.Response.Behavior
		case "user":
			var text string
			images := 0
			for _, block := range msg.Message.Content {
				if block.Type == "image" {
					images++
				}
				text += block.Text
			}
			go turn(text, images)
		}
	})
}

func (c *claude) begin() {
	send(obj{"type": "system", "subtype": "init", "session_id": sessionID, "model": "m"})
}

func (c *claude) loggedOut() {
	c.begin()
	notice := "Not logged in · Please run /login"
	send(obj{"type": "assistant", "session_id": sessionID, "message": obj{"id": "synthetic", "model": "<synthetic>", "content": []obj{{"type": "text", "text": notice}}}})
	send(obj{"type": "result", "subtype": "success", "is_error": true, "result": notice, "session_id": sessionID})
}

func (c *claude) special(text string) bool {
	switch {
	case strings.Contains(text, "BGFOREVER"):
		call := c.toolUse("", "Bash")
		child()
		c.tasks(1)
		c.toolResult(call, "running in background")
		c.say("started")
		c.end()
		select {}
	case strings.Contains(text, "BG"):
		call := c.toolUse("", "Bash")
		c.tasks(1)
		c.toolResult(call, "running in background")
		c.say("started")
		c.end()
		time.Sleep(100 * time.Millisecond)
		c.tasks(0)
		c.begin()
		c.say("background finished")
		c.end()
	case strings.Contains(text, "SUBAGENT"):
		call := c.toolUse("", "Task")
		send(obj{"type": "assistant", "parent_tool_use_id": call, "session_id": sessionID, "message": obj{"id": "sub", "model": "m", "content": []obj{{"type": "text", "text": "inner text"}}}})
		c.toolResult(call, "report")
		c.say("done")
		c.end()
	default:
		return false
	}
	return true
}

func (c *claude) toolServer() (string, []string, []string) {
	var config struct {
		MCPServers map[string]struct {
			Command string
			Args    []string
			Env     map[string]string
		}
	}
	_ = json.Unmarshal([]byte(option("--mcp-config")), &config)
	srv := config.MCPServers["soloqueue"]
	var env []string
	for name, value := range srv.Env {
		env = append(env, name+"="+os.ExpandEnv(value))
	}
	return srv.Command, srv.Args, env
}

func (c *claude) tasks(n int) {
	list := make([]obj, n)
	for i := range list {
		list[i] = obj{"task_id": fmt.Sprint("b", i), "task_type": "local_bash"}
	}
	send(obj{"type": "system", "subtype": "background_tasks_changed", "tasks": list, "session_id": sessionID})
}

func (c *claude) open() string {
	c.messageNo++
	id := fmt.Sprintf("msg_%d_%d", os.Getpid(), c.messageNo)
	c.event(obj{"type": "message_start", "message": obj{"id": id, "usage": obj{"input_tokens": 100, "cache_read_input_tokens": 50, "cache_creation_input_tokens": 5, "output_tokens": 1}}})
	return id
}

func (c *claude) stream(id, text string) {
	for _, part := range words(text) {
		c.event(obj{"type": "content_block_delta", "delta": obj{"type": "text_delta", "text": part}})
	}
	c.assistant(id, obj{"type": "text", "text": text})
}

func (c *claude) usage() {
	c.event(obj{"type": "message_delta", "usage": obj{"output_tokens": 25}})
}

func (c *claude) say(text string) {
	id := c.open()
	c.event(obj{"type": "content_block_delta", "delta": obj{"type": "thinking_delta", "thinking": "hm"}})
	c.stream(id, text)
	c.usage()
}

func (c *claude) toolUse(text, name string) string {
	id := c.open()
	if text != "" {
		c.stream(id, text)
	}
	call := "toolu_" + id
	c.assistant(id, obj{"type": "tool_use", "id": call, "name": name, "input": obj{"command": "ls"}})
	c.usage()
	return call
}

func (c *claude) permission() string {
	send(obj{"type": "control_request", "request_id": "perm-1", "request": obj{"subtype": "can_use_tool", "tool_name": "Bash", "input": obj{"command": "ls"}}})
	return <-answers
}

func (c *claude) toolResult(call, text string) {
	send(obj{"type": "user", "session_id": sessionID, "message": obj{"role": "user", "content": []obj{{"type": "tool_result", "tool_use_id": call, "content": text, "is_error": false}}}})
}

func (c *claude) end() {
	send(obj{"type": "result", "subtype": "success", "is_error": false, "session_id": sessionID, "modelUsage": obj{"m": obj{"contextWindow": 1_000_000}}})
}

func (c *claude) interrupted() {
	send(obj{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": sessionID})
}

func (c *claude) assistant(id string, block obj) {
	send(obj{"type": "assistant", "parent_tool_use_id": nil, "session_id": sessionID, "message": obj{"id": id, "model": "m", "content": []obj{block}}})
}

func (c *claude) event(ev obj) {
	send(obj{"type": "stream_event", "parent_tool_use_id": nil, "session_id": sessionID, "event": ev})
}
