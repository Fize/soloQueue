package session

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	sqlitedb "github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
)

func TestBuildL2PutsErrandWorkspaceRulesInSystemPrompt(t *testing.T) {
	workDir, cfg, rt := newBuilderRegistryTestHarness(t)
	sdb, err := sqlitedb.Open(filepath.Join(workDir, "errands.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sdb.Close() })
	errands := errand.NewStore(sdb)
	ctx := context.Background()
	e, err := errands.Create(ctx, errand.CreateInput{Title: "Rewrite backend", ProjectID: "walle", TargetTeam: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	if _, err := errands.SetWorktree(ctx, e.ID, errand.WorktreeInfo{BaseRef: "master", Branch: "errand/rewrite", Path: worktree, State: "ready"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := errands.BindSession(ctx, e.ID, "errand-session"); err != nil {
		t.Fatal(err)
	}

	rt.AllTemplates = []agent.AgentTemplate{{ID: "leader", Group: "dev", IsLeader: true, SystemPrompt: "System"}}
	toolsCfg := tools.Config{ErrandStore: errands}
	rt.SetToolsCfg(toolsCfg)
	rt.AgentFactory = agent.NewDefaultFactory(rt.AgentRegistry, &agenttest.FakeLLM{}, toolsCfg, nil, agent.WithWorkDir(workDir))
	builder := NewBuilder(rt, workDir, cfg, false)

	systemOf := func(id, dir string) string {
		t.Helper()
		s, err := builder.BuildL2(ctx, id, "dev", dir)
		if err != nil {
			t.Fatalf("BuildL2(%s): %v", id, err)
		}
		t.Cleanup(func() { s.DisposeGeneration(time.Second); s.Close() })
		payload := s.ContextWindow().BuildPayload()
		if len(payload) == 0 || payload[0].Role != string(ctxwin.RoleSystem) {
			t.Fatalf("%s: no system message: %+v", id, payload)
		}
		return payload[0].Content
	}

	got := systemOf("errand-session", worktree)
	for _, want := range []string{"<errand_workspace>", "Rewrite backend", worktree, "errand/rewrite", "forked from master", "after the errand is done"} {
		if !strings.Contains(got, want) {
			t.Errorf("errand system prompt misses %q:\n%s", want, got)
		}
	}
	if plain := systemOf("plain-session", t.TempDir()); strings.Contains(plain, "<errand_workspace>") {
		t.Fatalf("ordinary session got errand rules:\n%s", plain)
	}
}
