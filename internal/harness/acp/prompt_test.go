package acp

import "testing"

func TestSetupPromptCapability(t *testing.T) {
	c := conversation{instructions: "role"}
	if c.setup(obj{})["systemPrompt"] != nil || c.instructions != "role" {
		t.Fatal("legacy first turn lost instructions")
	}
	c.features.Session.SystemPrompt = &struct{}{}
	p := c.setup(obj{})["systemPrompt"].(obj)
	if p["mode"] != "append" || p["content"].([]obj)[0]["text"] != "role" || c.instructions != "" {
		t.Fatal("expected one setup prompt")
	}
}
