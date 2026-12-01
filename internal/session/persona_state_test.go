package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
)

// The reflection asks for its model on every run, so changing the background
// model or its effort applies to the next reflection without a restart.
func TestReflectionUsesTheLiveBackgroundModel(t *testing.T) {
	rolesDir := filepath.Join(t.TempDir(), "persona", "roles")
	if err := os.MkdirAll(rolesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rolesDir, "soul.md"), []byte("core"), 0o644); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(rolesDir, "state.md")

	var seen []agent.LLMRequest
	llm := &agenttest.FakeLLM{Hook: func(req agent.LLMRequest) { seen = append(seen, req) }}
	reply := validPersonaState(time.Now())
	llm.Responses = []string{reply, reply}

	current := agent.ModelRef{ProviderID: "p1", Model: "small"}
	sess := NewSession("reflect", "L1", nil, nil, nil, newReflectionTestLogger(t))
	defer sess.Close()
	sess.SetPersonaStatePath(statePath)
	sess.SetPersonaReflection(llm, "startup-provider", "startup-model", nil)
	sess.SetPersonaModelSource(func() agent.ModelRef { return current })

	<-sess.runPersonaReflection(t.Context(), "User: hello there")
	if len(seen) != 1 || seen[0].ProviderID != "p1" || seen[0].Model != "small" || seen[0].ThinkingEnabled {
		t.Fatalf("first reflection: %+v", seen)
	}

	// Switch the background model and effort, and allow another run today.
	current = agent.ModelRef{ProviderID: "p2", Model: "big", ThinkingEnabled: true, ThinkingType: "enabled", ReasoningEffort: "high"}
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	<-sess.runPersonaReflection(t.Context(), "User: hello again")
	if len(seen) != 2 || seen[1].ProviderID != "p2" || seen[1].Model != "big" || !seen[1].ThinkingEnabled || seen[1].ReasoningEffort != "high" {
		t.Fatalf("a changed background model must reach the next reflection: %+v", seen)
	}

	// Without a configured source the startup model is the fallback.
	sess2 := NewSession("reflect2", "L1", nil, nil, nil, newReflectionTestLogger(t))
	defer sess2.Close()
	sess2.SetPersonaStatePath(statePath + ".other")
	if err := os.WriteFile(filepath.Join(rolesDir, "soul.md"), []byte("core"), 0o644); err != nil {
		t.Fatal(err)
	}
	llm.Responses = []string{reply}
	sess2.SetPersonaReflection(llm, "startup-provider", "startup-model", nil)
	sess2.SetPersonaModelSource(func() agent.ModelRef { return agent.ModelRef{} })
	<-sess2.runPersonaReflection(t.Context(), "User: hi")
	if last := seen[len(seen)-1]; last.Model != "startup-model" {
		t.Fatalf("an empty source must fall back to the startup model: %+v", last)
	}
}
