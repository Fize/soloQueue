package runtime

import (
	"path/filepath"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
)

// buildAgentInfra initializes the Agent Registry, Factory, and Compactor.
func (bc *buildContext) buildAgentInfra() {
	// Initialize tools configuration
	toolsCfg := bc.settings.Tools.ToToolsConfig()
	toolsCfg.WorkDir = bc.workDir
	toolsCfg.MemoryEngine = bc.memoryEngine
	toolsCfg.PlanDir = bc.planDir
	toolsCfg.Executor = bc.executor
	bc.toolsCfg = toolsCfg

	// ── Agent Registry + Factory ──────────────────────────────────────────────
	bc.agentRegistry = agent.NewRegistry(bc.log)
	bc.modelResolver = BuildModelResolver(bc.cfg)
	bc.exploreDir = prompt.ExploreDir(bc.workDir)

	bc.harnesses = harness.NewPool(harness.NewProcesses(filepath.Join(bc.workDir, "harness", "processes")))
	bc.harnessTools = mcpbridge.New("")

	bc.agentFactory = agent.NewDefaultFactory(
		bc.agentRegistry, bc.llmClient, bc.toolsCfg, bc.log,
		agent.WithModelResolver(bc.modelResolver),
		agent.WithDefaultModelID(bc.defaultModel.ProviderID+":"+bc.defaultModel.ID),
		agent.WithTemplates(bc.allTemplates),
		agent.WithGroups(bc.groups),
		agent.WithWorkDir(bc.workDir),
		agent.WithMCPManager(bc.mcpMgr),
		agent.WithSkillRegistry(bc.skillReg),
		agent.WithExploreDir(bc.exploreDir),
		agent.WithTeamStore(bc.teamstore),
		agent.WithMemoryEngine(bc.memoryEngine),
		agent.WithHarnessTasks(agent.HarnessTasks{
			Pool: bc.harnesses, Bridge: bc.harnessTools,
			Program: func(id string) harness.Program { return bc.cfg.Get().HarnessProgram(id) },
		}),
	)
	if bc.sharedDB != nil {
		bc.agentFactory.ApplyOption(agent.WithSkillInvocationStats(skill.NewSQLiteInvocationStats(bc.sharedDB)))
	}

	// ── L2 Supervisors ────────────────────────────────────────────────────────
	bc.supervisors = []*agent.Supervisor{} // empty slice

	// ── Compactor (context compression engine) ────────────────────────────
	compactorModelID := bc.defaultModel.APIModel
	if compactorModelID == "" {
		compactorModelID = bc.defaultModel.ID
	}
	bc.compactorInstance = NewLLMCompactor(
		NewAgentChatClient(bc.llmClient),
		bc.defaultModel.ProviderID,
		compactorModelID,
		WithLogger(bc.log),
	)

	bc.tokenizer = ctxwin.NewTokenizer()
}
