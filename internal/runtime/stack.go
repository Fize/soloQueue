// Package runtime provides the shared runtime dependency container (Stack).
package runtime

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/mcp"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/mcp/lsp"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	llmsupervised "github.com/xiaobaitu/soloqueue/internal/llm/supervised"
	"github.com/xiaobaitu/soloqueue/internal/memory/conversation"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine/embedding"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine/vectorstore"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
	"github.com/xiaobaitu/soloqueue/internal/router"
	"github.com/xiaobaitu/soloqueue/internal/router/laya"
	"github.com/xiaobaitu/soloqueue/internal/runwatch"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

// Stack holds runtime dependencies, initialized once by Build to avoid duplication.
type Stack struct {
	workDir       string
	CfgMu         sync.RWMutex
	LLMClient     agent.LLMClient
	background    agent.ModelRef // model for background work; guarded by CfgMu, read via BackgroundModel
	ToolsCfg      tools.Config
	Executor      *tools.Executor
	DefaultModel  *config.LLMModel
	defaultEffort string // reasoning effort chosen for the default model; guarded by CfgMu
	Settings      *config.GlobalService
	Log           *logger.Logger

	AgentRegistry *agent.Registry
	AgentFactory  *agent.DefaultFactory
	Supervisors   []*agent.Supervisor
	Leaders       []prompt.LeaderInfo
	AllTemplates  []agent.AgentTemplate
	Groups        map[string]prompt.GroupFile
	SystemPrompt  string
	PromptCfg     *prompt.PromptConfig
	Tokenizer     *ctxwin.Tokenizer
	Compactor     ctxwin.Compactor // context compression engine
	TaskRouter    *router.Router
	SkillRegistry *skill.SkillRegistry
	MemoryManager *conversation.Manager // Short-term memory manager
	Embedding     *engine.VectorManager
	Classifier    *laya.Manager     // Local task classifier engine (engine: laya)
	MemoryEngine  *engine.Engine    // Memory engine (BM25 + KG + optional vector)
	SharedDB      *db.DB            // Shared SQLite connection
	MCPManager    *mcp.Manager      // MCP server manager
	LSPManager    *lsp.Manager      // Built-in LSP MCP server manager
	RunWatch      *runwatch.Manager // Shared progress-aware execution supervisor
	Harnesses     *harness.Pool     // Running local coding agents (Claude Code)
	HarnessTools  *mcpbridge.Bridge // SoloQueue tools offered to them

	TeamStore *store.Store // DB-backed team/agent store (nil = disabled)

	// L1Channels and L1NotifyChannel hold the L1 main agent's channel bindings,
	// loaded from ~/.soloqueue/agents/main.md at startup.
	L1Channels      map[string]string
	L1NotifyChannel string

	// compactorInstance stores the concrete type for internal use.
	compactorInstance *LLMCompactor

	// promptRebuildFuncs holds callbacks to rebuild the L1 system prompt.
	promptRebuildFuncs []func() error
	promptRebuildMu    sync.Mutex
	promptWatcherClose func()
	skillWatcherClose  func()
}

// ReloadFromTeamStore reloads groups, leaders, and templates from the DB-backed
// team store. If TeamStore is nil, this is a no-op.
func (s *Stack) ReloadFromTeamStore() error {
	if s.TeamStore == nil {
		return nil
	}
	dbGroups, dbLeaders, dbTemplates, err := loadFromTeamStore(s.TeamStore)
	if err != nil {
		return err
	}
	if s.AgentFactory != nil {
		s.AgentFactory.ReplaceTeamCatalog(dbTemplates, dbGroups)
	}
	s.CfgMu.Lock()
	s.Groups = dbGroups
	s.Leaders = dbLeaders
	s.AllTemplates = dbTemplates
	s.CfgMu.Unlock()
	return nil
}

// ReloadAgentTemplates re-reads agent templates and groups from disk, updates
// the factory cache, and propagates changes to running L2 supervisors.
// Called by the hot-reload watcher when agents/ or groups/ files change.
func (s *Stack) ReloadAgentTemplates(log *logger.Logger, agentsDir, groupsDir string) error {
	if agentsDir == "" {
		return nil
	}
	// 1. Re-read templates and groups from disk
	newTemplates, err := agent.LoadAgentTemplates(agentsDir)
	if err != nil {
		return fmt.Errorf("reload agent templates: %w", err)
	}
	var newGroups map[string]prompt.GroupFile
	if groupsDir != "" {
		newGroups, err = prompt.LoadGroups(groupsDir)
		if err != nil {
			log.Warn(logger.CatApp, "reload agent templates: reload groups failed, using cached", "err", err.Error())
		}
	}
	if newGroups == nil {
		s.CfgMu.RLock()
		newGroups = s.Groups
		s.CfgMu.RUnlock()
	}

	warnIgnoredHarnesses(log, newTemplates)

	// 2. Update factory cache (ensures future Create() calls use fresh templates)
	if s.AgentFactory != nil {
		s.AgentFactory.ReplaceTeamCatalog(newTemplates, newGroups)
	}

	// 3. Update stack's own cache
	s.CfgMu.Lock()
	s.AllTemplates = newTemplates
	if newGroups != nil {
		s.Groups = newGroups
	}
	supervisors := make([]*agent.Supervisor, len(s.Supervisors))
	copy(supervisors, s.Supervisors)
	s.CfgMu.Unlock()

	// 4. Build leader index from templates for lookup
	leaders := make(map[string]agent.AgentTemplate)
	for _, tmpl := range newTemplates {
		if tmpl.IsLeader {
			leaders[tmpl.ID] = tmpl
		}
	}

	// 5. Propagate to running supervisors
	for _, sv := range supervisors {
		if sv.Agent() == nil {
			continue
		}
		// Check if this supervisor's leader template was updated
		leaderID := sv.Agent().Def.ID
		newTmpl, ok := leaders[leaderID]
		if !ok {
			continue
		}
		// Rebuild the L2 system prompt from the updated template
		newPrompt, err := s.AgentFactory.RebuildLeaderPrompt(newTmpl, sv.Agent().WorkDir)
		if err != nil {
			log.Warn(logger.CatApp, "reload agent templates: rebuild leader prompt failed",
				"leader", leaderID, "err", err.Error())
			continue
		}
		sv.UpdateLeaderPrompt(newPrompt, newTemplates)
		log.Info(logger.CatApp, "reload agent templates: updated leader prompt",
			"leader", leaderID, "group", sv.Group())
	}
	return nil
}

// Shutdown gracefully reaps all child Agents managed by L2 Supervisors.
func (s *Stack) Shutdown() {
	if s.promptWatcherClose != nil {
		s.promptWatcherClose()
	}
	if s.skillWatcherClose != nil {
		s.skillWatcherClose()
	}
	if s.RunWatch != nil {
		s.RunWatch.Close()
	}
	for _, sv := range s.SupervisorsSnapshot() {
		_ = sv.ReapAll(5 * time.Second)
	}
	s.Harnesses.Close()
	s.HarnessTools.Close()
	if s.MCPManager != nil {
		s.MCPManager.Shutdown()
	}
	if s.LSPManager != nil {
		s.LSPManager.Shutdown()
	}

	if s.Embedding != nil {
		s.Embedding.Close()
	}

	if s.Classifier != nil {
		s.Classifier.Close()
	}

	// Close the shared SQLite DB last so any flush performed by the stores
	// above (e.g. future scheduled writes) can still reach disk.
	if s.SharedDB != nil {
		if err := s.SharedDB.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "warning: shared sqlite db close failed: %v\n", err)
		}
	}
}

// SupervisorsSnapshot returns an immutable caller-owned view of the currently
// registered supervisors. Runtime hot reload and L2 generation replacement
// mutate the backing slice, so production readers must never retain it.
func (s *Stack) SupervisorsSnapshot() []*agent.Supervisor {
	if s == nil {
		return nil
	}
	s.CfgMu.RLock()
	defer s.CfgMu.RUnlock()
	return append([]*agent.Supervisor(nil), s.Supervisors...)
}

// BackgroundModel returns the model, and its thinking parameters, for work the
// user is not waiting on. It is read for every call and is refreshed when the
// settings change, so a different background model or effort needs no restart.
// The zero value means no model is available.
func (s *Stack) BackgroundModel() agent.ModelRef {
	s.CfgMu.RLock()
	defer s.CfgMu.RUnlock()
	return s.background
}

// ReadLLMClient returns the current LLM client (concurrency-safe).
func (s *Stack) ReadLLMClient() agent.LLMClient {
	s.CfgMu.RLock()
	defer s.CfgMu.RUnlock()
	return s.LLMClient
}

// ReadToolsCfg returns the current tools config (concurrency-safe).
func (s *Stack) ReadToolsCfg() tools.Config {
	s.CfgMu.RLock()
	defer s.CfgMu.RUnlock()
	return s.ToolsCfg
}

// SetToolsCfg updates the tools config (concurrency-safe).
func (s *Stack) SetToolsCfg(cfg tools.Config) {
	s.CfgMu.Lock()
	defer s.CfgMu.Unlock()
	s.ToolsCfg = cfg
}

// ReadDefaultModel returns the current default model (concurrency-safe).
func (s *Stack) ReadDefaultModel() *config.LLMModel {
	s.CfgMu.RLock()
	defer s.CfgMu.RUnlock()
	return s.DefaultModel
}

// ReadDefaultEffort returns the reasoning effort configured for the default
// model: "" when none is chosen (the provider decides), "off" to disable
// thinking, or one of the model's declared efforts (concurrency-safe).
func (s *Stack) ReadDefaultEffort() string {
	s.CfgMu.RLock()
	defer s.CfgMu.RUnlock()
	return s.defaultEffort
}

// LookupModel returns an enabled model, or nil when its provider or the model
// itself is missing or disabled.
func (s *Stack) LookupModel(providerID, modelID string) *config.LLMModel {
	if s.Settings == nil {
		return nil
	}
	return s.Settings.EnabledModel(providerID, modelID)
}

// AddSupervisor appends a supervisor to the stack's list (concurrency-safe via CfgMu).
func (s *Stack) AddSupervisor(sv *agent.Supervisor) {
	s.CfgMu.Lock()
	defer s.CfgMu.Unlock()
	s.Supervisors = append(s.Supervisors, sv)
}

// RemoveSupervisor removes a supervisor from the stack's list (concurrency-safe via CfgMu).
// Uses pointer identity for comparison.
func (s *Stack) RemoveSupervisor(sv *agent.Supervisor) {
	s.CfgMu.Lock()
	defer s.CfgMu.Unlock()
	for i, v := range s.Supervisors {
		if v == sv {
			s.Supervisors = append(s.Supervisors[:i], s.Supervisors[i+1:]...)
			return
		}
	}
}

// SetSystemPrompt updates the compiled system prompt (concurrency-safe).
func (s *Stack) SetSystemPrompt(prompt string) {
	s.CfgMu.Lock()
	defer s.CfgMu.Unlock()
	s.SystemPrompt = prompt
}

// OnPromptRebuild registers a callback to rebuild the L1 system prompt.
func (s *Stack) OnPromptRebuild(fn func() error) {
	s.promptRebuildMu.Lock()
	defer s.promptRebuildMu.Unlock()
	s.promptRebuildFuncs = append(s.promptRebuildFuncs, fn)
}

// RebuildPrompt executes all registered prompt rebuild callbacks.
func (s *Stack) RebuildPrompt() error {
	s.promptRebuildMu.Lock()
	fns := make([]func() error, len(s.promptRebuildFuncs))
	copy(fns, s.promptRebuildFuncs)
	s.promptRebuildMu.Unlock()
	for _, fn := range fns {
		if err := fn(); err != nil {
			return err
		}
	}
	return nil
}

// L1MCPServers returns the MCP server names available to the L1 orchestrator.
//
// The returned list includes both external MCP servers (from mcp.json) and
// built-in MCP servers (e.g. "builtin-lsp"), each filtered independently by
// the corresponding whitelist in agent config:
//   - nil = not configured → load all available servers of that type
//   - [] = explicit empty → load nothing
//   - ["name"] = whitelist → only load named servers
func (s *Stack) L1MCPServers() []string {
	if s.Settings == nil {
		return nil
	}
	cfg := s.Settings.Get()
	return gatherMCPServerNames(s.MCPManager, s.LSPManager, cfg.Agent.ExternalMCPServers, cfg.Agent.BuiltinMCPServers)
}

// externalMCPSet returns the whitelist for external MCP servers.
// nil = not configured (load all external servers).
// non-nil = explicitly configured (empty map = load none, non-empty = whitelist).

// builtinMCPSet returns the whitelist for built-in MCP servers.
// nil = not configured (load all built-in servers).
// non-nil = explicitly configured (empty map = load none, non-empty = whitelist).

// OnConfigChange rebuilds the LLM client and updates the stack's cached configurations
// dynamically when DB settings change.
func (s *Stack) OnConfigChange() error {
	return s.OnSettingsChange(s.Settings.Get())
}

// OnSettingsChange validates and applies an explicit settings snapshot. File
// reload uses this before Loader publishes the candidate, so rejected settings
// are never visible through GlobalService.Get.
func (s *Stack) OnSettingsChange(settings config.Settings) error {
	if err := config.ValidateEmbedding(settings.Embedding); err != nil {
		return err
	}
	if err := config.ValidateClassifier(settings.Classifier); err != nil {
		return err
	}
	s.CfgMu.Lock()
	defer s.CfgMu.Unlock()

	clients := make(map[string]agent.LLMClient)

	for _, prov := range settings.Providers {
		if !prov.Enabled {
			continue
		}
		client, err := buildLLMClientAt(&prov, s.Log, s.workDir)
		if err != nil {
			return fmt.Errorf("failed to rebuild LLM client for provider %q: %w", prov.ID, err)
		}
		clients[prov.ID] = llmsupervised.New(telemetry.NewTelemetryClient(client, s.SharedDB, observationStore(s.workDir, s.Settings)), s.RunWatch)
	}

	if len(clients) == 0 {
		return fmt.Errorf("no LLM client could be initialized on config change")
	}

	// Update existing routing client if it exists, or create a new one
	if rc, ok := s.LLMClient.(*agent.RoutingClient); ok {
		rc.UpdateClients(clients)
	} else {
		// Fallback (e.g. if LLMClient was a FakeLLM (agenttest) or other mock in tests)
		s.LLMClient = agent.NewRoutingClient(clients)
	}

	s.background = backgroundModelRef(settings)
	s.defaultEffort = config.ResolveDefaultRoute(settings).Effort

	defaultModel := config.ResolveDefaultModel(settings)
	if defaultModel != nil {
		s.DefaultModel = defaultModel
		if s.AgentFactory != nil {
			s.AgentFactory.UpdateDefaultModelID(defaultModel.ProviderID + ":" + defaultModel.ID)
		}
		if s.TaskRouter != nil {
			effectiveModel := defaultModel.APIModel
			if effectiveModel == "" {
				effectiveModel = defaultModel.ID
			}
			s.TaskRouter.UpdateClassifierModel(defaultModel.ProviderID, effectiveModel)
		}
	}

	// Update tools config dynamically, preserving runtime dependencies and fields
	newToolsCfg := settings.Tools.ToToolsConfig()
	newToolsCfg.MemoryEngine = s.ToolsCfg.MemoryEngine
	newToolsCfg.PlanDir = s.ToolsCfg.PlanDir
	newToolsCfg.CronStore = s.ToolsCfg.CronStore
	newToolsCfg.CronScheduler = s.ToolsCfg.CronScheduler
	newToolsCfg.ErrandStore = s.ToolsCfg.ErrandStore
	newToolsCfg.ErrandDirectory = s.ToolsCfg.ErrandDirectory
	newToolsCfg.ErrandSettings = s.ToolsCfg.ErrandSettings
	newToolsCfg.Previews = s.ToolsCfg.Previews
	newToolsCfg.PreviewConsolePort = s.ToolsCfg.PreviewConsolePort
	newToolsCfg.Logger = s.ToolsCfg.Logger
	newToolsCfg.Executor = s.Executor
	newToolsCfg.WorkDir = s.ToolsCfg.WorkDir

	s.ToolsCfg = newToolsCfg
	if s.AgentFactory != nil {
		s.AgentFactory.SetToolsConfig(newToolsCfg)
	}

	s.rebuildMemoryEngine(settings)
	s.rebuildClassifier(settings)

	if s.AgentFactory != nil {
		s.AgentFactory.UpdateLLM(s.LLMClient)
	}
	s.Log.Info(logger.CatConfig, "LLM provider, default model, and tools configurations hot-reloaded successfully from DB")
	return nil
}

// rebuildClassifier updates routing before starting or stopping the local decision worker.
func (s *Stack) rebuildClassifier(settings config.Settings) {
	if s.TaskRouter != nil {
		s.TaskRouter.UpdateClassifierEngine(router.Engine(settings.Classifier.Engine))
	}
	if s.Classifier == nil {
		return
	}
	s.Classifier.Apply(layaConfig(settings.Classifier))
}

func (s *Stack) rebuildMemoryEngine(settings config.Settings) {
	if s.SharedDB == nil {
		return
	}
	cfg := settings.Embedding
	if s.MemoryEngine != nil && !cfg.Enabled {
		s.MemoryEngine.SetEnabled(false)
	}

	var emb embedding.Embedder
	var vecStore vectorstore.VectorStore

	switch vectorConfiguration(cfg).Provider {
	case "openai":
		embModel := defaultEmbeddingModelSettings(settings)
		if embModel != nil && embModel.Enabled {
			embProvider := embeddingProviderSettings(settings, embModel.ProviderID)
			if embProvider != nil && embProvider.Enabled {
				apiKey := embProvider.APIKey
				if apiKey == "" {
					apiKey = os.Getenv(embProvider.APIKeyEnv)
				}
				client, err := embedding.NewOpenAI(embedding.OpenAIConfig{
					BaseURL:   embProvider.BaseURL,
					APIKey:    apiKey,
					ModelID:   embModel.ID,
					Dimension: embModel.Dimension,
				})
				if err != nil {
					s.Log.Warn(logger.CatConfig, "hot-reload: failed to create OpenAI embedder, engine runs without vectors",
						"err", err)
				} else {
					emb = client
				}
			}
		}
	case "onnx":
	// Managed local model is prepared asynchronously below.
	case "none", "":
	default:
		s.Log.Warn(logger.CatConfig, "hot-reload: unknown embedding provider, falling back to none",
			"provider", cfg.Provider)
	}

	if emb != nil {
		vecStore = vectorstore.NewSQLiteStoreFromDB(s.SharedDB.DB, &s.SharedDB.WMu,
			vectorstore.WithTableName("mem_vec"),
			vectorstore.WithLogger(s.Log),
		)
	}

	if s.Embedding == nil {
		s.Embedding = engine.NewVectorManager(s.SharedDB.DB, &s.SharedDB.WMu, s.workDir, engine.VectorOptions{})
		if s.MemoryEngine == nil {
			s.MemoryEngine = engine.New(s.SharedDB.DB, &s.SharedDB.WMu, nil, nil, s.Log)
		}
		s.MemoryEngine.SetVectorManager(s.Embedding)
		s.ToolsCfg.MemoryEngine = s.MemoryEngine
		if s.AgentFactory != nil {
			s.AgentFactory.SetToolsConfig(s.ToolsCfg)
			s.AgentFactory.UpdateMemoryEngine(s.MemoryEngine)
		}
	}
	s.Embedding.Apply(vectorConfiguration(cfg), emb, vecStore)
	s.MemoryEngine.SetEnabled(cfg.Enabled)
}
func vectorConfiguration(cfg config.EmbeddingConfig) engine.VectorConfig {
	normalized := config.NormalizeEmbedding(cfg)
	key := ""
	settings := config.Settings{Embedding: cfg}
	if model := defaultEmbeddingModelSettings(settings); model != nil {
		if provider := embeddingProviderSettings(settings, model.ProviderID); provider != nil {
			apiKey := provider.APIKey
			if apiKey == "" && provider.APIKeyEnv != "" {
				apiKey = os.Getenv(provider.APIKeyEnv)
			}
			credentials := sha256.Sum256([]byte(apiKey))
			identity, _ := json.Marshal(struct {
				Provider, Endpoint, Model string
				Dimension                 int
				Credentials               [32]byte
				Preprocessing             string
			}{provider.ID, provider.BaseURL, model.ID, model.Dimension, credentials, "legacy-query-prefix|document-raw"})
			key = fmt.Sprintf("remote-%x", sha256.Sum256(identity))
		}
	}
	provider := cfg.Provider
	if !cfg.Enabled {
		provider = "none"
	}
	return engine.VectorConfig{Provider: provider, Enabled: cfg.Enabled, Model: normalized.Local.Model, Device: normalized.Local.Device, RemoteKey: key}
}

func defaultEmbeddingModelSettings(settings config.Settings) *config.EmbeddingModel {
	for i := range settings.Embedding.Models {
		model := settings.Embedding.Models[i]
		if model.IsDefault {
			return &model
		}
	}
	return nil
}

func embeddingProviderSettings(settings config.Settings, id string) *config.EmbeddingProvider {
	for i := range settings.Embedding.Providers {
		provider := settings.Embedding.Providers[i]
		if provider.ID == id {
			return &provider
		}
	}
	return nil
}
