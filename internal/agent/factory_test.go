package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/agent/llmtypes"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/cron"
	sqlitedb "github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	memoryengine "github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

// ─── LoadAgentTemplates tests ──────────────────────────────────────

func TestLoadAgentTemplates_ValidDir(t *testing.T) {
	// Create temporary directory, write test agent file
	dir := t.TempDir()

	// agent1.md - valid leader
	agent1 := `---
id: dev-lead
name: dev
description: Dev agent
model: gpt-4
is_leader: true
---
You are a dev agent.
`
	if err := os.WriteFile(filepath.Join(dir, "agent1.md"), []byte(agent1), 0644); err != nil {
		t.Fatalf("write agent1: %v", err)
	}

	// agent2.md - valid non-leader
	agent2 := `---
name: test
description: Test agent
model: gpt-3.5
---
You are a test agent.
`
	if err := os.WriteFile(filepath.Join(dir, "agent2.md"), []byte(agent2), 0644); err != nil {
		t.Fatalf("write agent2: %v", err)
	}

	// Invalid file - should be skipped
	agent3 := `---
invalid yaml
---
`
	if err := os.WriteFile(filepath.Join(dir, "agent3.md"), []byte(agent3), 0644); err != nil {
		t.Fatalf("write agent3: %v", err)
	}

	// Non-.md file - should be skipped
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("hello"), 0644); err != nil {
		t.Fatalf("write txt: %v", err)
	}

	templates, err := LoadAgentTemplates(dir)
	if err != nil {
		t.Fatalf("LoadAgentTemplates: %v", err)
	}

	// Should only return successfully parsed files (agent1 and agent2)
	if len(templates) != 2 {
		t.Errorf("len(templates) = %d, want 2", len(templates))
	}

	// Verify template content
	found := map[string]bool{}
	for _, tmpl := range templates {
		found[tmpl.ID] = true
		if tmpl.ID == "dev-lead" {
			if !tmpl.IsLeader {
				t.Error("dev should have is_leader=true")
			}
		}
		if tmpl.ID == "test" {
			if tmpl.IsLeader {
				t.Error("test should have is_leader=false")
			}
		}
	}

	if !found["dev-lead"] || !found["test"] {
		t.Error("missing expected templates")
	}
}

func TestLoadAgentTemplates_EmptyDir(t *testing.T) {
	dir := t.TempDir()
	templates, err := LoadAgentTemplates(dir)
	if err != nil {
		t.Fatalf("LoadAgentTemplates: %v", err)
	}
	if len(templates) != 0 {
		t.Errorf("len(templates) = %d, want 0", len(templates))
	}
}

func TestLoadAgentTemplates_NonExistentDir(t *testing.T) {
	_, err := LoadAgentTemplates("/nonexistent/path")
	if err == nil {
		t.Error("expected error for nonexistent directory")
	}
}

func TestLoadAgentTemplates_MissingFrontmatter(t *testing.T) {
	dir := t.TempDir()
	agent := `no frontmatter here`
	if err := os.WriteFile(filepath.Join(dir, "no-frontmatter.md"), []byte(agent), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	templates, err := LoadAgentTemplates(dir)
	if err != nil {
		t.Fatalf("LoadAgentTemplates: %v", err)
	}
	// Files that fail parsing should be skipped
	if len(templates) != 0 {
		t.Errorf("len(templates) = %d, want 0 (parse failure skipped)", len(templates))
	}
}

// ─── DefaultFactory.Create tests ────────────────────────────────────

func TestDefaultFactory_Create_Success(t *testing.T) {
	// Create temporary directory for logs
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	// Create registry
	registry := NewRegistry(log)

	// Create FakeLLM
	fakeLLM := &agenttest.FakeLLM{
		Responses: []string{"hello"},
	}

	// Create factory
	factory := NewDefaultFactory(
		registry,
		fakeLLM,
		tools.Config{},
		log,
	)

	// Create agent template
	tmpl := AgentTemplate{
		ID:           "test-agent",
		Name:         "Test Agent",
		Description:  "A test agent",
		SystemPrompt: "You are a test agent.",
	}

	// Create agent
	agent, cw, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}

	if agent == nil {
		t.Fatal("agent is nil")
	}
	if cw == nil {
		t.Fatal("cw is nil")
	}

	// Verify agent is registered
	if _, ok := registry.Get(agent.InstanceID); !ok {
		t.Error("agent should be registered")
	}

	// Verify agent has started
	if agent.State() != StateIdle {
		t.Errorf("agent state = %s, want idle", agent.State())
	}

	// Clean up
	_ = agent.Stop(time.Second)
}

func TestDefaultFactory_MemoryCapabilityOnlyForL2Leader(t *testing.T) {
	root := t.TempDir()
	log, err := logger.System(root, logger.WithConsole(false), logger.WithFile(false))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	shared, err := sqlitedb.Open(filepath.Join(root, "soloqueue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	teamStore := store.NewStore(filepath.Join(root, "groups"), filepath.Join(root, "agents"), shared)
	if err := teamStore.CreateTeam(context.Background(), &store.Team{Name: "dev"}); err != nil {
		t.Fatal(err)
	}
	memoryEngine := memoryengine.New(shared.DB, &shared.WMu, nil, nil, log)
	cronStore := cron.NewDBStore(shared)
	cronScheduler := cron.NewScheduler(cronStore, nil, log)
	defer cronScheduler.Stop()
	factory := NewDefaultFactory(
		NewRegistry(log),
		&agenttest.FakeLLM{Responses: []string{"ok", "ok"}},
		// ManageCron is on so the test proves the factory strips it.
		tools.Config{MemoryEngine: memoryEngine, CronStore: cronStore, CronScheduler: cronScheduler, ManageCron: true},
		log,
		WithTeamStore(teamStore),
		WithMemoryEngine(memoryEngine),
		WithWorkDir(root),
	)

	leader, _, err := factory.Create(context.Background(), AgentTemplate{
		ID: "dev-leader", Name: "Dev Leader", Group: "dev", IsLeader: true,
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	defer leader.Stop(time.Second)
	if !leader.HasTool("Remember") || !leader.HasTool("RecallMemory") {
		t.Fatal("L2 leader did not receive its bound memory tools")
	}
	if leader.HasTool("manage_cron") || leader.HasTool("SubmitCronResult") {
		t.Fatal("L2 leader must not receive scheduling tools")
	}

	worker, cw, err := factory.Create(context.Background(), AgentTemplate{
		ID: "worker", Name: "Worker", Group: "dev", IsLeader: false,
	}, root)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Stop(time.Second)
	if worker.HasTool("Remember") || worker.HasTool("RecallMemory") {
		t.Fatal("L3 worker received durable-memory tools")
	}
	if worker.HasTool("manage_cron") || worker.HasTool("SubmitCronResult") {
		t.Fatal("L3 worker must not receive scheduling tools")
	}
	systemMessage, ok := cw.MessageAt(0)
	if !ok || strings.Contains(systemMessage.Content, "Long-Term Memory") {
		t.Fatal("L3 system prompt advertises durable memory")
	}
}

func TestDefaultFactory_Create_WithSubAgents(t *testing.T) {
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{
		Responses: []string{"hello"},
	}

	factory := NewDefaultFactory(
		registry,
		fakeLLM,
		tools.Config{},
		log,
	)

	// Create sub-agent template
	subTmpl := AgentTemplate{
		ID:           "sub-agent",
		Name:         "Sub Agent",
		SystemPrompt: "You are a sub agent.",
	}

	// Create sub-agent first (so it exists in the registry)
	subAgent, _, err := factory.Create(context.Background(), subTmpl, "")
	if err != nil {
		t.Fatalf("create sub agent: %v", err)
	}
	defer subAgent.Stop(time.Second)

	// Create main agent
	mainTmpl := AgentTemplate{
		ID:           "main-agent",
		Name:         "Main Agent",
		SystemPrompt: "You are main.",
	}

	mainAgent, _, err := factory.Create(context.Background(), mainTmpl, "")
	if err != nil {
		t.Fatalf("factory.Create main: %v", err)
	}
	defer mainAgent.Stop(time.Second)

	// Verify tools are registered
	if mainAgent.tools == nil {
		t.Fatal("tools is nil")
	}

	t.Log("main agent created")
}

func TestDefaultFactory_Create_SameTemplateMultipleInstances(t *testing.T) {
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	registry := NewRegistry(nil)

	fakeLLM := &agenttest.FakeLLM{
		Responses: []string{"hello"},
	}

	factory := NewDefaultFactory(
		registry,
		fakeLLM,
		tools.Config{},
		log,
	)

	tmpl := AgentTemplate{
		ID:           "multi-agent",
		Name:         "Multi Agent",
		SystemPrompt: "You are multi.",
	}

	// Create first instance
	a1, _, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create first: %v", err)
	}
	defer a1.Stop(time.Second)

	// Create second instance with same template — should succeed (different InstanceID)
	a2, _, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create second with same template should succeed: %v", err)
	}
	defer a2.Stop(time.Second)

	if a1.InstanceID == a2.InstanceID {
		t.Error("two instances should have different InstanceIDs")
	}
	if registry.Len() != 2 {
		t.Errorf("registry Len = %d, want 2", registry.Len())
	}
}

// ─── Helper functions for tests ──────────────────────────────────────

// setupTestFactory creates test factory and dependencies
func setupTestFactory(t *testing.T) (*DefaultFactory, *Registry, *agenttest.FakeLLM) {
	t.Helper()

	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })

	registry := NewRegistry(log)
	fakeLLM := &agenttest.FakeLLM{
		Responses: []string{"test-response"},
	}

	factory := NewDefaultFactory(
		registry,
		fakeLLM,
		tools.Config{},
		log,
	)

	return factory, registry, fakeLLM
}

func TestDefaultFactory_Registry(t *testing.T) {
	factory, _, _ := setupTestFactory(t)

	registry := factory.Registry()
	if registry == nil {
		t.Error("Registry() should not return nil")
	}
}

func TestDefaultFactory_Create_ContextWindow(t *testing.T) {
	factory, _, _ := setupTestFactory(t)

	tmpl := AgentTemplate{
		ID:           "cw-test",
		Name:         "CW Test",
		SystemPrompt: "You are a test agent.",
	}

	agent, cw, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer agent.Stop(time.Second)

	// Verify cw has pushed system prompt
	if cw == nil {
		t.Fatal("cw is nil")
	}

	// Can use Calibrate and other methods to verify cw is not empty
	tokens, _, _ := cw.TokenUsage()
	if tokens == 0 {
		t.Error("cw should have tokens (system prompt pushed)")
	}
}

func TestDefaultFactory_Create_WithSkills(t *testing.T) {
	// Create temporary skill directory
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "skills")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Write a test skill file
	skillContent := `---
name: test-skill
description: A test skill
---
# Test Skill
This is a test skill.
`
	if err := os.WriteFile(filepath.Join(skillDir, "test-skill.md"), []byte(skillContent), 0644); err != nil {
		t.Fatalf("write skill: %v", err)
	}

	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	// Load skills into global registry
	skillReg := skill.NewSkillRegistry()
	loaded, err := skill.LoadSkillsFromDir(skillDir)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	for _, s := range loaded {
		_ = skillReg.Register(s)
	}

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{
		Responses: []string{"hello"},
	}

	factory := NewDefaultFactory(
		registry,
		fakeLLM,
		tools.Config{},
		log,
		WithSkillRegistry(skillReg),
		WithGroups(map[string]prompt.GroupFile{
			"skill-team": {Frontmatter: prompt.GroupFrontmatter{Name: "skill-team", Skills: []string{"test-skill"}, SkillsConfigured: true}},
		}),
	)

	tmpl := AgentTemplate{
		ID:           "skill-agent",
		Name:         "Skill Agent",
		SystemPrompt: "You are a skill agent.",
		Group:        "skill-team",
	}

	agent, _, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer agent.Stop(time.Second)
}

func TestNewDefaultFactory_NilLogger(t *testing.T) {
	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{
		Responses: []string{"hello"},
	}

	// Create factory with nil logger (should not panic)
	factory := NewDefaultFactory(
		registry,
		fakeLLM,
		tools.Config{},
		nil,
	)

	if factory == nil {
		t.Fatal("factory should not be nil")
	}

	// Try to create agent (nil logger should not panic)
	tmpl := AgentTemplate{
		ID:           "nil-logger",
		Name:         "Nil Logger",
		SystemPrompt: "You are a test.",
	}

	agent, _, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create with nil logger: %v", err)
	}
	defer agent.Stop(time.Second)
}

// ─── Model validation tests ─────────────────────────────────────────

func TestDefaultFactory_Create_InvalidModel(t *testing.T) {
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{Responses: []string{"hello"}}

	// Model resolver that only knows "gpt-4" and "gpt-3.5"
	resolver := func(modelID string) (ModelInfo, error) {
		switch modelID {
		case "gpt-4":
			return ModelInfo{
				ContextWindow: 128000,
				Temperature:   0,
				MaxTokens:     4096,
			}, nil
		case "gpt-3.5":
			return ModelInfo{
				ContextWindow: 16000,
				Temperature:   0.7,
				MaxTokens:     2048,
			}, nil
		default:
			return ModelInfo{}, fmt.Errorf("model %q not found in settings; available models: [gpt-4 gpt-3.5]", modelID)
		}
	}

	factory := NewDefaultFactory(registry, fakeLLM, tools.Config{}, log,
		WithModelResolver(resolver), WithDefaultModelID("nonexistent-model-xyz"),
	)

	// Invalid model should fail at creation time
	tmpl := AgentTemplate{
		ID:           "bad-model-agent",
		Name:         "Bad Model Agent",
		SystemPrompt: "You are a test.",
		ModelID:      "nonexistent-model-xyz",
	}

	_, _, err = factory.Create(context.Background(), tmpl, "")
	if err == nil {
		t.Fatal("expected error for invalid model ID, got nil")
	}
	if !strings.Contains(err.Error(), "nonexistent-model-xyz") {
		t.Errorf("error should mention the bad model ID, got: %s", err)
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error should mention 'not found', got: %s", err)
	}
	t.Logf("got expected error: %s", err)
}

func TestDefaultFactory_Create_EmptyModel(t *testing.T) {
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{Responses: []string{"hello"}}

	resolver := func(modelID string) (ModelInfo, error) {
		return ModelInfo{}, fmt.Errorf("model %q not found", modelID)
	}

	factory := NewDefaultFactory(registry, fakeLLM, tools.Config{}, log,
		WithModelResolver(resolver),
	)

	tmpl := AgentTemplate{
		ID:           "empty-model-agent",
		Name:         "Empty Model Agent",
		SystemPrompt: "You are a test.",
		ModelID:      "", // empty
	}

	_, _, err = factory.Create(context.Background(), tmpl, "")
	if err == nil {
		t.Fatal("expected error for empty model ID, got nil")
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Errorf("error should mention 'empty', got: %s", err)
	}
}

func TestDefaultFactory_Create_ValidModelResolvesParams(t *testing.T) {
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{Responses: []string{"hello"}}

	resolver := func(modelID string) (ModelInfo, error) {
		if modelID == "deepseek-v4-flash-thinking" {
			return ModelInfo{
				APIModel:        "deepseek-v4-flash",
				ContextWindow:   1048576,
				Temperature:     0,
				MaxTokens:       16384,
				ThinkingEnabled: true,
				ReasoningEffort: "high",
			}, nil
		}
		return ModelInfo{}, fmt.Errorf("model %q not found", modelID)
	}

	factory := NewDefaultFactory(registry, fakeLLM, tools.Config{}, log,
		WithModelResolver(resolver), WithDefaultModelID("deepseek-v4-flash-thinking"),
	)

	tmpl := AgentTemplate{
		ID:           "resolved-agent",
		Name:         "Resolved Agent",
		SystemPrompt: "You are a test.",
		ModelID:      "legacy-model-ignored",
	}

	agent, _, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer agent.Stop(time.Second)

	// Verify resolved parameters
	if agent.Def.ModelID != "deepseek-v4-flash" {
		t.Errorf("ModelID = %q, want 'deepseek-v4-flash' (APIModel override)", agent.Def.ModelID)
	}
	if agent.Def.ContextWindow != 1048576 {
		t.Errorf("ContextWindow = %d, want 1048576", agent.Def.ContextWindow)
	}
	if agent.Def.MaxTokens != 16384 {
		t.Errorf("MaxTokens = %d, want 16384", agent.Def.MaxTokens)
	}
	if !agent.Def.ThinkingEnabled {
		t.Error("ThinkingEnabled should be true")
	}
	if agent.Def.ReasoningEffort != "high" {
		t.Errorf("ReasoningEffort = %q, want 'high'", agent.Def.ReasoningEffort)
	}
}

func TestDefaultFactory_Create_NoResolver_SkipsValidation(t *testing.T) {
	// Without resolver, any model ID is accepted (backward compat / tests)
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{Responses: []string{"hello"}}

	factory := NewDefaultFactory(registry, fakeLLM, tools.Config{}, log, WithDefaultModelID("default-model"))
	// No WithModelResolver — should skip validation

	tmpl := AgentTemplate{
		ID:           "no-resolver-agent",
		Name:         "No Resolver",
		SystemPrompt: "You are a test.",
		ModelID:      "any-random-model-name",
	}

	agent, _, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("factory.Create should succeed without resolver: %v", err)
	}
	defer agent.Stop(time.Second)

	if agent.Def.ModelID != "default-model" {
		t.Errorf("ModelID = %q, want 'default-model'", agent.Def.ModelID)
	}
}

// ─── L2 System Prompt Clarification Rule tests ────────────────────────

func TestL2Policy_ContainsClarificationRule(t *testing.T) {
	for _, required := range []string{
		"Resolve missing information from context or tools first",
		"only unresolved blocking questions",
		"together in one turn, in concise natural language",
		"send only the blocker and the context the recipient lacks",
	} {
		if !strings.Contains(prompt.L2ExecutionOwnershipPolicy, required) {
			t.Errorf("clarification rule missing %q", required)
		}
	}
}

func TestBuildL2SystemPrompt_ExcludesTeamContextBody(t *testing.T) {
	leader := AgentTemplate{
		ID:       "investlab-leader",
		Name:     "InvestLab Leader",
		IsLeader: true,
		Group:    "InvestLab",
	}
	worker := AgentTemplate{
		ID:          "researcher",
		Name:        "Researcher",
		Description: "Research worker",
		Group:       "InvestLab",
	}
	groups := map[string]prompt.GroupFile{
		"InvestLab": {Body: "team body must not be injected into the L2 prompt"},
	}

	got := buildL2SystemPrompt(leader, map[string]AgentTemplate{
		leader.ID: leader,
		worker.ID: worker,
	}, groups, "", "/work", "/explore", nil, false)

	if strings.Contains(got, "# Team Context") || strings.Contains(got, "team body must not be injected") {
		t.Fatal("L2 prompt must not inject the Team Context body")
	}
	if !strings.Contains(got, "# Available Workers") || !strings.Contains(got, "Researcher") {
		t.Fatal("removing Team Context must not remove the dynamic Worker catalog")
	}
}

func TestBuildL2SystemPrompt_ContainsClarificationProtocol(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	frontendTmpl := AgentTemplate{
		ID:          "frontend",
		Name:        "Frontend",
		Description: "Frontend worker",
		Group:       "DevOps",
	}

	backendTmpl := AgentTemplate{
		ID:          "backend",
		Name:        "Backend",
		Description: "Backend worker",
		Group:       "DevOps",
	}

	// Agents from different groups should not appear in dev's prompt
	otherTmpl := AgentTemplate{
		ID:          "designer",
		Name:        "Designer",
		Description: "Design worker",
		Group:       "Design",
	}

	templates := map[string]AgentTemplate{
		"dev":      devTmpl,
		"frontend": frontendTmpl,
		"backend":  backendTmpl,
		"designer": otherTmpl,
	}

	prompt := buildL2SystemPrompt(devTmpl, templates, nil, "/home/user/.soloqueue/plan", "/home/user/.soloqueue", "explore/", nil, false)

	// Segment 1: user-defined
	if !strings.Contains(prompt, "You are a dev supervisor.") {
		t.Error("L2 prompt should contain user-defined system prompt")
	}

	// Segment 2: Peers in the same group (frontend and backend should be present, designer should not)
	if !strings.Contains(prompt, "Frontend") {
		t.Error("L2 prompt should list peer agent Frontend")
	}
	if !strings.Contains(prompt, "Backend") {
		t.Error("L2 prompt should list peer agent Backend")
	}
	if strings.Contains(prompt, "Designer") {
		t.Error("L2 prompt should NOT list agent from different group")
	}

	// Segment 3: clarification protocol
	if !strings.Contains(prompt, "Resolve missing information from context or tools first") {
		t.Error("L2 prompt should contain clarification rule")
	}
	if !strings.Contains(prompt, "together in one turn, in concise natural language") {
		t.Error("L2 prompt should use concise clarification")
	}
	for _, retired := range []string{"need_clarification", "return a structured clarification request", `"status":`, `"questions":`} {
		if strings.Contains(prompt, retired) {
			t.Errorf("L2 prompt must not inject retired clarification format %q", retired)
		}
	}

	// Segment 3: exploration artifacts
	if !strings.Contains(prompt, "exploration artifacts at explore//<task-slug>.md") {
		t.Error("L2 prompt should contain the explore directory path")
	}
	if !strings.Contains(prompt, "same-day artifact") {
		t.Error("L2 prompt should mention same-day reuse")
	}
}

// ─── L2/L3 Enforced Directives: "Plan Before Action" rule tests ───────────

func TestL2Directives_ContainsPlanContract(t *testing.T) {
	for _, required := range []string{"# Plans", "PLAN_REVIEW_REQUIRED", "Plan <path> approved", "run in parallel"} {
		if !strings.Contains(prompt.L2Directives, required) {
			t.Errorf("L2 directives missing %q", required)
		}
	}
}

func TestSharedAgentRules_ContainsExplorePlaceholders(t *testing.T) {
	for _, placeholder := range []string{"{{EXPLORE_DIR}}", "{{PLAN_DIR}}"} {
		if !strings.Contains(prompt.SharedAgentRules, placeholder) {
			t.Errorf("SharedAgentRules should contain %q placeholder", placeholder)
		}
	}
}

func TestL3Directives_ContainsWorkerContract(t *testing.T) {
	for _, required := range []string{"Follow a supplied plan", "keep its task status current", "report options to the leader"} {
		if !strings.Contains(prompt.L3Directives, required) {
			t.Errorf("L3 directives missing %q", required)
		}
	}
	if strings.Contains(prompt.L3Directives, "# Skill") {
		t.Error("worker directives must not duplicate the shared Skill policy")
	}
}

func TestL2Directives_UseSharedSkillPolicy(t *testing.T) {
	if strings.Contains(prompt.L2Directives, "Execution Ownership and Delegation") {
		t.Error("supervisor directives must not repeat the shared delegation policy")
	}
	if !strings.Contains(prompt.L2Directives, "name the Skill and step") {
		t.Error("supervisor handoff must carry Skill and step through delegation")
	}
}

func TestBuildSystemPromptsSkillInjectionBoundaries(t *testing.T) {
	l2 := buildL2SystemPrompt(AgentTemplate{ID: "leader", Name: "Leader", IsLeader: true}, nil, nil, "/plan", "/work", "/explore", nil, false)
	l3 := buildL3SystemPrompt(AgentTemplate{ID: "worker", Name: "Worker"}, nil, "/plan", "/work", "/explore")
	if !strings.Contains(l2, "visible Worker from your own Team") || !strings.Contains(l2, "visible peer Team") || !strings.Contains(l2, "dynamic Worker only when no suitable Worker or peer Team exists") {
		t.Error("L2 prompt should receive the supervisor target-order policy")
	}
	if strings.Count(l2, "name the Skill and step") != 1 {
		t.Error("L2 prompt should receive the supervisor Skill handoff contract once")
	}
	if strings.Contains(l3, "name the Skill and step") {
		t.Error("L3 prompt must not receive the supervisor-only Skill handoff contract")
	}
	for name, got := range map[string]string{"L2": l2, "L3": l3} {
		t.Run(name, func(t *testing.T) {
			if strings.Count(got, "- Skills: before the work") != 1 {
				t.Error("assembled prompt must inject the shared Skill rule exactly once")
			}
			for _, required := range []string{
				"If one clearly applies and its instructions are not already loaded, invoke it first",
				"follow the supplied instructions without restarting it",
				"do not invent Skill IDs or load overlapping Skills",
			} {
				if !strings.Contains(got, required) {
					t.Errorf("assembled prompt missing shared Skill requirement %q", required)
				}
			}
			for _, forbidden := range []string{
				"# Skill Selection",
				"# Skill Execution for Workers",
				"SKILL INSTANCE:", "SKILL STEP:", "STANDALONE:",
				"do not invoke another Skill",
				"follow its full SOP",
				"Invoking the Skill tool is cheap",
			} {
				if strings.Contains(got, forbidden) {
					t.Errorf("assembled prompt retains conflicting Skill instruction %q", forbidden)
				}
			}
		})
	}
}

func TestL2L3Directives_OmitSkillManagement(t *testing.T) {
	checks := []struct {
		name string
		text string
	}{
		{"L2", prompt.L2Directives},
		{"L3", prompt.L3Directives},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			for _, forbidden := range []string{
				"# Skill Management",
				"Use ClawHub directly for Skill search, installation, update, or removal",
				"report its Skill ID",
			} {
				if strings.Contains(check.text, forbidden) {
					t.Errorf("%s directives must not contain Skill management rule %q", check.name, forbidden)
				}
			}
		})
	}
}

func TestBuildL2L3SystemPrompts_OmitSkillManagementRules(t *testing.T) {
	l2 := buildL2SystemPrompt(
		AgentTemplate{ID: "leader", Name: "Leader", IsLeader: true, Group: "team"},
		nil,
		nil,
		"/work/plan",
		"/work",
		"/work/explore",
		nil,
		false,
	)
	l3 := buildL3SystemPrompt(
		AgentTemplate{ID: "worker", Name: "Worker"},
		nil,
		"/work/plan",
		"/work",
		"/work/explore",
	)
	for name, got := range map[string]string{"L2": l2, "L3": l3} {
		t.Run(name, func(t *testing.T) {
			for _, forbidden := range []string{
				"# Skill Management",
				"Use ClawHub directly for Skill search, installation, update, or removal",
				"report its Skill ID and requirement to the caller",
			} {
				if strings.Contains(got, forbidden) {
					t.Errorf("%s system prompt must not contain Skill management rule %q", name, forbidden)
				}
			}
		})
	}
}

func TestBuildL2L3SystemPromptsHideRuntimeArchitecture(t *testing.T) {
	l2 := buildL2SystemPrompt(
		AgentTemplate{ID: "leader", Name: "Leader", IsLeader: true, Group: "team"},
		nil, nil, "/work/plan", "/work", "/work/explore", nil, false,
	)
	l3 := buildL3SystemPrompt(AgentTemplate{ID: "worker", Name: "Worker"}, nil, "/work/plan", "/work", "/work/explore")
	for name, got := range map[string]string{"team": l2, "worker": l3} {
		t.Run(name, func(t *testing.T) {
			for _, forbidden := range []string{"L1", "L2", "L3", "orchestrator", "Orchestrator", "dispatch_id", "root_dispatch_id", "parent_dispatch_id", "agent_instance_id", "run_id"} {
				if strings.Contains(got, forbidden) {
					t.Errorf("%s system prompt exposes runtime architecture %q", name, forbidden)
				}
			}
		})
	}
}

// ─── buildL2SystemPrompt / buildL3SystemPrompt: plan-related tests ────────

func TestBuildL2SystemPrompt_ContainsExploreDirPath(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	templates := map[string]AgentTemplate{
		"dev": devTmpl,
	}

	groups := map[string]prompt.GroupFile{}

	exploreDir := "explore/"
	prompt := buildL2SystemPrompt(devTmpl, templates, groups, "", "/home/user/.soloqueue", exploreDir, nil, false)

	// Verify L2 prompt contains explore directory path
	if !strings.Contains(prompt, "explore/") {
		t.Errorf("L2 prompt should contain explore directory path %q", exploreDir)
	}
}

func TestBuildL2SystemPrompt_EmptyPlanDir(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	templates := map[string]AgentTemplate{
		"dev": devTmpl,
	}

	groups := map[string]prompt.GroupFile{}

	prompt := buildL2SystemPrompt(devTmpl, templates, groups, "", "/home/user/.soloqueue", "explore/", nil, false)

	// When planDir is empty, plan-related rules should not appear
	if strings.Contains(prompt, "MANDATORY Plan Before Execution") {
		t.Error("L2 prompt should not contain 'MANDATORY Plan Before Execution' when planDir is empty")
	}
	if strings.Contains(prompt, "{{PLAN_DIR}}") {
		t.Error("L2 prompt should not contain unreplaced {{PLAN_DIR}} placeholder")
	}

	// exploration artifacts should still be present even when planDir is empty
	if !strings.Contains(prompt, "exploration artifacts at explore//<task-slug>.md") {
		t.Error("L2 prompt should contain exploration artifacts rule even when planDir is empty")
	}
	if !strings.Contains(prompt, "explore/") {
		t.Error("L2 prompt should contain explore directory path even when planDir is empty")
	}
}

func TestBuildL2SystemPrompt_ContainsDesignDocumentStructure(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	templates := map[string]AgentTemplate{
		"dev": devTmpl,
	}

	groups := map[string]prompt.GroupFile{}

	planDir := "/home/user/.soloqueue/plan"
	prompt := buildL2SystemPrompt(devTmpl, templates, groups, planDir, "/home/user/.soloqueue", "explore/", nil, false)

	// Verify Tasks structure convention is reflected in L2 prompt
	if !strings.Contains(prompt, "Tasks") {
		t.Error("L2 prompt should contain 'Tasks' in checklist structure")
	}
}

func TestBuildL2SystemPrompt_DeterministicCapabilityOrder(t *testing.T) {
	leader := AgentTemplate{
		ID:       "leader",
		Name:     "Leader",
		IsLeader: true,
		Group:    "core",
	}
	templates := map[string]AgentTemplate{
		"worker-z": {
			ID:          "worker-z",
			Name:        "Zeta Worker",
			Description: "zeta",
			Group:       "core",
		},
		"peer-z": {
			ID:          "peer-z",
			Name:        "Zeta Peer",
			Description: "zeta peer",
			IsLeader:    true,
			Group:       "other",
		},
		"leader": leader,
		"same-group-peer": {
			ID:          "same-group-peer",
			Name:        "Same Group Peer",
			Description: "must stay hidden from this supervisor",
			IsLeader:    true,
			Group:       "core",
		},
		"worker-a": {
			ID:          "worker-a",
			Name:        "Alpha Worker",
			Description: "alpha",
			Group:       "core",
		},
		"peer-a": {
			ID:          "peer-a",
			Name:        "Alpha Peer",
			Description: "alpha peer",
			IsLeader:    true,
			Group:       "other",
		},
	}
	projectAgents := []AgentTemplate{{
		ID:          "worker-z",
		Name:        "Project Zeta Worker",
		Description: "project override",
	}}

	var baseline string
	for i := 0; i < 20; i++ {
		got := buildL2SystemPrompt(leader, templates, nil, "", "/work", "/explore", projectAgents, false)
		if i == 0 {
			baseline = got
			continue
		}
		if got != baseline {
			t.Fatalf("buildL2SystemPrompt produced different output on iteration %d", i)
		}
	}

	alphaWorker := strings.Index(baseline, "- **Alpha Worker** (target=worker-a): alpha")
	zetaWorker := strings.Index(baseline, "- **Project Zeta Worker** (target=worker-z): project override")
	if alphaWorker == -1 || zetaWorker == -1 || alphaWorker >= zetaWorker {
		t.Errorf("workers are not ordered by ID: alpha=%d zeta=%d", alphaWorker, zetaWorker)
	}
	if strings.Contains(baseline, "Zeta Worker**: zeta") {
		t.Error("project-level worker should override the global worker with the same ID")
	}

	alphaPeer := strings.Index(baseline, "- **Alpha Peer** (target=peer-a): alpha peer")
	zetaPeer := strings.Index(baseline, "- **Zeta Peer** (target=peer-z): zeta peer")
	if alphaPeer == -1 || zetaPeer == -1 || alphaPeer >= zetaPeer {
		t.Errorf("peer leaders are not ordered by ID: alpha=%d zeta=%d", alphaPeer, zetaPeer)
	}
	if strings.Contains(baseline, "Same Group Peer") {
		t.Error("same-team leader should not be visible as a peer Team")
	}
}

func TestBuildL2SystemPrompt_StableFrameworkPrefixPrecedesDynamicCatalog(t *testing.T) {
	leader := AgentTemplate{ID: "leader", Name: "Leader", IsLeader: true, Group: "core"}
	withWorker := map[string]AgentTemplate{
		"leader": leader,
		"worker": {ID: "worker", Name: "Worker", Description: "first description", Group: "core"},
	}
	changedWorker := map[string]AgentTemplate{
		"leader": leader,
		"worker": {ID: "worker", Name: "Worker", Description: "changed description", Group: "core"},
	}
	first := buildL2SystemPrompt(leader, withWorker, nil, "/plan", "/work", "/explore", nil, false)
	second := buildL2SystemPrompt(leader, changedWorker, nil, "/plan", "/work", "/explore", nil, false)
	marker := "# Available Workers\n"
	firstMarker := strings.Index(first, marker)
	secondMarker := strings.Index(second, marker)
	if firstMarker < 0 || secondMarker < 0 {
		t.Fatal("expected dynamic worker catalog in both prompts")
	}
	framework := strings.Index(first, "# Rules\n")
	if framework < 0 || framework > firstMarker {
		t.Fatalf("framework contract should precede dynamic worker catalog: framework=%d workers=%d", framework, firstMarker)
	}
	if first[:firstMarker] != second[:secondMarker] {
		t.Fatal("changing dynamic worker metadata should not change the stable prompt prefix")
	}
}

func TestBuildL3SystemPrompt_ContainsFollowThePlanRule(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}

	planDir := "/home/user/.soloqueue/plan"
	prompt := buildL3SystemPrompt(tmpl, nil, planDir, "/home/user/.soloqueue", "explore/")

	// Verify L3 prompt contains "Follow the Plan" rule
	if !strings.Contains(prompt, "Follow a supplied plan") {
		t.Error("L3 prompt should contain the worker plan rule")
	}

	// Verify L3 prompt contains the exploration artifact rule
	if !strings.Contains(prompt, "exploration artifacts at explore//<task-slug>.md") {
		t.Error("L3 prompt should contain exploration artifacts rule")
	}
	if !strings.Contains(prompt, "same-day artifact") {
		t.Error("L3 prompt should mention same-day reuse")
	}
}

func TestBuildL3SystemPrompt_ContainsExploreDirPath(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}

	exploreDir := "explore/"
	prompt := buildL3SystemPrompt(tmpl, nil, "", "/home/user/.soloqueue", exploreDir)

	// Verify L3 prompt contains explore directory path
	if !strings.Contains(prompt, "explore/") {
		t.Errorf("L3 prompt should contain explore directory path, got: %s", prompt)
	}
}

func TestBuildL3SystemPrompt_EmptyPlanDir(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}

	prompt := buildL3SystemPrompt(tmpl, nil, "", "/home/user/.soloqueue", "explore/")

	// When planDir is empty, unreplaced placeholders should not appear
	if strings.Contains(prompt, "{{PLAN_DIR}}") {
		t.Error("L3 prompt should not contain unreplaced {{PLAN_DIR}} placeholder")
	}

	// exploration artifacts should still be present even when planDir is empty
	if !strings.Contains(prompt, "exploration artifacts at explore//<task-slug>.md") {
		t.Error("L3 prompt should contain exploration artifacts rule even when planDir is empty")
	}
	if !strings.Contains(prompt, "explore/") {
		t.Error("L3 prompt should contain explore directory path even when planDir is empty")
	}
}

func TestBuildL3SystemPrompt_ContainsDesignDocumentStructure(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}

	planDir := "/home/user/.soloqueue/plan"
	prompt := buildL3SystemPrompt(tmpl, nil, planDir, "/home/user/.soloqueue", "explore/")

	// Verify Tasks structure convention is reflected in L3 prompt
	if !strings.Contains(prompt, "Tasks") {
		t.Error("L3 prompt should contain 'Tasks' in checklist structure")
	}
}

func TestBuildL2SystemPrompt_PermanentMemory(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	templates := map[string]AgentTemplate{"dev": devTmpl}
	groups := map[string]prompt.GroupFile{}

	prompt := buildL2SystemPrompt(devTmpl, templates, groups, "/plan", "/workdir", "/explore", nil, true)

	if !strings.Contains(prompt, "Memory Tools") {
		t.Error("L2 prompt should contain memory tools when permanent memory is enabled")
	}
	if !strings.Contains(prompt, "RecallMemory") {
		t.Error("L2 prompt should mention RecallMemory tool")
	}
	if !strings.Contains(prompt, "Remember") {
		t.Error("L2 prompt should mention Remember tool")
	}
	if !strings.Contains(prompt, "Use recalled memory only when prior context materially helps") {
		t.Error("L2 prompt should describe selective memory recall")
	}
	if strings.Contains(prompt, "ALWAYS call first") || strings.Contains(prompt, "EVERY non-trivial task") {
		t.Error("L2 prompt should not require memory recall for every task")
	}
}

func TestBuildL2SystemPrompt_DoesNotAdvertiseScheduling(t *testing.T) {
	devTmpl := AgentTemplate{ID: "dev", Name: "Dev", IsLeader: true, Group: "DevOps"}
	prompt := buildL2SystemPrompt(devTmpl, map[string]AgentTemplate{"dev": devTmpl}, nil, "/plan", "/workdir", "/explore", nil, false)

	for _, forbidden := range []string{"# Cron Jobs", "create_cron_job", "list_cron_jobs", "update_cron_job", "delete_cron_job"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("L2 prompt must not advertise scheduling capability %q", forbidden)
		}
	}
}

func TestBuildL2SystemPrompt_NoPermanentMemory(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	templates := map[string]AgentTemplate{"dev": devTmpl}
	groups := map[string]prompt.GroupFile{}

	prompt := buildL2SystemPrompt(devTmpl, templates, groups, "/plan", "/workdir", "/explore", nil, false)

	if strings.Contains(prompt, "Long-Term Memory") {
		t.Error("L2 prompt should NOT contain Long-Term Memory section when permanent memory is disabled")
	}
}

func TestBuildL3SystemPrompt_NeverAdvertisesPermanentMemory(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}

	prompt := buildL3SystemPrompt(tmpl, nil, "/plan", "/workdir", "/explore")

	if strings.Contains(prompt, "Long-Term Memory") {
		t.Error("L3 prompt must not contain Long-Term Memory section")
	}
	if strings.Contains(prompt, "RecallMemory") || strings.Contains(prompt, "Remember") {
		t.Error("L3 prompt must not advertise durable-memory tools")
	}
}

func TestBuildSystemPrompt_LSPToolAwareness(t *testing.T) {
	devWithLSP := AgentTemplate{
		ID:         "dev",
		Name:       "Dev",
		IsLeader:   true,
		MCPServers: []string{"builtin-lsp"},
	}
	devWithoutLSP := AgentTemplate{
		ID:         "dev",
		Name:       "Dev",
		IsLeader:   true,
		MCPServers: []string{"other-mcp"},
	}

	templates := map[string]AgentTemplate{"dev": devWithLSP}
	groups := map[string]prompt.GroupFile{}

	promptWithLSP := buildL2SystemPrompt(devWithLSP, templates, groups, "/plan", "/workdir", "/explore", nil, false)
	if !strings.Contains(promptWithLSP, "# Code Navigation") {
		t.Error("L2 prompt should contain LSP section when builtin-lsp is in MCPServers")
	}

	promptWithoutLSP := buildL2SystemPrompt(devWithoutLSP, templates, groups, "/plan", "/workdir", "/explore", nil, false)
	if strings.Contains(promptWithoutLSP, "# Code Navigation") {
		t.Error("L2 prompt should NOT contain LSP section when builtin-lsp is omitted from MCPServers")
	}

	workerWithLSP := buildL3SystemPrompt(devWithLSP, groups, "/plan", "/workdir", "/explore")
	if !strings.Contains(workerWithLSP, "# Code Navigation") {
		t.Error("L3 prompt should contain LSP section when builtin-lsp is in MCPServers")
	}

	workerWithoutLSP := buildL3SystemPrompt(devWithoutLSP, groups, "/plan", "/workdir", "/explore")
	if strings.Contains(workerWithoutLSP, "# Code Navigation") {
		t.Error("L3 prompt should NOT contain LSP section when builtin-lsp is omitted from MCPServers")
	}
}

func TestBuildL3SystemPrompt_NoDurableMemoryTools(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}
	prompt := buildL3SystemPrompt(tmpl, nil, "/plan", "/workdir", "/explore")
	if strings.Contains(prompt, "Remember") || strings.Contains(prompt, "RecallMemory") {
		t.Error("L3 prompt must not mention durable-memory tools")
	}
}

func TestBuildL3SystemPrompt_NoPermanentMemory(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}

	prompt := buildL3SystemPrompt(tmpl, nil, "/plan", "/workdir", "/explore")

	if strings.Contains(prompt, "Long-Term Memory") {
		t.Error("L3 prompt should NOT contain Long-Term Memory section when permanent memory is disabled")
	}
}

// ─── loadProjectResources tests ──────────────────────────────────────

func TestLoadProjectResources_TemporaryWorkspaceIsNotAProject(t *testing.T) {
	workDir := t.TempDir()
	f := &DefaultFactory{workDir: workDir}
	for _, tc := range []struct {
		name string
		dir  string
		load bool
	}{
		{"workspace root", filepath.Join(workDir, "workspace"), false},
		{"team workspace", filepath.Join(workDir, "workspace", "engineering"), false},
		{"nested workspace", filepath.Join(workDir, "workspace", "engineering", "scratch"), false},
		{"similar prefix project", filepath.Join(workDir, "workspace-project"), true},
		{"explicit project", t.TempDir(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"AGENTS.md":                     "Temporary workspace instructions must not be injected.",
				"CLAUDE.md":                     "Temporary workspace fallback must not be injected.",
				".claude/agents/worker.md":      "---\nname: local-worker\ndescription: Local worker\n---\nLocal worker instructions.",
				".claude/skills/local/SKILL.md": "---\nname: local\ndescription: Local skill\n---\nLocal skill instructions.",
				".claude/mcp.json":              `{"mcpServers":{"local":{"command":"local-command","enabled":true}}}`,
			}
			for name, content := range files {
				path := filepath.Join(tc.dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			res := f.loadProjectResources(tc.dir)
			if tc.load {
				if res.projectPrompt == "" || len(res.agents) != 1 || len(res.skills) != 1 || res.mcpCfg == nil {
					t.Fatal("explicit project must retain its project resources")
				}
			} else if res.projectPrompt != "" || len(res.agents) != 0 || len(res.skills) != 0 || res.mcpCfg != nil {
				t.Fatal("temporary workspace must not automatically load any project resources")
			}
		})
	}
	t.Run("workspace alias", func(t *testing.T) {
		alias := filepath.Join(t.TempDir(), "scratch-alias")
		if err := os.Symlink(filepath.Join(workDir, "workspace"), alias); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		res := f.loadProjectResources(alias)
		if res.projectPrompt != "" || len(res.agents) != 0 || len(res.skills) != 0 || res.mcpCfg != nil {
			t.Fatal("workspace alias must not automatically load project resources")
		}
	})
}

func TestDefaultFactory_ProjectInstructionsStartAsUserInput(t *testing.T) {
	projectDir := t.TempDir()
	const rules = "Project-specific rule: preserve the public API."
	if err := os.WriteFile(filepath.Join(projectDir, "AGENTS.md"), []byte(rules), 0644); err != nil {
		t.Fatal(err)
	}
	factory := NewDefaultFactory(NewRegistry(nil), &agenttest.FakeLLM{}, tools.Config{}, nil)
	a, cw, err := factory.Create(t.Context(), AgentTemplate{ID: "project-agent", IsLeader: true}, projectDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop(time.Second) })
	if strings.Contains(a.Def.SystemPrompt, rules) {
		t.Fatal("project instructions must not be part of the system prompt")
	}
	if cw.Len() != 2 {
		t.Fatalf("context has %d messages, want system and initial user input", cw.Len())
	}
	initial, _ := cw.MessageAt(1)
	if initial.Role != ctxwin.RoleUser || !strings.Contains(initial.Content, rules) {
		t.Fatalf("initial project input = %+v", initial)
	}
	cw.Push(ctxwin.RoleUser, "first task")
	cw.Push(ctxwin.RoleAssistant, "done")
	cw.Push(ctxwin.RoleUser, "follow-up")
	count := 0
	for i := 0; i < cw.Len(); i++ {
		msg, _ := cw.MessageAt(i)
		if strings.Contains(msg.Content, rules) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("project instructions appear %d times, want once", count)
	}
}

func TestDefaultFactory_ProjectInstructionsReachIsolatedWorkerAsUserInput(t *testing.T) {
	projectDir := t.TempDir()
	const rules = "Worker rule: use the project test command."
	if err := os.WriteFile(filepath.Join(projectDir, "AGENTS.md"), []byte(rules), 0644); err != nil {
		t.Fatal(err)
	}
	requests := make(chan llmtypes.LLMRequest, 2)
	fake := &agenttest.FakeLLM{Responses: []string{"done"}, Hook: func(req llmtypes.LLMRequest) { requests <- req }}
	factory := NewDefaultFactory(NewRegistry(nil), fake, tools.Config{}, nil)
	a, _, err := factory.Create(t.Context(), AgentTemplate{ID: "worker"}, projectDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop(time.Second) })
	for _, task := range []string{"first task", "independent task"} {
		if _, err := a.Ask(t.Context(), task); err != nil {
			t.Fatal(err)
		}
		req := <-requests
		if len(req.Messages) != 3 || req.Messages[0].Role != "system" || strings.Contains(req.Messages[0].Content, rules) ||
			req.Messages[1].Role != "user" || !strings.Contains(req.Messages[1].Content, rules) ||
			req.Messages[2].Role != "user" || req.Messages[2].Content != task {
			t.Fatalf("isolated worker must receive system, project user input, task: %+v", req.Messages)
		}
	}
}

func TestLoadProjectResources_AGENTSMD(t *testing.T) {
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "AGENTS.md"), []byte("# Project Rules\nAlways write tests."), 0644); err != nil {
		t.Fatal(err)
	}

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if res.projectPrompt == "" {
		t.Fatal("projectPrompt should not be empty when AGENTS.md exists")
	}
	if !strings.Contains(res.projectPrompt, "AGENTS.md") {
		t.Error("projectPrompt should reference AGENTS.md")
	}
	if !strings.Contains(res.projectPrompt, "Always write tests.") {
		t.Error("projectPrompt should contain AGENTS.md content")
	}
}

func TestLoadProjectResources_CLAUDEMDFallback(t *testing.T) {
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "CLAUDE.md"), []byte("# Claude Rules\nUse Go."), 0644); err != nil {
		t.Fatal(err)
	}

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if res.projectPrompt == "" {
		t.Fatal("projectPrompt should not be empty when CLAUDE.md exists")
	}
	if !strings.Contains(res.projectPrompt, "CLAUDE.md") {
		t.Error("projectPrompt should reference CLAUDE.md")
	}
	if !strings.Contains(res.projectPrompt, "Use Go.") {
		t.Error("projectPrompt should contain CLAUDE.md content")
	}
}

func TestLoadProjectResources_AGENTSMDTakesPrecedence(t *testing.T) {
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "AGENTS.md"), []byte("AGENTS content"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "CLAUDE.md"), []byte("CLAUDE content"), 0644); err != nil {
		t.Fatal(err)
	}

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if !strings.Contains(res.projectPrompt, "AGENTS content") {
		t.Error("AGENTS.md should take precedence over CLAUDE.md")
	}
	if strings.Contains(res.projectPrompt, "CLAUDE content") {
		t.Error("CLAUDE.md content should not appear when AGENTS.md exists")
	}
}

func TestLoadProjectResources_ProjectAgents(t *testing.T) {
	projectDir := t.TempDir()
	agentsDir := filepath.Join(projectDir, ".claude", "agents")
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		t.Fatal(err)
	}

	agentMD := `---
name: project-worker
description: Project-specific worker
---
You are a project worker.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "worker.md"), []byte(agentMD), 0644); err != nil {
		t.Fatal(err)
	}

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if len(res.agents) != 1 {
		t.Fatalf("expected 1 project agent, got %d", len(res.agents))
	}
	if res.agents[0].ID != "project-worker" {
		t.Errorf("agent ID = %q, want %q", res.agents[0].ID, "project-worker")
	}
}

func TestLoadProjectResources_ProjectSkills(t *testing.T) {
	projectDir := t.TempDir()
	skillDir := filepath.Join(projectDir, ".claude", "skills", "deploy")
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}

	skillMD := `---
name: deploy
description: Deploy to production
---
# Deploy Skill
Deploy the project.
`
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMD), 0644); err != nil {
		t.Fatal(err)
	}

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if len(res.skills) != 1 {
		t.Fatalf("expected 1 project skill, got %d", len(res.skills))
	}
	if res.skills[0].ID != "deploy" {
		t.Errorf("skill ID = %q, want %q", res.skills[0].ID, "deploy")
	}
}

func TestLoadProjectResources_ProjectMCPConfig(t *testing.T) {
	projectDir := t.TempDir()
	claudeDir := filepath.Join(projectDir, ".claude")
	if err := os.MkdirAll(claudeDir, 0755); err != nil {
		t.Fatal(err)
	}

	mcpJSON := `{
  "mcpServers": {
    "project-db": {
      "command": "npx",
      "args": ["db-mcp"],
      "enabled": true
    }
  }
}`
	if err := os.WriteFile(filepath.Join(claudeDir, "mcp.json"), []byte(mcpJSON), 0644); err != nil {
		t.Fatal(err)
	}

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if res.mcpCfg == nil {
		t.Fatal("mcpCfg should not be nil when .claude/mcp.json exists")
	}
	if len(res.mcpCfg.Servers) != 1 {
		t.Fatalf("expected 1 MCP server, got %d", len(res.mcpCfg.Servers))
	}
	if res.mcpCfg.Servers[0].Name != "project-db" {
		t.Errorf("server name = %q, want %q", res.mcpCfg.Servers[0].Name, "project-db")
	}
}

func TestLoadProjectResources_EmptyProjectDir(t *testing.T) {
	projectDir := t.TempDir()

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if len(res.agents) != 0 {
		t.Errorf("expected 0 agents, got %d", len(res.agents))
	}
	if len(res.skills) != 0 {
		t.Errorf("expected 0 skills, got %d", len(res.skills))
	}
	if res.mcpCfg != nil {
		t.Error("mcpCfg should be nil when no .claude/mcp.json")
	}
	if res.projectPrompt != "" {
		t.Error("projectPrompt should be empty when no AGENTS.md/CLAUDE.md")
	}
}

func TestLoadProjectResources_AllResources(t *testing.T) {
	projectDir := t.TempDir()
	claudeDir := filepath.Join(projectDir, ".claude")
	agentsDir := filepath.Join(claudeDir, "agents")
	skillDir := filepath.Join(claudeDir, "skills", "test-skill")
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skillDir, 0755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(projectDir, "AGENTS.md"), []byte("Project rules"), 0644); err != nil {
		t.Fatal(err)
	}

	agentMD := `---
name: proj-worker
description: A project worker
---
You work on this project.
`
	if err := os.WriteFile(filepath.Join(agentsDir, "worker.md"), []byte(agentMD), 0644); err != nil {
		t.Fatal(err)
	}

	skillMD := `---
name: test-skill
description: Test skill
---
# Test
`
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMD), 0644); err != nil {
		t.Fatal(err)
	}

	mcpJSON := `{
  "mcpServers": {
    "proj-mcp": {
      "command": "npx",
      "args": ["proj-mcp-server"],
      "enabled": true
    }
  }
}`
	if err := os.WriteFile(filepath.Join(claudeDir, "mcp.json"), []byte(mcpJSON), 0644); err != nil {
		t.Fatal(err)
	}

	f := &DefaultFactory{}
	res := f.loadProjectResources(projectDir)

	if res.projectPrompt == "" {
		t.Error("projectPrompt should not be empty")
	}
	if len(res.agents) != 1 {
		t.Errorf("expected 1 agent, got %d", len(res.agents))
	}
	if len(res.skills) != 1 {
		t.Errorf("expected 1 skill, got %d", len(res.skills))
	}
	if res.mcpCfg == nil {
		t.Error("mcpCfg should not be nil")
	}
}

// ─── visibleWorkers tests ──────────────────────────────────────

func TestVisibleWorkers_SameGroupOnly(t *testing.T) {
	f := &DefaultFactory{
		templates: map[string]AgentTemplate{
			"leader":   {ID: "leader", Group: "DevOps", IsLeader: true},
			"backend":  {ID: "backend", Group: "DevOps", IsLeader: false},
			"frontend": {ID: "frontend", Group: "DevOps", IsLeader: false},
			"designer": {ID: "designer", Group: "Design", IsLeader: false},
		},
	}

	leader := f.templates["leader"]
	workers := visibleWorkers(f.templates, leader, nil)

	if len(workers) != 2 {
		t.Fatalf("expected 2 workers, got %d", len(workers))
	}

	found := map[string]bool{}
	for _, w := range workers {
		found[w.ID] = true
	}
	if !found["backend"] || !found["frontend"] {
		t.Errorf("expected backend and frontend, got %v", found)
	}
	if found["designer"] {
		t.Error("designer from different group should not be visible")
	}
}

func TestVisibleWorkers_ExcludesSelfAndLeaders(t *testing.T) {
	f := &DefaultFactory{
		templates: map[string]AgentTemplate{
			"leader":  {ID: "leader", Group: "DevOps", IsLeader: true},
			"leader2": {ID: "leader2", Group: "DevOps", IsLeader: true},
			"worker":  {ID: "worker", Group: "DevOps", IsLeader: false},
		},
	}

	leader := f.templates["leader"]
	workers := visibleWorkers(f.templates, leader, nil)

	if len(workers) != 1 {
		t.Fatalf("expected 1 worker, got %d", len(workers))
	}
	if workers[0].ID != "worker" {
		t.Errorf("expected worker, got %q", workers[0].ID)
	}
}

func TestVisibleWorkers_ProjectAgentsOverrideGlobal(t *testing.T) {
	f := &DefaultFactory{
		templates: map[string]AgentTemplate{
			"leader":   {ID: "leader", Group: "DevOps", IsLeader: true},
			"backend":  {ID: "backend", Group: "DevOps", IsLeader: false, Description: "global backend"},
			"frontend": {ID: "frontend", Group: "DevOps", IsLeader: false},
		},
	}

	projectAgents := []AgentTemplate{
		{ID: "backend", Group: "DevOps", IsLeader: false, Description: "project backend"},
		{ID: "new-worker", Group: "DevOps", IsLeader: false, Description: "new project worker"},
	}

	leader := f.templates["leader"]
	workers := visibleWorkers(f.templates, leader, projectAgents)

	if len(workers) != 3 {
		t.Fatalf("expected 3 workers, got %d", len(workers))
	}

	byID := map[string]AgentTemplate{}
	for _, w := range workers {
		byID[w.ID] = w
	}

	if byID["backend"].Description != "project backend" {
		t.Errorf("project backend should override global, got %q", byID["backend"].Description)
	}
	if _, ok := byID["new-worker"]; !ok {
		t.Error("new project worker should be visible")
	}
	if _, ok := byID["frontend"]; !ok {
		t.Error("global frontend should still be visible")
	}
}

func TestVisibleWorkers_ProjectAgentExcludesSelfAndLeaders(t *testing.T) {
	f := &DefaultFactory{
		templates: map[string]AgentTemplate{
			"leader": {ID: "leader", Group: "DevOps", IsLeader: true},
		},
	}

	projectAgents := []AgentTemplate{
		{ID: "leader", Group: "DevOps", IsLeader: false, Description: "project leader override"},
		{ID: "proj-leader", Group: "DevOps", IsLeader: true, Description: "project leader"},
		{ID: "proj-worker", Group: "DevOps", IsLeader: false, Description: "project worker"},
	}

	leader := f.templates["leader"]
	workers := visibleWorkers(f.templates, leader, projectAgents)

	if len(workers) != 1 {
		t.Fatalf("expected 1 worker, got %d", len(workers))
	}
	if workers[0].ID != "proj-worker" {
		t.Errorf("expected proj-worker, got %q", workers[0].ID)
	}
}

func TestVisibleWorkers_EmptyGroup(t *testing.T) {
	f := &DefaultFactory{
		templates: map[string]AgentTemplate{
			"lone": {ID: "lone", Group: "", IsLeader: false},
		},
	}

	lone := f.templates["lone"]
	workers := visibleWorkers(f.templates, lone, nil)

	if len(workers) != 0 {
		t.Errorf("expected 0 workers for empty group, got %d", len(workers))
	}
}

// ─── Skills merge tests (via Create) ──────────────────────────────────────

func TestDefaultFactory_Create_ProjectSkillsOverrideGlobal(t *testing.T) {
	projectDir := t.TempDir()

	globalSkillDir := filepath.Join(t.TempDir(), "global-skills")
	if err := os.MkdirAll(filepath.Join(globalSkillDir, "deploy"), 0755); err != nil {
		t.Fatal(err)
	}
	globalSkillMD := `---
name: deploy
description: Global deploy skill
---
# Global Deploy
`
	if err := os.WriteFile(filepath.Join(globalSkillDir, "deploy", "SKILL.md"), []byte(globalSkillMD), 0644); err != nil {
		t.Fatal(err)
	}

	projectSkillDir := filepath.Join(projectDir, ".claude", "skills")
	if err := os.MkdirAll(filepath.Join(projectSkillDir, "deploy"), 0755); err != nil {
		t.Fatal(err)
	}
	projectSkillMD := `---
name: deploy
description: Project deploy skill
---
# Project Deploy
`
	if err := os.WriteFile(filepath.Join(projectSkillDir, "deploy", "SKILL.md"), []byte(projectSkillMD), 0644); err != nil {
		t.Fatal(err)
	}

	globalSkills, err := skill.LoadSkillsFromDir(globalSkillDir)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir global: %v", err)
	}
	globalReg := skill.NewSkillRegistry()
	for _, s := range globalSkills {
		_ = globalReg.Register(s)
	}

	log, err := logger.System(projectDir, logger.WithConsole(false))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{Responses: []string{"hello"}}

	workDir := t.TempDir()
	factory := NewDefaultFactory(registry, fakeLLM, tools.Config{}, log,
		WithSkillRegistry(globalReg),
		WithWorkDir(workDir),
		WithGroups(map[string]prompt.GroupFile{
			"skill-team": {Frontmatter: prompt.GroupFrontmatter{Name: "skill-team", Skills: []string{"deploy"}, SkillsConfigured: true}},
		}),
	)

	tmpl := AgentTemplate{
		ID:           "skill-agent",
		Name:         "Skill Agent",
		SystemPrompt: "You are a skill agent.",
		Group:        "skill-team",
	}

	agent, _, err := factory.Create(context.Background(), tmpl, projectDir)
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer agent.Stop(time.Second)

	if agent.WorkDir != projectDir {
		t.Errorf("WorkDir = %q, want %q", agent.WorkDir, projectDir)
	}
}

func TestDefaultFactory_Create_WorkDirFallbackGroupWorkspace(t *testing.T) {
	globalWorkDir := t.TempDir()
	expectedWorkspaceDir := filepath.Join(globalWorkDir, "workspace", "DevOps")
	if err := os.MkdirAll(expectedWorkspaceDir, 0755); err != nil {
		t.Fatal(err)
	}
	const scratchRules = "Do not auto-load these temporary workspace instructions."
	if err := os.WriteFile(filepath.Join(expectedWorkspaceDir, "AGENTS.md"), []byte(scratchRules), 0644); err != nil {
		t.Fatal(err)
	}

	log, err := logger.System(globalWorkDir, logger.WithConsole(false))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{Responses: []string{"hello"}}

	factory := NewDefaultFactory(registry, fakeLLM, tools.Config{}, log,
		WithWorkDir(globalWorkDir),
	)

	// Case 1: tmpl has Group, workDir passed to Create is empty
	tmplWithGroup := AgentTemplate{
		ID:           "dev-agent",
		Name:         "Dev Agent",
		SystemPrompt: "You are dev.",
		Group:        "DevOps",
	}
	ag1, cw1, err := factory.Create(context.Background(), tmplWithGroup, "")
	if err != nil {
		t.Fatalf("factory.Create case 1: %v", err)
	}
	defer ag1.Stop(time.Second)

	if ag1.Def.ProjectInstructions != "" || cw1.Len() != 1 {
		t.Fatal("default workspace must not seed project user input")
	}
	if ag1.WorkDir != expectedWorkspaceDir {
		t.Errorf("ag1.WorkDir = %q, want %q", ag1.WorkDir, expectedWorkspaceDir)
	}
	if info, err := os.Stat(expectedWorkspaceDir); err != nil || !info.IsDir() {
		t.Errorf("expected workspace directory %q to be created: %v", expectedWorkspaceDir, err)
	}

	// Case 2: tmpl has Group, workDir passed to Create is the global workDir
	ag2, _, err := factory.Create(context.Background(), tmplWithGroup, globalWorkDir)
	if err != nil {
		t.Fatalf("factory.Create case 2: %v", err)
	}
	defer ag2.Stop(time.Second)

	if ag2.WorkDir != expectedWorkspaceDir {
		t.Errorf("ag2.WorkDir = %q, want %q", ag2.WorkDir, expectedWorkspaceDir)
	}
	if ag2.Def.ProjectInstructions != "" {
		t.Fatal("global work directory fallback must not load scratch instructions")
	}
	// A child inherits the parent's resolved workspace as an explicit path.
	child, childCW, err := factory.Create(t.Context(), AgentTemplate{ID: "child", Group: "DevOps"}, ag1.WorkDir)
	if err != nil {
		t.Fatal(err)
	}
	defer child.Stop(time.Second)
	if child.Def.ProjectInstructions != "" || childCW.Len() != 1 {
		t.Fatal("inherited workspace must not seed project user input")
	}

	// Case 3: tmpl has no Group, workDir passed to Create is empty
	tmplNoGroup := AgentTemplate{
		ID:           "lone-agent",
		Name:         "Lone Agent",
		SystemPrompt: "You are alone.",
		Group:        "",
	}
	ag3, _, err := factory.Create(context.Background(), tmplNoGroup, "")
	if err != nil {
		t.Fatalf("factory.Create case 3: %v", err)
	}
	defer ag3.Stop(time.Second)

	if ag3.WorkDir != globalWorkDir {
		t.Errorf("ag3.WorkDir = %q, want %q", ag3.WorkDir, globalWorkDir)
	}
}

func TestCreateSkillForkAgent_UsesEffectiveWorkDir(t *testing.T) {
	for _, tc := range []struct {
		name    string
		workDir string
	}{
		{name: "l2", workDir: filepath.Join(t.TempDir(), "workspace", "engineering")},
		{name: "l3", workDir: filepath.Join(t.TempDir(), "project")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, err := logger.System(tc.workDir, logger.WithConsole(false))
			if err != nil {
				t.Fatalf("logger.System: %v", err)
			}
			defer log.Close()

			loc, cleanup, err := createSkillForkAgent(
				context.Background(),
				&skill.Skill{ID: tc.name + "-skill"},
				"execute skill",
				"test-model",
				tc.workDir,
				tools.Config{},
				&agenttest.FakeLLM{},
				log,
				"",
			)
			if err != nil {
				t.Fatalf("createSkillForkAgent: %v", err)
			}
			defer cleanup()

			child, ok := loc.(*LocatableAdapter)
			if !ok {
				t.Fatalf("fork locatable type = %T, want *LocatableAdapter", loc)
			}
			if child.Agent.WorkDir != tc.workDir {
				t.Fatalf("fork Agent.WorkDir = %q, want %q", child.Agent.WorkDir, tc.workDir)
			}
		})
	}
}

func TestCreateSkillForkAgent_ExcludesSchedulingTools(t *testing.T) {
	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false), logger.WithFile(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()
	shared, err := sqlitedb.Open(filepath.Join(workDir, "soloqueue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	cronStore := cron.NewDBStore(shared)
	cronScheduler := cron.NewScheduler(cronStore, nil, log)
	defer cronScheduler.Stop()

	loc, cleanup, err := createSkillForkAgent(
		context.Background(),
		&skill.Skill{ID: "fork-skill"},
		"execute skill",
		"test-model",
		workDir,
		// Even a caller config that allows cron management must not leak it.
		tools.Config{CronStore: cronStore, CronScheduler: cronScheduler, ManageCron: true},
		&agenttest.FakeLLM{},
		log,
		"",
	)
	if err != nil {
		t.Fatalf("createSkillForkAgent: %v", err)
	}
	defer cleanup()

	child, ok := loc.(*LocatableAdapter)
	if !ok {
		t.Fatalf("fork locatable type = %T, want *LocatableAdapter", loc)
	}
	for _, name := range []string{"manage_cron", "SubmitCronResult", "SendFile"} {
		if child.Agent.HasTool(name) {
			t.Fatalf("skill fork received %s", name)
		}
	}
	if !child.Agent.HasTool("Read") {
		t.Fatal("skill fork lost its base tools")
	}
}

func TestCreateSkillForkAgent_ContainsSkillManagementRules(t *testing.T) {
	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	loc, cleanup, err := createSkillForkAgent(
		context.Background(),
		&skill.Skill{ID: "fork-skill"},
		"execute skill",
		"test-model",
		workDir,
		tools.Config{},
		&agenttest.FakeLLM{},
		log,
		"",
	)
	if err != nil {
		t.Fatalf("createSkillForkAgent: %v", err)
	}
	defer cleanup()

	child, ok := loc.(*LocatableAdapter)
	if !ok {
		t.Fatalf("fork locatable type = %T, want *LocatableAdapter", loc)
	}
	if !strings.Contains(child.Agent.Def.SystemPrompt, "Use ClawHub directly for Skill search, installation, update, or removal") {
		t.Fatal("Skill Fork prompt should keep Skill management with the assistant")
	}
	if !strings.Contains(child.Agent.Def.SystemPrompt, "report its Skill ID") {
		t.Fatal("Skill Fork prompt should route missing Skills to the caller")
	}
}

func TestCreateSkillForkAgent_BashUsesEffectiveWorkDir(t *testing.T) {
	for _, tc := range []struct {
		name     string
		isLeader bool
	}{
		{name: "l2", isLeader: true},
		{name: "l3", isLeader: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workDir := t.TempDir()
			globalWorkDir := t.TempDir()
			log, err := logger.System(globalWorkDir, logger.WithConsole(false))
			if err != nil {
				t.Fatalf("logger.System: %v", err)
			}
			defer log.Close()

			const skillID = "bash-cwd-skill"
			skillReg := skill.NewSkillRegistry()
			if err := skillReg.Register(&skill.Skill{
				ID:           skillID,
				Context:      "fork",
				AllowedTools: []string{"Bash"},
				Instructions: "execute the requested command",
			}); err != nil {
				t.Fatalf("register skill: %v", err)
			}

			var bashResult string
			command := "pwd"
			if runtime.GOOS == "windows" {
				command = "(Get-Location).Path"
			}
			commandJSON, _ := json.Marshal(map[string]string{"command": command})
			var forkToolNames []string
			fakeLLM := &agenttest.FakeLLM{
				Responses: []string{"fork complete"},
				ToolCallDeltasByTurn: [][]llm.ToolCallDelta{{{
					Index:     0,
					ID:        "bash-cwd-call",
					Name:      "Bash",
					Arguments: string(commandJSON),
				}}},
				FinishByTurn: []llm.FinishReason{llm.FinishToolCalls},
				Hook: func(req llmtypes.LLMRequest) {
					if len(req.Tools) > 0 {
						forkToolNames = make([]string, 0, len(req.Tools))
						for _, tool := range req.Tools {
							forkToolNames = append(forkToolNames, tool.Function.Name)
						}
					}
					for _, message := range req.Messages {
						if message.Role == "tool" && message.Name == "Bash" {
							bashResult = message.Content
						}
					}
				},
			}
			factory := NewDefaultFactory(
				NewRegistry(log),
				fakeLLM,
				tools.Config{},
				log,
				WithWorkDir(globalWorkDir),
				WithSkillRegistry(skillReg),
				WithGroups(map[string]prompt.GroupFile{
					"skill-team": {Frontmatter: prompt.GroupFrontmatter{Name: "skill-team", Skills: []string{skillID}, SkillsConfigured: true}},
				}),
			)
			parent, _, err := factory.Create(context.Background(), AgentTemplate{
				ID:       tc.name + "-agent",
				Name:     tc.name + " agent",
				IsLeader: tc.isLeader,
				Group:    "skill-team",
			}, workDir)
			if err != nil {
				t.Fatalf("factory.Create: %v", err)
			}
			defer parent.Stop(time.Second)

			skillTool, ok := parent.tools.Get("Skill")
			if !ok {
				t.Fatal("parent agent does not expose Skill")
			}
			if _, err := skillTool.Execute(context.Background(), `{"skill":"`+skillID+`","args":"inspect cwd"}`); err != nil {
				t.Fatalf("Skill.Execute: %v", err)
			}
			var result struct {
				Stdout string `json:"stdout"`
			}
			if err := json.Unmarshal([]byte(bashResult), &result); err != nil {
				t.Fatal(err)
			}
			got, gotErr := os.Stat(strings.TrimSpace(result.Stdout))
			want, wantErr := os.Stat(workDir)
			if gotErr != nil || wantErr != nil || !os.SameFile(got, want) {
				t.Fatalf("fork Bash result = %q, want effective workdir %q", bashResult, workDir)
			}
			if len(forkToolNames) != 1 || forkToolNames[0] != "Bash" {
				t.Fatalf("fork tools = %v, want only Bash after filtering", forkToolNames)
			}
		})
	}
}

func TestDefaultFactory_ExistingAgentSeesGlobalSkillReload(t *testing.T) {
	globalDir := t.TempDir()
	skillDir := filepath.Join(globalDir, "dynamic")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill: %v", err)
	}
	path := filepath.Join(skillDir, "SKILL.md")
	writeFactorySkillMD(t, path, "dynamic", "first")

	globalSkills, err := skill.LoadSkillsFromDir(globalDir)
	if err != nil {
		t.Fatalf("LoadSkillsFromDir: %v", err)
	}
	globalReg := skill.NewSkillRegistry()
	for _, s := range globalSkills {
		if err := globalReg.Register(s); err != nil {
			t.Fatalf("register skill: %v", err)
		}
	}

	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	factory := NewDefaultFactory(NewRegistry(log), &agenttest.FakeLLM{}, tools.Config{}, log,
		WithWorkDir(workDir), WithSkillRegistry(globalReg))
	ag, _, err := factory.Create(context.Background(), AgentTemplate{
		ID:   "dynamic-skill-agent",
		Name: "Dynamic Skill Agent",
	}, workDir)
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer ag.Stop(time.Second)

	tool, ok := ag.tools.Get("Skill")
	if !ok {
		t.Fatal("agent does not expose Skill tool")
	}
	result, err := tool.Execute(context.Background(), `{"skill":"dynamic"}`)
	if err != nil || !strings.Contains(result, "first instructions") {
		t.Fatalf("initial Skill execution = %q, err = %v", result, err)
	}

	writeFactorySkillMD(t, path, "dynamic", "second")
	if err := globalReg.Rebuild(map[string]string{"user": globalDir}); err != nil {
		t.Fatalf("reload skill registry: %v", err)
	}
	result, err = tool.Execute(context.Background(), `{"skill":"dynamic"}`)
	if err != nil || !strings.Contains(result, "second instructions") || strings.Contains(result, "first instructions") {
		t.Fatalf("reloaded Skill execution = %q, err = %v", result, err)
	}

	if err := os.RemoveAll(skillDir); err != nil {
		t.Fatalf("remove skill: %v", err)
	}
	if err := globalReg.Rebuild(map[string]string{"user": globalDir}); err != nil {
		t.Fatalf("reload after delete: %v", err)
	}
	result, err = tool.Execute(context.Background(), `{"skill":"dynamic"}`)
	if err != nil || !strings.Contains(result, `skill "dynamic" not found`) {
		t.Fatalf("deleted Skill execution = %q, err = %v", result, err)
	}
}

func TestDefaultFactory_RegistersSkillToolWhenConfiguredSkillIsMissing(t *testing.T) {
	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	factory := NewDefaultFactory(
		NewRegistry(log),
		&agenttest.FakeLLM{},
		tools.Config{},
		log,
		WithWorkDir(workDir),
		WithSkillRegistry(skill.NewSkillRegistry()),
		WithGroups(map[string]prompt.GroupFile{
			"skill-team": {Frontmatter: prompt.GroupFrontmatter{Name: "skill-team", Skills: []string{"not-installed"}, SkillsConfigured: true}},
		}),
	)
	ag, _, err := factory.Create(context.Background(), AgentTemplate{
		ID:    "missing-skill-agent",
		Name:  "Missing Skill Agent",
		Group: "skill-team",
	}, workDir)
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer ag.Stop(time.Second)

	if !ag.HasTool("Skill") {
		t.Fatal("agent should expose Skill tool while a configured skill is missing")
	}
}

func TestDefaultFactory_MissingConfiguredSkillBecomesUsableAfterRegistryReload(t *testing.T) {
	globalDir := t.TempDir()
	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	globalReg := skill.NewSkillRegistry()
	factory := NewDefaultFactory(
		NewRegistry(log),
		&agenttest.FakeLLM{},
		tools.Config{},
		log,
		WithWorkDir(workDir),
		WithSkillRegistry(globalReg),
		WithGroups(map[string]prompt.GroupFile{
			"skill-team": {Frontmatter: prompt.GroupFrontmatter{Name: "skill-team", Skills: []string{"late-skill"}, SkillsConfigured: true}},
		}),
	)
	ag, _, err := factory.Create(context.Background(), AgentTemplate{
		ID:    "late-skill-agent",
		Name:  "Late Skill Agent",
		Group: "skill-team",
	}, workDir)
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer ag.Stop(time.Second)

	tool, ok := ag.tools.Get("Skill")
	if !ok {
		t.Fatal("agent should expose Skill tool while the configured skill is missing")
	}
	result, err := tool.Execute(context.Background(), `{"skill":"late-skill"}`)
	if err != nil || !strings.Contains(result, `skill "late-skill" not found`) {
		t.Fatalf("missing Skill execution = %q, err = %v", result, err)
	}

	skillDir := filepath.Join(globalDir, "late-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill: %v", err)
	}
	writeFactorySkillMD(t, filepath.Join(skillDir, "SKILL.md"), "late-skill", "late")
	if err := globalReg.Rebuild(map[string]string{"user": globalDir}); err != nil {
		t.Fatalf("reload skill registry: %v", err)
	}

	result, err = tool.Execute(context.Background(), `{"skill":"late-skill"}`)
	if err != nil || !strings.Contains(result, "late instructions") {
		t.Fatalf("reloaded Skill execution = %q, err = %v", result, err)
	}
}

func TestDefaultFactory_EffectiveSkillIDsInheritFromTeam(t *testing.T) {
	f := &DefaultFactory{}
	tmpl := AgentTemplate{Group: "engineering"}

	got := f.effectiveSkillIDs(tmpl, map[string]prompt.GroupFile{
		"engineering": {Frontmatter: prompt.GroupFrontmatter{Name: "engineering", Skills: []string{"shared"}, SkillsConfigured: true}},
	})
	if len(got) != 1 || got[0] != "shared" {
		t.Fatalf("team skills = %#v", got)
	}

	got = f.effectiveSkillIDs(tmpl, map[string]prompt.GroupFile{
		"engineering": {Frontmatter: prompt.GroupFrontmatter{Name: "engineering", Skills: []string{}, SkillsConfigured: true}},
	})
	if got == nil || len(got) != 0 {
		t.Fatalf("explicit empty team skills = %#v", got)
	}

	got = f.effectiveSkillIDs(tmpl, map[string]prompt.GroupFile{
		"engineering": {Frontmatter: prompt.GroupFrontmatter{Name: "engineering"}},
	})
	if got == nil || len(got) != 0 {
		t.Fatalf("unconfigured team skills = %#v", got)
	}
}

func TestDefaultFactory_ConfiguredSkillIDsFilterLiveResolver(t *testing.T) {
	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	defer log.Close()

	globalReg := skill.NewSkillRegistry()
	for _, s := range []*skill.Skill{
		{ID: "allowed", Description: "allowed skill", Instructions: "allowed instructions"},
		{ID: "unrelated", Description: "unrelated skill", Instructions: "unrelated instructions"},
	} {
		if err := globalReg.Register(s); err != nil {
			t.Fatalf("register skill %q: %v", s.ID, err)
		}
	}

	factory := NewDefaultFactory(
		NewRegistry(log),
		&agenttest.FakeLLM{},
		tools.Config{},
		log,
		WithWorkDir(workDir),
		WithSkillRegistry(globalReg),
		WithGroups(map[string]prompt.GroupFile{
			"skill-team": {Frontmatter: prompt.GroupFrontmatter{Name: "skill-team", Skills: []string{"allowed"}, SkillsConfigured: true}},
		}),
	)
	ag, _, err := factory.Create(context.Background(), AgentTemplate{
		ID:    "filtered-skill-agent",
		Name:  "Filtered Skill Agent",
		Group: "skill-team",
	}, workDir)
	if err != nil {
		t.Fatalf("factory.Create: %v", err)
	}
	defer ag.Stop(time.Second)

	tool, ok := ag.tools.Get("Skill")
	if !ok {
		t.Fatal("agent should expose Skill tool")
	}
	if description := tool.Description(); !strings.Contains(description, "allowed") || strings.Contains(description, "unrelated") {
		t.Fatalf("Skill description = %q, want only configured skill", description)
	}
	result, err := tool.Execute(context.Background(), `{"skill":"unrelated"}`)
	if err != nil || !strings.Contains(result, `skill "unrelated" not found`) {
		t.Fatalf("unrelated Skill execution = %q, err = %v", result, err)
	}
}

func writeFactorySkillMD(t *testing.T, path, name, instruction string) {
	t.Helper()
	content := "---\nname: " + name + "\ndescription: " + instruction + "\n---\n\n" + instruction + " instructions.\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// ─── buildL2SystemPrompt project agents tests ──────────────────────────────

func TestBuildL2SystemPrompt_ProjectAgentsListed(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	templates := map[string]AgentTemplate{
		"dev": devTmpl,
	}

	projectAgents := []AgentTemplate{
		{ID: "proj-backend", Name: "ProjBackend", Description: "Project backend worker", Group: "DevOps"},
		{ID: "proj-frontend", Name: "ProjFrontend", Description: "Project frontend worker", Group: "DevOps"},
	}

	promptStr := buildL2SystemPrompt(devTmpl, templates, nil, "/plan", "/workdir", "/explore", projectAgents, false)

	if !strings.Contains(promptStr, "ProjBackend") {
		t.Error("L2 prompt should list project agent ProjBackend")
	}
	if !strings.Contains(promptStr, "ProjFrontend") {
		t.Error("L2 prompt should list project agent ProjFrontend")
	}
	if !strings.Contains(promptStr, "Project backend worker") {
		t.Error("L2 prompt should contain project agent description")
	}
}

func TestBuildL2SystemPrompt_ProjectAgentOverridesGlobal(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	globalBackend := AgentTemplate{
		ID:          "backend",
		Name:        "Backend",
		Description: "Global backend",
		Group:       "DevOps",
	}

	templates := map[string]AgentTemplate{
		"dev":     devTmpl,
		"backend": globalBackend,
	}

	projectAgents := []AgentTemplate{
		{ID: "backend", Name: "ProjBackend", Description: "Project backend override", Group: "DevOps"},
	}

	promptStr := buildL2SystemPrompt(devTmpl, templates, nil, "/plan", "/workdir", "/explore", projectAgents, false)

	if !strings.Contains(promptStr, "ProjBackend") {
		t.Error("L2 prompt should list project-overridden backend")
	}
	if strings.Contains(promptStr, "Global backend") {
		t.Error("L2 prompt should NOT contain global backend description after project override")
	}
	if !strings.Contains(promptStr, "Project backend override") {
		t.Error("L2 prompt should contain project backend description")
	}
}

func TestBuildL2SystemPrompt_ProjectAgentExcludesSelf(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	templates := map[string]AgentTemplate{
		"dev": devTmpl,
	}

	projectAgents := []AgentTemplate{
		{ID: "dev", Name: "ProjDev", Description: "Should be excluded", Group: "DevOps"},
		{ID: "worker", Name: "Worker", Description: "Valid worker", Group: "DevOps"},
	}

	promptStr := buildL2SystemPrompt(devTmpl, templates, nil, "/plan", "/workdir", "/explore", projectAgents, false)

	if strings.Contains(promptStr, "Should be excluded") {
		t.Error("L2 prompt should NOT list project agent with same ID as leader (self)")
	}
	if !strings.Contains(promptStr, "Valid worker") {
		t.Error("L2 prompt should list valid project worker")
	}
}

func TestBuildL2SystemPrompt_NilProjectAgents(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}

	frontendTmpl := AgentTemplate{
		ID:          "frontend",
		Name:        "Frontend",
		Description: "Frontend worker",
		Group:       "DevOps",
	}

	templates := map[string]AgentTemplate{
		"dev":      devTmpl,
		"frontend": frontendTmpl,
	}

	promptStr := buildL2SystemPrompt(devTmpl, templates, nil, "/plan", "/workdir", "/explore", nil, false)

	if !strings.Contains(promptStr, "Frontend") {
		t.Error("L2 prompt should list global peer even when projectAgents is nil")
	}
}

// ─── L2/L3 System Prompt: explore/plan/teams use absolute paths ──
//
// These are global configuration directories (~/.soloqueue/explore, ~/.soloqueue/plan,
// ~/.soloqueue/groups, ~/.soloqueue/agents) — determined at runtime, not dependent
// on the agent's current working context. See working_directory for relative path rules.

func TestBuildL2SystemPrompt_ContainsExploreDirAbsolutePath(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}
	templates := map[string]AgentTemplate{"dev": devTmpl}
	groups := map[string]prompt.GroupFile{}

	prompt := buildL2SystemPrompt(devTmpl, templates, groups, "/plan", "/home/user/.soloqueue", "/home/user/.soloqueue/explore", nil, false)

	// Explore directory should use the absolute path (global config dir)
	if !strings.Contains(prompt, "/home/user/.soloqueue/explore") {
		t.Error("L2 system prompt should contain absolute exploreDir path")
	}
}

func TestBuildL2SystemPrompt_EnvironmentNoWorkDir(t *testing.T) {
	devTmpl := AgentTemplate{
		ID:           "dev",
		Name:         "Dev",
		Description:  "Dev agent",
		SystemPrompt: "You are a dev supervisor.",
		IsLeader:     true,
		Group:        "DevOps",
	}
	templates := map[string]AgentTemplate{"dev": devTmpl}
	groups := map[string]prompt.GroupFile{}

	prompt := buildL2SystemPrompt(devTmpl, templates, groups, "/plan", "/home/user/.soloqueue", "/home/user/.soloqueue/explore", nil, false)

	// The # Environment section should NOT contain the workDir path
	// (the env section hides the working directory; exploration_artifacts and
	// plan sections are separate sections that may contain absolute paths)
	if strings.Contains(prompt, "\n- Working Directory:") {
		t.Error("L2 prompt Environment section should not contain 'Working Directory' line")
	}
	if strings.Contains(prompt, "\n- Exploration Artifacts:") {
		t.Error("L2 prompt Environment section should not contain 'Exploration Artifacts' line")
	}
}

func TestBuildL3SystemPrompt_ContainsExploreDirAbsolutePath(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}
	prompt := buildL3SystemPrompt(tmpl, nil, "/plan", "/home/user/.soloqueue", "/home/user/.soloqueue/explore")

	// Explore directory should use the absolute path
	if !strings.Contains(prompt, "/home/user/.soloqueue/explore") {
		t.Error("L3 system prompt should contain absolute exploreDir path")
	}
}

func TestBuildL3SystemPrompt_EnvironmentNoWorkDir(t *testing.T) {
	tmpl := AgentTemplate{
		ID:           "backend",
		Name:         "Backend",
		Description:  "Backend worker",
		SystemPrompt: "You are a backend worker.",
	}
	prompt := buildL3SystemPrompt(tmpl, nil, "/plan", "/home/user/.soloqueue", "/home/user/.soloqueue/explore")

	if strings.Contains(prompt, "\n- Working Directory:") {
		t.Error("L3 prompt Environment section should not contain 'Working Directory' line")
	}
	if strings.Contains(prompt, "\n- Exploration Artifacts:") {
		t.Error("L3 prompt Environment section should not contain 'Exploration Artifacts' line")
	}
}

func TestDefaultFactory_Create_IDPrefixDoesNotDisableTools(t *testing.T) {
	globalWorkDir := t.TempDir()

	log, err := logger.System(globalWorkDir, logger.WithConsole(false))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()

	registry := NewRegistry(nil)
	fakeLLM := &agenttest.FakeLLM{Responses: []string{"hello"}}

	factory := NewDefaultFactory(registry, fakeLLM, tools.Config{}, log,
		WithWorkDir(globalWorkDir),
	)

	// Previously reserved prefixes must behave like ordinary worker IDs.
	tmpl := AgentTemplate{
		ID:           "sim-alice",
		Name:         "Alice",
		SystemPrompt: "You are a worker.",
	}

	worker, _, err := factory.Create(context.Background(), tmpl, "")
	if err != nil {
		t.Fatalf("failed to create worker: %v", err)
	}
	defer worker.Stop(time.Second)

	names := make(map[string]bool)
	for _, spec := range worker.ToolSpecs() {
		names[spec.Function.Name] = true
	}
	for _, name := range []string{"Read", "inspect_delegation"} {
		if !names[name] {
			t.Errorf("worker is missing tool %s", name)
		}
	}
	if names["SendFile"] {
		t.Error("L3 worker must still exclude SendFile")
	}
}

func TestDefaultFactory_Create_DoesNotRegisterResolveProject(t *testing.T) {
	for _, tc := range []struct {
		name     string
		isLeader bool
	}{
		{name: "L2 leader", isLeader: true},
		{name: "L3 worker", isLeader: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workDir := t.TempDir()
			log, err := logger.System(workDir, logger.WithConsole(false))
			if err != nil {
				t.Fatalf("logger.System: %v", err)
			}
			defer log.Close()

			factory := NewDefaultFactory(
				NewRegistry(nil),
				&agenttest.FakeLLM{},
				tools.Config{},
				log,
				WithWorkDir(workDir),
				WithTeamStore(store.NewStore(
					filepath.Join(workDir, "groups"),
					filepath.Join(workDir, "agents"),
					nil,
				)),
			)

			tmpl := AgentTemplate{
				ID:           "test-agent",
				Name:         "Test Agent",
				SystemPrompt: "Test prompt.",
				IsLeader:     tc.isLeader,
			}
			a, _, err := factory.Create(context.Background(), tmpl, workDir)
			if err != nil {
				t.Fatalf("factory.Create: %v", err)
			}
			defer a.Stop(time.Second)

			for _, spec := range a.ToolSpecs() {
				if spec.Function.Name == "resolve_project" {
					t.Fatal("resolve_project should only be registered for L1")
				}
			}
		})
	}
}

// ─── Agent model configuration ────────────────────────────────────────

func newModelPinningFactory(t *testing.T) *DefaultFactory {
	t.Helper()
	log, err := logger.System(t.TempDir(), logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger.System: %v", err)
	}
	t.Cleanup(func() { log.Close() })
	resolver := func(modelID string) (ModelInfo, error) {
		switch modelID {
		case "p:default":
			// The default route's effort is already applied by the resolver.
			return ModelInfo{ProviderID: "p", APIModel: "default-api", ContextWindow: 1000,
				ThinkingEnabled: true, ThinkingType: "enabled", ReasoningEffort: "low",
				ReasoningEfforts: []string{"low", "high"}, DeclaredThinkingType: "enabled"}, nil
		case "p:own":
			return ModelInfo{ProviderID: "p", APIModel: "own-api", ContextWindow: 2000, Vision: true,
				ThinkingEnabled: true, ThinkingType: "enabled",
				ReasoningEfforts: []string{"off", "low", "high"}, DeclaredThinkingType: "enabled"}, nil
		}
		return ModelInfo{}, fmt.Errorf("model %q is disabled in settings", modelID)
	}
	leader := AgentTemplate{ID: "lead", Name: "lead", Group: "g", IsLeader: true, SystemPrompt: "lead"}
	return NewDefaultFactory(NewRegistry(nil), &agenttest.FakeLLM{Responses: []string{"ok"}}, tools.Config{}, log,
		WithModelResolver(resolver), WithDefaultModelID("p:default"), WithTemplates([]AgentTemplate{leader}))
}

func TestDefaultFactory_AgentModelPinning(t *testing.T) {
	f := newModelPinningFactory(t)
	create := func(tmpl AgentTemplate) *Agent {
		t.Helper()
		a, _, err := f.Create(context.Background(), tmpl, "")
		if err != nil {
			t.Fatalf("Create(%s): %v", tmpl.ID, err)
		}
		t.Cleanup(func() { _ = a.Stop(time.Second) })
		return a
	}

	own := create(AgentTemplate{ID: "own", Group: "g", ModelID: "p:own", ReasoningEffort: "high"})
	if d := own.Def; !d.ModelPinned || d.ModelID != "own-api" || d.ContextWindow != 2000 ||
		!d.ThinkingEnabled || d.ThinkingType != "enabled" || d.ReasoningEffort != "high" {
		t.Errorf("member with its own model: %+v", d)
	}
	if o := own.PinnedModelOverride(); o == nil || o.ModelID != "own-api" || o.ReasoningEffort != "high" || !o.Vision || o.ContextWindow != 2000 {
		t.Errorf("pinned override = %+v", o)
	}

	if d := create(AgentTemplate{ID: "muted", Group: "g", ModelID: "p:own", ReasoningEffort: "off"}).Def; d.ThinkingEnabled || d.ReasoningEffort != "" || d.ThinkingType != "" {
		t.Errorf("off must disable thinking: %+v", d)
	}
	// No effort configured: thinking stays on and the provider decides.
	if d := create(AgentTemplate{ID: "auto", Group: "g", ModelID: "p:own"}).Def; !d.ThinkingEnabled || d.ReasoningEffort != "" {
		t.Errorf("no effort must send none: %+v", d)
	}

	// Members without a "provider:id" model inherit their leader's model.
	for _, ref := range []string{"", "sonnet"} {
		a := create(AgentTemplate{ID: "inherit-" + ref, Group: "g", ModelID: ref})
		if a.Def.ModelPinned || a.PinnedModelOverride() != nil || a.Def.ModelID != "default-api" {
			t.Errorf("member with model %q must inherit: %+v", ref, a.Def)
		}
	}

	// A leader without a model runs on the default as its own, also when the L1
	// resolver creates it with IsLeader cleared.
	for _, isLeader := range []bool{true, false} {
		a := create(AgentTemplate{ID: "lead", Name: "lead", Group: "g", IsLeader: isLeader, SystemPrompt: "lead"})
		if !a.Def.ModelPinned || a.Def.ModelID != "default-api" || a.Def.ReasoningEffort != "low" {
			t.Errorf("leader (IsLeader=%v) must run on the default as its own: %+v", isLeader, a.Def)
		}
	}

	// A configured model that is unavailable fails creation instead of moving
	// the agent to another model.
	if _, _, err := f.Create(context.Background(), AgentTemplate{ID: "gone", Group: "g", ModelID: "p:gone"}, ""); err == nil || !strings.Contains(err.Error(), "p:gone") {
		t.Errorf("unavailable model: err = %v", err)
	}
}
