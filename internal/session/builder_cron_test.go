package session

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/cron"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	sqlitedb "github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
)

func TestBuildL1ForCronCreatesIsolatedEquivalentSessions(t *testing.T) {
	workDir, cfg, rt := newBuilderRegistryTestHarness(t)
	rt.SystemPrompt = "L1 cron system prompt"
	cronDB, err := sqlitedb.Open(filepath.Join(workDir, "cron.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cronDB.Close() })
	cronStore := cron.NewDBStore(cronDB)
	toolsCfg := rt.ReadToolsCfg()
	toolsCfg.CronStore = cronStore
	toolsCfg.CronScheduler = cron.NewScheduler(cronStore, nil, nil)
	toolsCfg.ErrandStore = errand.NewStore(cronDB)
	rt.SetToolsCfg(toolsCfg)
	builder := NewBuilder(rt, workDir, cfg, false)
	t.Cleanup(func() {
		if builder.l1Logger != nil {
			_ = builder.l1Logger.Close()
		}
	})

	permanentAgent, permanentCW, permanentTimeline, err := builder.Build(context.Background(), "default")
	if err != nil {
		t.Fatalf("Build permanent L1: %v", err)
	}
	if !hasToolSpec(permanentAgent, "manage_cron") {
		t.Fatal("permanent L1 missing manage_cron")
	}
	if !hasToolSpec(permanentAgent, "manage_errands") {
		t.Fatal("permanent L1 missing manage_errands")
	}
	if hasToolSpec(permanentAgent, "SubmitCronResult") {
		t.Fatal("permanent L1 must not expose SubmitCronResult")
	}
	if hasToolSpec(permanentAgent, "sync_errands") {
		t.Fatal("permanent L1 must not expose sync_errands")
	}
	permanentCW.Push(ctxwin.RoleUser, "permanent conversation must not be replayed")
	permanentAgent.ActivateScheduling()
	t.Cleanup(func() {
		_ = permanentAgent.Stop(time.Second)
		rt.AgentRegistry.Unregister(permanentAgent.InstanceID)
		_ = permanentTimeline.Close()
	})

	first, err := builder.BuildL1ForCron(context.Background(), "task-1", filepath.Join(workDir, "logs", "cron", "task-1"))
	if err != nil {
		t.Fatalf("BuildL1ForCron first: %v", err)
	}
	second, err := builder.BuildL1ForCron(context.Background(), "task-2", filepath.Join(workDir, "logs", "cron", "task-2"))
	if err != nil {
		t.Fatalf("BuildL1ForCron second: %v", err)
	}
	for _, cronSession := range []*Session{first, second} {
		t.Cleanup(func() {
			if a := cronSession.CurrentAgent(); a != nil {
				_ = a.Stop(time.Second)
				rt.AgentRegistry.Unregister(a.InstanceID)
			}
			cronSession.Close()
		})
	}

	if !hasToolSpec(first.CurrentAgent(), "sync_errands") {
		t.Fatal("cron L1 missing sync_errands")
	}
	if first == second || first.CurrentAgent() == second.CurrentAgent() || first.CurrentAgent().InstanceID == second.CurrentAgent().InstanceID {
		t.Fatal("BuildL1ForCron did not create distinct temporary sessions and agents")
	}
	if got := rt.AgentRegistry.Len(); got != 1 {
		t.Fatalf("registry Len with two temporary L1 sessions = %d, want only permanent L1", got)
	}
	for _, cronSession := range []*Session{first, second} {
		if _, ok := rt.AgentRegistry.Get(cronSession.CurrentAgent().InstanceID); ok {
			t.Fatalf("temporary L1 %q is visible in the general registry", cronSession.CurrentAgent().InstanceID)
		}
	}
	located, ok := rt.AgentRegistry.LocateIdleInWorkDir("l1-agent", workDir)
	locatedAgent, locatedIsAgent := located.(*agent.LocatableAdapter)
	if !ok || !locatedIsAgent || locatedAgent.Agent != permanentAgent {
		t.Fatalf("general locator returned %#v, want permanent L1 %q", located, permanentAgent.InstanceID)
	}
	for _, cronSession := range []*Session{first, second} {
		a := cronSession.CurrentAgent()
		if a.Def.SystemPrompt != rt.SystemPrompt {
			t.Fatalf("cron system prompt = %q, want %q", a.Def.SystemPrompt, rt.SystemPrompt)
		}
		for _, toolName := range []string{"Skill", "delegate", "Remember", "RecallMemory", "SubmitCronResult"} {
			if !hasToolSpec(a, toolName) {
				t.Fatalf("temporary L1 missing %s", toolName)
			}
		}
		if hasToolSpec(a, "manage_cron") {
			t.Fatal("temporary L1 must not manage scheduled tasks")
		}
		if hasToolSpec(a, "manage_errands") {
			t.Fatal("temporary L1 must not manage errands")
		}
		payload := cronSession.ContextWindow().BuildPayload()
		if len(payload) != 1 || payload[0].Role != string(ctxwin.RoleSystem) || payload[0].Content != rt.SystemPrompt {
			t.Fatalf("temporary L1 context replayed permanent state: %+v", payload)
		}
	}
}

func TestBuildL2ForCronGivesOnlyTheLeaderTheResultTool(t *testing.T) {
	workDir, cfg, rt := newBuilderRegistryTestHarness(t)
	cronDB, err := sqlitedb.Open(filepath.Join(workDir, "cron.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cronDB.Close() })
	cronStore := cron.NewDBStore(cronDB)
	cronScheduler := cron.NewScheduler(cronStore, nil, nil)
	t.Cleanup(cronScheduler.Stop)
	rt.AllTemplates = []agent.AgentTemplate{{ID: "leader", Group: "dev", IsLeader: true, SystemPrompt: "System"}}
	// ManageCron is on so the test proves cron builds strip it.
	rt.AgentFactory = agent.NewDefaultFactory(rt.AgentRegistry, &agenttest.FakeLLM{},
		tools.Config{CronStore: cronStore, CronScheduler: cronScheduler, ManageCron: true, ErrandStore: errand.NewStore(cronDB)}, nil, agent.WithWorkDir(workDir))
	builder := NewBuilder(rt, workDir, cfg, false)

	s, err := builder.BuildL2ForCron(context.Background(), "task-1", "dev", filepath.Join(workDir, "logs", "cron", "task-1"))
	if err != nil {
		t.Fatalf("BuildL2ForCron: %v", err)
	}
	t.Cleanup(func() { s.DisposeGeneration(time.Second); s.Close() })

	leader := s.CurrentAgent()
	if !hasToolSpec(leader, "SubmitCronResult") {
		t.Fatal("cron L2 leader missing SubmitCronResult")
	}
	if hasToolSpec(leader, "manage_cron") {
		t.Fatal("cron L2 leader must not manage scheduled tasks")
	}
	if hasToolSpec(leader, "manage_errands") {
		t.Fatal("L2 leader must not manage errands")
	}
}
