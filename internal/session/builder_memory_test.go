package session

import (
	"context"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
)

// The harness work directory is a temp dir that does not end in ".soloqueue";
// older builds bound L1 to a project scope there.
func TestResidentL1CompactionMemoryIsRecallableGlobally(t *testing.T) {
	workDir, cfg, rt := newBuilderRegistryTestHarness(t)
	rt.SystemPrompt = "sys"
	const marker = "zebracorn compaction preference"
	rt.Compactor = &staticSessionCompactor{summary: "## Current goal\n- keep\n\n<memories>\n- " + marker + "\n</memories>"}
	builder := NewBuilder(rt, workDir, cfg, false)
	t.Cleanup(func() {
		if builder.l1Logger != nil {
			_ = builder.l1Logger.Close()
		}
	})
	a, cw, tl, err := builder.Build(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	sess := NewSession("resident", "default", a, cw, tl, nil)
	t.Cleanup(func() {
		_ = a.Stop(time.Second)
		rt.AgentRegistry.Unregister(a.InstanceID)
		sess.Close()
	})
	cw.Push(ctxwin.RoleUser, "remember my preference")
	cw.Push(ctxwin.RoleAssistant, "noted")
	if _, err := sess.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	result, err := rt.MemoryEngine.BindL1().Search(context.Background(), engine.SearchQuery{Text: marker, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].ScopeType != engine.ScopeGlobal {
		t.Fatalf("recall = %+v, want one global compaction memory", result.Results)
	}
}
