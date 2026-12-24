package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// codex speaks the JSON-RPC protocol of `codex app-server`. Like the real one
// it leaves the command of an interrupted turn running.
type codex struct {
	itemNo int
	turnNo int
	params struct {
		Config struct {
			MCPServers map[string]struct {
				Command string
				Args    []string
				EnvVars []string `json:"env_vars"`
			} `json:"mcp_servers"`
		}
	}
}

func (c *codex) serve() {
	if pretends("old") {
		fail("error: unrecognized subcommand 'app-server'")
	}
	lines(func(line []byte) {
		var msg struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
			Result struct{ Decision string }
		}
		if json.Unmarshal(line, &msg) != nil {
			return
		}
		reply := func(result obj) { send(obj{"id": msg.ID, "result": result}) }
		switch msg.Method {
		case "":
			answers <- strings.Replace(msg.Result.Decision, "accept", "allow", 1)
		case "initialize":
			reply(obj{"userAgent": "fake"})
		case "account/read":
			if pretends("loggedout") {
				reply(obj{"account": nil, "requiresOpenaiAuth": true})
			} else {
				reply(obj{"account": obj{"type": "chatgpt"}, "requiresOpenaiAuth": true})
			}
		case "model/list":
			reply(obj{"data": []obj{
				{"id": "x", "model": "big", "displayName": "Big", "description": "For work", "supportedReasoningEfforts": []obj{{"reasoningEffort": "low"}, {"reasoningEffort": "high"}}},
				{"id": "y", "model": "secret", "displayName": "Secret", "hidden": true},
			}})
		case "thread/start", "thread/resume":
			opened(strings.Join(os.Args[1:], " ") + " " + msg.Method + " " + plain(msg.Params))
			var p struct{ ThreadID string }
			_ = json.Unmarshal(msg.Params, &p)
			_ = json.Unmarshal(msg.Params, &c.params)
			sessionID = newSessionID()
			if p.ThreadID != "" {
				if _, err := os.Stat(sessionFile(p.ThreadID)); err != nil {
					send(obj{"id": msg.ID, "error": obj{"code": -32600, "message": "no rollout found for thread id " + p.ThreadID}})
					return
				}
				sessionID = p.ThreadID
			}
			reply(obj{"thread": obj{"id": sessionID}})
		case "turn/start":
			var p struct {
				Effort string
				Input  []struct{ Type, Text string }
			}
			_ = json.Unmarshal(msg.Params, &p)
			var text string
			images := 0
			for _, in := range p.Input {
				if in.Type == "image" {
					images++
				}
				text += in.Text
			}
			appendFile("efforts.log", p.Effort+"\n")
			c.turnNo++
			reply(obj{"turn": obj{"id": c.turnID(), "status": "inProgress"}})
			go turn(text, images)
		case "turn/interrupt":
			reply(obj{})
			interrupt <- struct{}{}
		}
	})
}

// plain undoes the escaping of < and > in JSON.
func plain(raw json.RawMessage) string {
	return strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(string(raw))
}

func (c *codex) turnID() string { return fmt.Sprint("turn-", c.turnNo) }

func (c *codex) notify(method string, params obj) {
	if params["threadId"] == nil {
		params["threadId"] = sessionID
	}
	send(obj{"method": method, "params": params})
}

func (c *codex) begin() {
	c.notify("turn/started", obj{"turn": obj{"id": c.turnID(), "status": "inProgress"}})
	c.item("item/started", obj{"type": "userMessage", "id": "user"})
}

func (c *codex) complete(status string, err any) {
	c.notify("turn/completed", obj{"turn": obj{"id": c.turnID(), "status": status, "error": err}})
}

func (c *codex) end()         { c.complete("completed", nil) }
func (c *codex) interrupted() { c.complete("interrupted", nil) }
func (c *codex) loggedOut() {
	c.complete("failed", obj{"message": "token expired", "codexErrorInfo": "unauthorized"})
}

func (c *codex) item(method string, item obj) { c.notify(method, obj{"item": item}) }

func (c *codex) id(kind string) string {
	c.itemNo++
	return fmt.Sprint(kind, c.itemNo)
}

func (c *codex) message(text string) {
	id := c.id("msg")
	c.item("item/started", obj{"type": "agentMessage", "id": id, "text": ""})
	for _, part := range words(text) {
		c.notify("item/agentMessage/delta", obj{"itemId": id, "delta": part})
	}
	c.item("item/completed", obj{"type": "agentMessage", "id": id, "text": text})
}

func (c *codex) usage() {
	c.notify("thread/tokenUsage/updated", obj{"tokenUsage": obj{"modelContextWindow": 1_000_000,
		"last": obj{"inputTokens": 155, "cachedInputTokens": 50, "outputTokens": 25}}})
}

func (c *codex) say(text string) {
	id := c.id("rs")
	c.item("item/started", obj{"type": "reasoning", "id": id})
	c.notify("item/reasoning/summaryTextDelta", obj{"itemId": id, "delta": "hm"})
	c.item("item/completed", obj{"type": "reasoning", "id": id, "summary": []string{"hm"}})
	c.message(text)
	c.usage()
}

var codexCalls = map[string]obj{}

func (c *codex) toolUse(text, name string) string {
	if text != "" {
		c.message(text)
	}
	id := c.id("call_")
	call := obj{"id": id, "status": "inProgress"}
	switch {
	case strings.HasPrefix(name, "mcp__soloqueue__"):
		call["type"], call["server"], call["tool"] = "mcpToolCall", "soloqueue", strings.TrimPrefix(name, "mcp__soloqueue__")
		call["arguments"] = obj{}
	case name == "Task":
		call["type"], call["tool"], call["prompt"] = "collabAgentToolCall", "spawnAgent", "look"
	default:
		call["type"], call["command"] = "commandExecution", "/bin/zsh -lc ls"
		call["commandActions"] = []obj{{"type": "unknown", "command": "ls"}}
	}
	codexCalls[id] = call
	c.item("item/started", call)
	return id
}

func (c *codex) permission() string {
	send(obj{"id": 0, "method": "item/commandExecution/requestApproval", "params": obj{"threadId": sessionID, "command": "ls"}})
	return <-answers
}

func (c *codex) toolResult(id, text string) {
	call := codexCalls[id]
	call["status"] = "completed"
	if call["type"] == "commandExecution" {
		call["aggregatedOutput"], call["exitCode"] = text, 0
	} else {
		call["result"] = obj{"content": []obj{{"type": "text", "text": text}}}
	}
	c.item("item/completed", call)
	c.usage()
}

func (c *codex) special(text string) bool {
	switch {
	case strings.Contains(text, "SUBAGENT"):
		call := c.toolUse("", "Task")
		c.notify("item/agentMessage/delta", obj{"threadId": "other", "itemId": "x", "delta": "inner text"})
		c.notify("turn/completed", obj{"threadId": "other", "turn": obj{"id": "x", "status": "completed"}})
		c.toolResult(call, "report")
		c.say("done")
		c.end()
	case strings.Contains(text, "PATCH"):
		patch := obj{"type": "fileChange", "id": "patch", "status": "inProgress", "changes": []obj{
			{"path": "/a", "kind": obj{"type": "add"}, "diff": "new"}, {"path": "/b", "kind": obj{"type": "update"}, "diff": "@@"}}}
		c.item("item/started", patch)
		patch["status"] = "declined"
		c.item("item/completed", patch)
		c.usage()
		c.usage() // of a call without any visible item
		c.end()
	case strings.Contains(text, "RETRY"):
		c.notify("error", obj{"error": obj{"message": "Reconnecting... 1/5"}, "willRetry": true})
		c.say("recovered")
		c.end()
	default:
		return false
	}
	return true
}

func (c *codex) toolServer() (string, []string, []string) {
	srv := c.params.Config.MCPServers["soloqueue"]
	var env []string
	for _, name := range srv.EnvVars {
		env = append(env, name+"="+os.Getenv(name))
	}
	return srv.Command, srv.Args, env
}
