package session

import (
	"context"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	sqlitedb "github.com/xiaobaitu/soloqueue/internal/infra/db"
)

// The Dispatcher may look at projects but never change them, delegate work,
// or manage errands as the user.
func TestErrandDispatcherHasOnlyReadOnlyToolsAndDispatch(t *testing.T) {
	workDir, cfg, rt := newBuilderRegistryTestHarness(t)
	d, err := sqlitedb.Open(filepath.Join(workDir, "errands.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	st := errand.NewStore(d)
	toolsCfg := rt.ReadToolsCfg()
	toolsCfg.ErrandStore = st
	rt.SetToolsCfg(toolsCfg)
	builder := NewBuilder(rt, workDir, cfg, false)

	sess, err := builder.BuildErrandDispatcher(context.Background(), "run-1", filepath.Join(workDir, "logs", "errands", "dispatcher", "run-1"),
		tools.NewDispatchErrandsTool(st, &errand.Directory{}, "run-1"))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	defer sess.DisposeGeneration(time.Second)

	// cancel_delegation and inspect_delegation come with every agent and act
	// only on its own delegations, which the Dispatcher cannot create.
	allowed := map[string]bool{"Glob": true, "Grep": true, "Read": true, "dispatch_errands": true,
		"cancel_delegation": true, "inspect_delegation": true}
	var names []string
	for _, spec := range sess.CurrentAgent().ToolSpecs() {
		names = append(names, spec.Function.Name)
		if !allowed[spec.Function.Name] {
			t.Errorf("dispatcher has tool %s", spec.Function.Name)
		}
	}
	sort.Strings(names)
	if len(names) < 4 || !sess.CurrentAgent().HasTool("dispatch_errands") || !sess.CurrentAgent().HasTool("Read") {
		t.Fatalf("tools = %v", names)
	}
}
