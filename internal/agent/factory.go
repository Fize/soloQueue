package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agenttools/mcp"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

// AgentTemplate describes an agent configuration parsed from YAML frontmatter + markdown body.
type AgentTemplate struct {
	ID           string
	Name         string
	Description  string
	SystemPrompt string
	// ModelID is the configured model as "provider:id". Empty (or a value in
	// another form) configures nothing: a team member then inherits the model of
	// the leader that dispatches it, and a leader runs on the default model.
	ModelID string
	// ReasoningEffort applies only together with ModelID; "" lets the provider decide.
	ReasoningEffort string
	IsLeader        bool
	Group           string
	MCPServers      []string
	// Channels maps channel_type → instance_id.
	Channels map[string]string
	// NotifyChannel is the channel_type for cron notifications. Defaults to first channel.
	NotifyChannel string
	// Harness runs this leader's conversations, errands and delegated tasks
	// when set. Scheduled tasks use the native engine.
	Harness *harness.Ref
	// TaskPrompt is the caller's instructions for one delegated task. They are
	// merged into SystemPrompt only for native execution.
	TaskPrompt string
}

// ModelInfo holds resolved model configuration.
type ModelInfo struct {
	ProviderID string

	// APIModel is the actual model name sent to the LLM API.
	// Empty means use the model ID itself.
	APIModel string

	// ContextWindow is the model's context window size in tokens.
	ContextWindow int

	// Generation parameters
	Temperature float64
	MaxTokens   int

	// Thinking configuration
	ThinkingEnabled bool
	ReasoningEffort string
	// ThinkingType is the value for thinking.type sent to the LLM API.
	// "enabled" (default, DeepSeek) or "adaptive" (MiniMax M3, some OpenAI-compatible).
	ThinkingType string

	// Vision indicates the model supports multimodal image_url content.
	Vision bool

	// ReasoningEfforts and DeclaredThinkingType are the model's declared
	// thinking capability, independent of any effort chosen for it.
	ReasoningEfforts     []string
	DeclaredThinkingType string
}

// withEffort returns the model's thinking parameters for an effort chosen by
// an agent template, mirroring config.ThinkingParams: a model that cannot
// reason, or "off", disables thinking; otherwise thinking is on and the effort
// is sent only when the model declares it. declared is false when a non-empty
// effort is not one the model declares.
func (m ModelInfo) withEffort(effort string) (out ModelInfo, declared bool) {
	effort = strings.ToLower(strings.TrimSpace(effort))
	capable := false
	declared = effort == ""
	for _, e := range m.ReasoningEfforts {
		if e != "off" {
			capable = true
		}
		if e == effort {
			declared = true
		}
	}
	m.ThinkingEnabled, m.ThinkingType, m.ReasoningEffort = false, "", ""
	if !capable || effort == "off" {
		return m, declared
	}
	m.ThinkingEnabled = true
	m.ThinkingType = m.DeclaredThinkingType
	if declared {
		m.ReasoningEffort = effort
	}
	return m, declared
}

// isModelRef reports whether a template's model value names a configured model
// ("provider:id"), matching config.IsAgentModelRef.
func isModelRef(ref string) bool {
	provider, id, ok := strings.Cut(strings.TrimSpace(ref), ":")
	return ok && provider != "" && id != ""
}

// ModelResolver resolves a model ID to ModelInfo. Implemented by config layer.
type ModelResolver func(modelID string) (ModelInfo, error)

// AgentFactory creates and starts Agent instances from templates.
type AgentFactory interface {
	// Create creates and starts an Agent instance.
	Create(ctx context.Context, tmpl AgentTemplate, workDir string) (*Agent, *ctxwin.ContextWindow, error)

	CreateWithOptions(ctx context.Context, tmpl AgentTemplate, workDir string, opts CreateOptions) (*Agent, *ctxwin.ContextWindow, error)

	Registry() *Registry

	// ResolveTemplate checks the DB teamstore first, then the in-memory cache.
	ResolveTemplate(ctx context.Context, id string) (AgentTemplate, bool)

	RebuildLeaderPrompt(tmpl AgentTemplate, workDir string) (string, error)
}

// CreateOptions provides optional overrides for agent creation.
type CreateOptions struct {
	ExtraSystemPrompt string
	ExtraTools        []tools.Tool
	MemoryPolicy      MemoryPolicy
	SchedulingPending bool
}

type MemoryPolicy uint8

const (
	MemoryDisabled MemoryPolicy = iota
	MemoryL2Group
)

// ─── DefaultFactory ────────────────────────────────────────────────────────

// DefaultFactory creates agents, registers them in Registry, and starts them.
type DefaultFactory struct {
	mu sync.RWMutex

	registry       *Registry
	llm            LLMClient
	toolsCfg       tools.Config
	defaultModelID string // Default value used when AgentTemplate.ModelID is empty
	skillRegistry  *skill.SkillRegistry
	skillStats     skill.InvocationStats // Skill invocation telemetry (optional)
	workDir        string                // ~/.soloqueue, used to compute planDir based on team
	log            *logger.Logger
	resolveModel   ModelResolver               // nil = skip model validation (tests)
	templates      map[string]AgentTemplate    // Full templates indexed by ID, used by buildL2SystemPrompt to find sub-agent descriptions
	groups         map[string]prompt.GroupFile // Group information, used for team-scoped Skill access
	mcpManager     *mcp.Manager                // MCP server manager (nil = MCP disabled)
	exploreDir     string                      // exploration artifact directory (platform-appropriate)
	teamstore      *store.Store                // DB-backed team/agent store (nil = disabled)
	memoryEngine   *engine.Engine
	harnessTasks   HarnessTasks
}

// NewDefaultFactory creates a DefaultFactory
func NewDefaultFactory(
	registry *Registry,
	llm LLMClient,
	toolsCfg tools.Config,
	log *logger.Logger,
	opts ...FactoryOption,
) *DefaultFactory {
	f := &DefaultFactory{
		registry: registry,
		llm:      llm,
		toolsCfg: toolsCfg,
		log:      log,
	}
	for _, opt := range opts {
		opt(f)
	}
	return f
}

// ApplyOption applies a FactoryOption to an already-constructed factory; used
// when the option's value is only known after construction. No-op on nil.
func (f *DefaultFactory) ApplyOption(opt FactoryOption) {
	if opt != nil {
		opt(f)
	}
}

// FactoryOption configures a DefaultFactory.
type FactoryOption func(*DefaultFactory)

// WithModelResolver sets the model resolver for agent model validation.
// When set, Create will validate that the template's ModelID exists in the
// settings model registry, and populate the agent Definition with resolved
// model parameters (APIModel, ContextWindow, Temperature, etc.).
func WithModelResolver(resolver ModelResolver) FactoryOption {
	return func(f *DefaultFactory) {
		f.resolveModel = resolver
	}
}

// WithDefaultModelID sets the default model ID used when an agent template
// does not specify a model. If not set, agents without a model ID will fail
// to create when ModelResolver is enabled.
func WithDefaultModelID(modelID string) FactoryOption {
	return func(f *DefaultFactory) {
		f.defaultModelID = modelID
	}
}

// WithTemplates sets the template index for L2 system prompt building.
// buildL2SystemPrompt uses this to look up sub-agent descriptions.
func WithTemplates(templates []AgentTemplate) FactoryOption {
	return func(f *DefaultFactory) {
		f.templates = make(map[string]AgentTemplate, len(templates))
		for _, t := range templates {
			f.templates[t.ID] = t
		}
	}
}

// WithGroups sets the group configuration map used for team-scoped Skill access.
func WithGroups(groups map[string]prompt.GroupFile) FactoryOption {
	return func(f *DefaultFactory) {
		f.groups = groups
	}
}

func (f *DefaultFactory) ReplaceTeamCatalog(templates []AgentTemplate, groups map[string]prompt.GroupFile) {
	templateMap := make(map[string]AgentTemplate, len(templates))
	for _, tmpl := range templates {
		templateMap[tmpl.ID] = tmpl
	}
	groupMap := make(map[string]prompt.GroupFile, len(groups))
	for name, group := range groups {
		groupMap[name] = group
	}

	f.mu.Lock()
	f.templates = templateMap
	f.groups = groupMap
	f.mu.Unlock()
}

// RebuildLeaderPrompt rebuilds the L2 leader system prompt from a template,
// using the factory's cached templates and groups. Returns the new prompt
// that the caller should set on the agent and context window.
func (f *DefaultFactory) RebuildLeaderPrompt(tmpl AgentTemplate, workDir string) (string, error) {
	f.mu.RLock()
	templates := make(map[string]AgentTemplate, len(f.templates))
	for id, t := range f.templates {
		templates[id] = t
	}
	groups := make(map[string]prompt.GroupFile, len(f.groups))
	for name, g := range f.groups {
		groups[name] = g
	}
	toolsCfg := f.toolsCfg
	exploreDir := f.exploreDir
	f.mu.RUnlock()

	// Compute planDir and effective workDir (same logic as CreateWithOptions)
	planDir := toolsCfg.PlanDir
	if f.workDir != "" && tmpl.Group != "" {
		teamPlanDir := filepath.Join(f.workDir, "plan", tmpl.Group)
		if err := os.MkdirAll(teamPlanDir, 0o755); err == nil {
			planDir = teamPlanDir
		}
	}
	effectiveWorkDir := workDir
	if effectiveWorkDir == "" || effectiveWorkDir == f.workDir {
		if tmpl.Group != "" && f.workDir != "" {
			effectiveWorkDir = filepath.Join(f.workDir, "workspace", tmpl.Group)
		} else if effectiveWorkDir == "" {
			effectiveWorkDir = f.workDir
		}
	}
	if exploreDir == "" && effectiveWorkDir != "" {
		exploreDir = prompt.ExploreDir(effectiveWorkDir)
	}

	// Load project-level resources
	var projRes projectResources
	if effectiveWorkDir != "" && effectiveWorkDir != f.workDir {
		projRes = f.loadProjectResources(effectiveWorkDir)
	}

	memoryAccess, err := f.memoryAccessFor(context.Background(), tmpl, MemoryL2Group)
	if err != nil {
		return "", err
	}
	hasPermanentMemory := memoryAccess != nil
	newPrompt := buildL2SystemPrompt(tmpl, templates, groups, planDir, effectiveWorkDir, exploreDir, projRes.agents, hasPermanentMemory)
	return newPrompt, nil
}

// WithWorkDir sets the workDir (~/.soloqueue) for computing team-specific plan directories.
func WithWorkDir(workDir string) FactoryOption {
	return func(f *DefaultFactory) {
		f.workDir = workDir
	}
}

// WithMCPManager sets the MCP manager for MCP tool registration during agent creation.
func WithMCPManager(mgr *mcp.Manager) FactoryOption {
	return func(f *DefaultFactory) {
		f.mcpManager = mgr
	}
}

// WithSkillRegistry sets the global skill registry for skill resolution during agent creation.
// When set, Create() resolves the team-configured skills against this registry.
func WithSkillRegistry(reg *skill.SkillRegistry) FactoryOption {
	return func(f *DefaultFactory) {
		f.skillRegistry = reg
	}
}

// WithSkillInvocationStats wires skill telemetry into every SkillTool created
// by this factory. Optional; unset ⇒ tools skip recording.
func WithSkillInvocationStats(stats skill.InvocationStats) FactoryOption {
	return func(f *DefaultFactory) {
		f.skillStats = stats
	}
}

// WithExploreDir sets the exploration artifacts directory (platform-appropriate).
func WithExploreDir(exploreDir string) FactoryOption {
	return func(f *DefaultFactory) {
		f.exploreDir = exploreDir
	}
}

// WithTeamStore sets the DB-backed team/agent store for the factory.
func WithTeamStore(store *store.Store) FactoryOption {
	return func(f *DefaultFactory) {
		f.teamstore = store
	}
}

// effectiveSkillIDs returns the skills available to an agent. Team members
// always use their team's configured list; an absent or unconfigured team has
// no skills. The top-level agent remains unrestricted.
func (f *DefaultFactory) effectiveSkillIDs(tmpl AgentTemplate, groups map[string]prompt.GroupFile) []string {
	if tmpl.Group == "" {
		return nil
	}
	group, ok := groups[tmpl.Group]
	if !ok {
		for name, candidate := range groups {
			if strings.EqualFold(name, tmpl.Group) {
				group, ok = candidate, true
				break
			}
		}
	}
	if !ok || !group.Frontmatter.SkillsConfigured {
		return []string{}
	}
	return group.Frontmatter.Skills
}

func WithMemoryEngine(memoryEngine *engine.Engine) FactoryOption {
	return func(f *DefaultFactory) { f.memoryEngine = memoryEngine }
}

func (f *DefaultFactory) UpdateMemoryEngine(memoryEngine *engine.Engine) {
	f.mu.Lock()
	f.memoryEngine = memoryEngine
	f.mu.Unlock()
}

func (f *DefaultFactory) Registry() *Registry {
	return f.registry
}

func (f *DefaultFactory) memoryAccessFor(ctx context.Context, tmpl AgentTemplate, policy MemoryPolicy) (engine.Access, error) {
	f.mu.RLock()
	memoryEngine := f.memoryEngine
	f.mu.RUnlock()
	return f.memoryAccessForEngine(ctx, tmpl, policy, memoryEngine)
}

func (f *DefaultFactory) memoryAccessForEngine(ctx context.Context, tmpl AgentTemplate, policy MemoryPolicy, memoryEngine *engine.Engine) (engine.Access, error) {
	if policy == MemoryDisabled || memoryEngine == nil {
		return nil, nil
	}
	if policy != MemoryL2Group || !tmpl.IsLeader || strings.TrimSpace(tmpl.Group) == "" || f.teamstore == nil {
		return nil, engine.ErrMemoryAccessDenied
	}
	ownerID, err := f.teamstore.EnsureMemoryOwnerID(ctx, tmpl.Group)
	if err != nil {
		if f.log != nil {
			f.log.WarnContext(ctx, logger.CatConfig, "memory owner resolution failed",
				"operation", "bind_l2_group", "error_code", "memory_unavailable")
		}
		return nil, fmt.Errorf("memory_unavailable")
	}
	return memoryEngine.BindL2Group(ownerID)
}

func (f *DefaultFactory) currentTemplates() map[string]AgentTemplate {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return maps.Clone(f.templates)
}

// currentLeaderTargets returns the other teams self sees now. Running agents
// ask for every call, so a changed team setting does not wait for a new session.
func (f *DefaultFactory) currentLeaderTargets(self AgentTemplate) []TargetRef {
	templates := f.currentTemplates()
	if fresh, ok := templates[self.ID]; ok {
		self.Harness = fresh.Harness
	}
	return VisibleLeaderTargets(templates, self)
}

// ResolveTemplate returns the current DB-backed agent template by ID.
// Runtime callers use it so the selected agent's prompt, model, capabilities,
// skills, and MCP servers are preserved.
func (f *DefaultFactory) ResolveTemplate(ctx context.Context, id string) (AgentTemplate, bool) {
	if f.teamstore != nil {
		agents, err := f.teamstore.ListAgents(ctx)
		if err == nil {
			for i := range agents {
				if agents[i].ID != id {
					continue
				}
				t := agents[i].ToAgentTemplate()
				return AgentTemplate{
					ID:              t.ID,
					Name:            t.Name,
					Description:     t.Description,
					SystemPrompt:    t.SystemPrompt,
					ModelID:         t.ModelID,
					ReasoningEffort: t.ReasoningEffort,
					IsLeader:        t.IsLeader,
					Group:           t.Group,
					MCPServers:      t.MCPServers,
					Harness:         t.Harness,
					Channels:        t.Channels,
					NotifyChannel:   t.NotifyChannel,
				}, true
			}
		}
	}

	f.mu.RLock()
	defer f.mu.RUnlock()
	t, ok := f.templates[id]
	return t, ok
}

// SetToolsConfig updates the tools config of the factory dynamically.
func (f *DefaultFactory) SetToolsConfig(cfg tools.Config) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.toolsCfg = cfg
}

// UpdateLLM updates the LLM Client of the factory dynamically.
func (f *DefaultFactory) UpdateLLM(llm LLMClient) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.llm = llm
}

// UpdateDefaultModelID updates the default model ID of the factory dynamically.
func (f *DefaultFactory) UpdateDefaultModelID(modelID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defaultModelID = modelID
}

// Log returns the structured logger of the factory.
func (f *DefaultFactory) Log() *logger.Logger {
	return f.log
}

// Create creates and starts an Agent instance based on tmpl
//
// Flow:
//  1. Build the final SystemPrompt (L2 uses three-part concatenation, L3 uses body/description directly)
//  2. Build(toolsCfg) → built-in tools
//  3. Load skills (LoadSkillsFromDir)
//  4. Create Agent (WithTools, WithSkills, WithParallelTools, WithAgentWorkDir)
//  5. Create ContextWindow, push system prompt + skill catalog
//  6. Register to registry
//  7. Start Agent
//  8. Return (agent, cw, nil)
//
// workDir is the project working directory for this agent.
// If empty, the factory's global workDir (~/.soloqueue) is used.
func (f *DefaultFactory) Create(ctx context.Context, tmpl AgentTemplate, workDir string) (*Agent, *ctxwin.ContextWindow, error) {
	opts := CreateOptions{MemoryPolicy: MemoryDisabled}
	if tmpl.IsLeader && tmpl.Group != "" {
		opts.MemoryPolicy = MemoryL2Group
	}
	return f.CreateWithOptions(ctx, tmpl, workDir, opts)
}

func createSkillForkAgent(
	ctx context.Context,
	s *skill.Skill,
	content, modelID, effectiveWorkDir string,
	toolsCfg tools.Config,
	llm LLMClient,
	log *logger.Logger,
	basePrompt string,
) (iface.Locatable, func(), error) {
	finalSystemPrompt := prompt.BuildSkillForkSystemPrompt(basePrompt, content)

	forkDef := Definition{
		ID:           fmt.Sprintf("skill-fork-%s", s.ID),
		ModelID:      modelID,
		SystemPrompt: finalSystemPrompt,
	}
	// Skill forks never manage scheduled tasks.
	toolsCfg.ManageCron = false
	forkTools := tools.BuildBase(toolsCfg)
	var filtered []tools.Tool
	for _, t := range forkTools {
		if t.Name() != "SendFile" {
			filtered = append(filtered, t)
		}
	}
	forkTools = filtered

	if len(s.AllowedTools) > 0 {
		forkTools = skill.FilterTools(forkTools, s.AllowedTools)
	}
	child := NewAgent(forkDef, llm, log,
		WithTools(forkTools...),
		WithParallelTools(true),
		WithAgentWorkDir(effectiveWorkDir),
	)
	if err := child.Start(ctx); err != nil {
		return nil, nil, fmt.Errorf("start fork agent: %w", err)
	}
	cleanup := func() { _ = child.Stop(5) }
	return &LocatableAdapter{Agent: child}, cleanup, nil
}

// CreateWithOptions creates an agent with additional configuration.
// ExtraSystemPrompt is appended to the system prompt.
// ExtraTools are added to the agent's tool set after built-in tools.
func (f *DefaultFactory) CreateWithOptions(ctx context.Context, tmpl AgentTemplate, workDir string, opts CreateOptions) (*Agent, *ctxwin.ContextWindow, error) {
	var a *Agent
	// Snapshot hot-reloadable fields under read lock for a consistent agent creation.
	f.mu.RLock()
	llm := f.llm
	toolsCfg := f.toolsCfg
	defaultModelID := f.defaultModelID
	templates := make(map[string]AgentTemplate, len(f.templates))
	for id, template := range f.templates {
		templates[id] = template
	}
	groups := make(map[string]prompt.GroupFile, len(f.groups))
	for name, group := range f.groups {
		groups[name] = group
	}
	memoryEngine := f.memoryEngine
	f.mu.RUnlock()

	memoryAccess, err := f.memoryAccessForEngine(ctx, tmpl, opts.MemoryPolicy, memoryEngine)
	if err != nil {
		return nil, nil, fmt.Errorf("agent %q: configure memory: %w", tmpl.ID, err)
	}

	// 1. Construct the final SystemPrompt
	// Compute team-specific planDir: ~/.soloqueue/plan/<group>/
	// L2/L3 agents use team-isolated plan directories; L1 (no group) falls back to global PlanDir.
	planDir := toolsCfg.PlanDir
	if f.workDir != "" && tmpl.Group != "" {
		teamPlanDir := filepath.Join(f.workDir, "plan", tmpl.Group)
		if err := os.MkdirAll(teamPlanDir, 0o755); err == nil {
			planDir = teamPlanDir
		}
	}
	// Resolve effective workDir: use project-specific dir or fall back to global/group workspace
	effectiveWorkDir := workDir
	if effectiveWorkDir == "" || effectiveWorkDir == f.workDir {
		if tmpl.Group != "" && f.workDir != "" {
			effectiveWorkDir = filepath.Join(f.workDir, "workspace", tmpl.Group)
		} else if effectiveWorkDir == "" {
			effectiveWorkDir = f.workDir
		}
	}

	// Make sure the effective working directory exists
	if effectiveWorkDir != "" {
		if err := os.MkdirAll(effectiveWorkDir, 0o755); err != nil {
			if f.log != nil {
				f.log.WarnContext(ctx, logger.CatConfig, "failed to create working directory",
					"dir", effectiveWorkDir, "err", err.Error())
			}
		}
	}

	// Compute platform-appropriate explore directory
	exploreDir := f.exploreDir
	if exploreDir == "" && effectiveWorkDir != "" {
		exploreDir = prompt.ExploreDir(effectiveWorkDir)
	}

	// Load project-level resources (.claude/agents, .claude/skills, .claude/mcp.json, AGENTS.md)
	var projRes projectResources
	if effectiveWorkDir != "" && effectiveWorkDir != f.workDir {
		projRes = f.loadProjectResources(effectiveWorkDir)
	}

	var finalPrompt string
	hasPermanentMemory := memoryAccess != nil
	if tmpl.IsLeader {
		finalPrompt = buildL2SystemPrompt(tmpl, templates, groups, planDir, effectiveWorkDir, exploreDir, projRes.agents, hasPermanentMemory)
	} else {
		finalPrompt = buildL3SystemPrompt(tmpl, groups, planDir, effectiveWorkDir, exploreDir)
	}

	// 2. Construct the Definition
	def := Definition{
		ID:                  tmpl.ID,
		Name:                tmpl.Name,
		Role:                RoleUser,
		Kind:                KindCustom,
		ModelID:             defaultModelID,
		SystemPrompt:        finalPrompt,
		ProjectInstructions: projRes.projectPrompt,
		ReasoningEffort:     "", // populated below if resolver is set
		Channels:            tmpl.Channels,
		NotifyChannel:       tmpl.NotifyChannel,
	}

	// 1b. Resolve the model. A configured model is the agent's own: it runs on
	// it wherever it is dispatched from (ModelPinned). A team leader without one
	// runs on the default model, also as its own. A member without one inherits
	// the model of the leader that dispatches it.
	modelRef := strings.TrimSpace(tmpl.ModelID)
	configured := isModelRef(modelRef)
	if modelRef != "" && !configured && f.log != nil {
		f.log.DebugContext(ctx, logger.CatConfig, "agent model is not a provider:id reference; inheriting",
			"agent_id", tmpl.ID, "model", modelRef)
	}
	def.ModelPinned = configured || isTeamLeader(tmpl, templates)
	if f.resolveModel != nil {
		modelID := defaultModelID
		if configured {
			modelID = modelRef
		}
		if modelID == "" {
			return nil, nil, fmt.Errorf("agent %q: model ID is empty and no default model configured", tmpl.ID)
		}
		info, err := f.resolveModel(modelID)
		if err != nil {
			return nil, nil, fmt.Errorf("agent %q: invalid model %q: %w", tmpl.ID, modelID, err)
		}
		if configured {
			var declared bool
			info, declared = info.withEffort(tmpl.ReasoningEffort)
			if !declared && f.log != nil {
				f.log.WarnContext(ctx, logger.CatConfig, "agent reasoning effort is not declared by its model; letting the provider decide",
					"agent_id", tmpl.ID, "model", modelID, "effort", tmpl.ReasoningEffort)
			}
		}
		// Use APIModel for the actual API call (may differ from the config ID)
		if info.APIModel != "" {
			def.ModelID = info.APIModel
		} else {
			def.ModelID = modelID
		}
		def.ProviderID = info.ProviderID
		def.ContextWindow = info.ContextWindow
		def.Temperature = info.Temperature
		def.MaxTokens = info.MaxTokens
		def.ThinkingEnabled = info.ThinkingEnabled
		def.ReasoningEffort = info.ReasoningEffort
		def.ThinkingType = info.ThinkingType
		def.Vision = info.Vision
	} else if configured {
		def.ModelID = modelRef
	}

	// 2. Build built-in tools
	var allTools []tools.Tool
	agentToolsCfg := toolsCfg
	agentToolsCfg.WorkDir = effectiveWorkDir
	agentToolsCfg.PlanDir = planDir
	// Cron management belongs to the interactive L1 session. Factory-created
	// L2/L3 agents must not receive the manage_cron tool.
	agentToolsCfg.ManageCron = false
	allTools = tools.BuildBase(agentToolsCfg)
	allTools = append(allTools, tools.BuildMemory(agentToolsCfg, memoryAccess)...)

	// Additionally filter SendFile for L3 workers only
	if !tmpl.IsLeader {
		var filtered []tools.Tool
		for _, t := range allTools {
			if t.Name() != "SendFile" {
				filtered = append(filtered, t)
			}
		}
		allTools = filtered
	}

	// 3. Load skills — keep the global registry live and the project registry
	// local to this Agent. Project Skills override global Skills with the same ID,
	// while global hot reloads still reach existing Agents.
	projectSkillReg := skill.NewSkillRegistry()
	for _, s := range projRes.skills {
		_ = projectSkillReg.Register(s)
	}
	mergedSkillResolver := skill.NewMergedSkillResolver(f.skillRegistry, projectSkillReg)
	effectiveSkillIDs := f.effectiveSkillIDs(tmpl, groups)
	if tmpl.Group == "" {
		for _, s := range mergedSkillResolver.Skills() {
			effectiveSkillIDs = append(effectiveSkillIDs, s.ID)
		}
	}
	allowedSkillResolver := mergedSkillResolver
	if tmpl.Group != "" {
		allowedSkillResolver = skill.NewFilteredSkillResolver(mergedSkillResolver, effectiveSkillIDs)
	}

	// 2b. L2 leader / Top-level agent: inject single unified delegate tool
	harnessLeader := !iface.IsCronExecution(ctx) && tmpl.Harness.Enabled() && isTeamLeader(tmpl, templates)
	var catalog func() []TargetRef
	if tmpl.IsLeader || harnessLeader {
		workDirPolicy := tools.WorkDirInheritOnly
		if tmpl.Group == "" {
			workDirPolicy = tools.WorkDirExplicitOrInherited
		}
		// Refresh project members for CLI turns without reloading unrelated project files.
		workerCatalog := func() (map[string]AgentTemplate, []AgentTemplate) {
			if !harnessLeader {
				return templates, projRes.agents
			}
			current := f.currentTemplates()
			var members []AgentTemplate
			if effectiveWorkDir != "" && effectiveWorkDir != f.workDir && !f.isTemporaryWorkspace(effectiveWorkDir) {
				members, _ = LoadAgentTemplates(filepath.Join(effectiveWorkDir, ".claude", "agents"))
				// A project file cannot expose a hidden leader through its ID.
				members = slices.DeleteFunc(members, func(m AgentTemplate) bool {
					_, leader := findLeaderTemplate(current, CanonicalTargetID(m))
					return leader
				})
			}
			return current, members
		}
		visibleTargets := func() []TargetRef {
			current, members := workerCatalog()
			workers := VisibleWorkerTargets(current, tmpl, members)
			slices.SortFunc(workers, func(a, b TargetRef) int { return strings.Compare(a.ID, b.ID) })
			return append(workers, f.currentLeaderTargets(tmpl)...)
		}
		catalog = visibleTargets
		delegateResolver := func(ctx context.Context, targetName, systemPrompt, modelID, task, workDir, skillID string) (iface.Locatable, bool, error) {
			dynamicWorker := tools.DynamicWorkerRequested(ctx)
			if ref, ok := ResolveTarget(targetName, visibleTargets()); ok {
				targetName = ref.ID
			} else if !dynamicWorker {
				return nil, false, fmt.Errorf("target %q is not visible to leader %q", targetName, tmpl.ID)
			}

			if dynamicWorker {
				if _, ok := ResolveTarget(targetName, visibleTargets()); ok {
					return nil, false, fmt.Errorf("dynamic target %q conflicts with an existing visible target", targetName)
				}
				// Otherwise the name of a hidden team would start its leader.
				if _, ok := findLeaderTemplate(f.currentTemplates(), strings.TrimSpace(targetName)); ok {
					return nil, false, fmt.Errorf("dynamic target %q is the name of a team leader", targetName)
				}
			} else if harnessLeader {
				_, members := workerCatalog()
				for _, m := range members {
					if !m.IsLeader && CanonicalTargetID(m) == targetName {
						child, _, err := f.Create(ctx, m, effectiveWorkDir)
						if err != nil {
							return nil, false, err
						}
						return &LocatableAdapter{Agent: child}, true, nil
					}
				}
			}
			if !dynamicWorker {
				if loc, ok := f.registry.LocateIdleInWorkDir(targetName, effectiveWorkDir); ok {
					return loc, false, nil
				}
				current := f.currentTemplates()
				if peerTmpl, ok := findLeaderTemplate(current, targetName); ok && peerTmpl.ID != tmpl.ID {
					child, _, err := f.CreateWithOptions(ctx, peerTmpl, effectiveWorkDir, CreateOptions{MemoryPolicy: MemoryDisabled})
					if err != nil {
						return nil, false, fmt.Errorf("spawn peer leader %q: %w", targetName, err)
					}
					peerSv := NewSupervisor(child, f, f.log)
					peerSv.WireSpawnFns(templatesSlice(current))
					peerSv.SetGroup(peerTmpl.Group)
					return NewSelfReapableAdapter(child, peerSv), true, nil
				}

				workers, projects := workerCatalog()
				for _, peer := range visibleWorkers(workers, tmpl, projects) {
					if strings.EqualFold(CanonicalTargetID(peer), targetName) {
						freshTmpl, ok := f.ResolveTemplate(ctx, peer.ID)
						if !ok {
							freshTmpl = peer
						}
						child, _, err := f.Create(ctx, freshTmpl, workDir)
						if err != nil {
							return nil, false, err
						}
						return &LocatableAdapter{Agent: child}, true, nil
					}
				}
			}

			var childTmpl AgentTemplate
			var ok bool
			var baseAgentName string
			var skillDir string

			if skillID != "" && allowedSkillResolver != nil {
				if s, okSkill := allowedSkillResolver.GetSkill(skillID); okSkill {
					baseAgentName = s.Agent
					skillDir = s.Dir
					if s.Instructions != "" {
						if systemPrompt != "" {
							systemPrompt = systemPrompt + "\n\n# Skill Execution Instructions\n" + s.Instructions
						} else {
							systemPrompt = "# Skill Execution Instructions\n" + s.Instructions
						}
					}
				}
			}

			if skillDir != "" {
				childTmpl, ok = LoadSkillAgentTemplate(skillDir, targetName)
				if !ok && baseAgentName != "" {
					childTmpl, ok = LoadSkillAgentTemplate(skillDir, baseAgentName)
				}
			}
			if !ok && baseAgentName != "" {
				if t, ok2 := templates[strings.ToLower(baseAgentName)]; ok2 {
					childTmpl = t
					ok = true
				}
			}
			// A CLI dynamic worker must not inherit an out-of-scope template.
			if !ok && !(harnessLeader && dynamicWorker) {
				if t, ok2 := templates[strings.ToLower(targetName)]; ok2 {
					childTmpl = t
					ok = true
				}
			}

			childTmpl.ID = strings.ToLower(targetName)
			childTmpl.Name = targetName
			childTmpl.IsLeader = false

			if ok {
				if systemPrompt != "" {
					if childTmpl.SystemPrompt != "" {
						childTmpl.SystemPrompt = childTmpl.SystemPrompt + "\n\n# Skill/Custom execution logic:\n" + systemPrompt
					} else {
						childTmpl.SystemPrompt = systemPrompt
					}
				}
			} else {
				childTmpl.Description = "Dynamic worker agent"
				childTmpl.SystemPrompt = systemPrompt
			}

			child, _, err := f.Create(ctx, childTmpl, workDir)
			if err != nil {
				return nil, false, err
			}
			return &LocatableAdapter{Agent: child}, true, nil
		}

		var delegateOpts []tools.DelegateToolOption
		delegateOpts = append(delegateOpts, tools.WithTargetValidator(func(raw string) bool {
			_, ok := ResolveTarget(raw, visibleTargets())
			return ok
		}))
		delegateOpts = append(delegateOpts, tools.WithDynamicWorkers())
		if tmpl.Group == "" {
			delegateOpts = append(delegateOpts, tools.WithAlwaysAsyncDelegation())
		} else {
			delegateOpts = append(delegateOpts, tools.WithPeerTarget(func(target string) bool {
				ref, ok := ResolveTarget(target, visibleTargets())
				return ok && ref.Kind == TargetLeader && ref.ID != CanonicalTargetID(tmpl)
			}))
		}
		dt := tools.NewDelegateTool(tmpl.ID, 25*time.Minute, delegateResolver, f.registry, f.log, workDirPolicy, delegateOpts...)
		dt.PeerLocateOrSpawn = delegateResolver
		dt.SkillInstructionsLook = func(skillID string) (string, string, string, bool) {
			if s, ok := allowedSkillResolver.GetSkill(skillID); ok {
				return s.Instructions, s.Agent, s.Dir, true
			}
			return "", "", "", false
		}
		allTools = append(allTools, dt)
	}

	var skillList []*skill.Skill
	if len(effectiveSkillIDs) > 0 {
		resolver := skill.NewFilteredSkillResolver(mergedSkillResolver, effectiveSkillIDs)
		for _, id := range effectiveSkillIDs {
			if s, ok := resolver.GetSkill(id); ok {
				skillList = append(skillList, s)
			}
		}
		// Fork spawn: create a temporary child agent to execute a skill in fork mode
		forkSpawn := func(ctx context.Context, s *skill.Skill, content, args string) (iface.Locatable, func(), error) {
			var basePrompt string
			if s.Agent != "" {
				// 1. Try loading base agent template from the skill's own agents/ directory
				if baseTmpl, ok := LoadSkillAgentTemplate(s.Dir, s.Agent); ok {
					basePrompt = baseTmpl.SystemPrompt
				} else {
					// 2. Fallback to global templates registry
					if baseTmpl, ok := templates[strings.ToLower(s.Agent)]; ok {
						basePrompt = baseTmpl.SystemPrompt
					}
				}
			}

			return createSkillForkAgent(ctx, s, content, def.ModelID, effectiveWorkDir, agentToolsCfg, llm, f.log, basePrompt)
		}
		skillOpts := []skill.SkillToolOption{skill.WithAgentID(tmpl.ID)}
		if f.skillStats != nil {
			skillOpts = append(skillOpts, skill.WithInvocationStats(f.skillStats))
		}
		skillTool := skill.NewSkillToolWithResolver(resolver, forkSpawn, skillOpts...)
		allTools = append(allTools, skillTool)
	}

	// 3d. Register MCP tools for servers listed in the agent template.
	// Project-level MCP config overrides global config for the same server name.
	var mcpServers []MCPServer
	if f.mcpManager != nil && len(tmpl.MCPServers) > 0 {
		for _, serverName := range tmpl.MCPServers {
			source, _ := f.mcpManager.ServerSource(serverName, projRes.mcpCfg)
			mcpServers = append(mcpServers, MCPServer{Name: serverName, Project: source == "project"})
			mcpTools := f.mcpManager.GetToolsWithOverride(ctx, serverName, projRes.mcpCfg)
			if mcpTools == nil {
				if f.log != nil {
					f.log.WarnContext(ctx, logger.CatMCP, "MCP server not found or disabled",
						"server", serverName, "agent", tmpl.ID,
					)
				}
				continue
			}
			allTools = append(allTools, mcpTools...)
		}
	}
	allTools = append(allTools, tools.NewInspectDelegationTool())

	// 4. Build Option list
	agentOpts := []Option{
		WithTools(allTools...),
		WithSkills(skillList...),
		WithAgentWorkDir(effectiveWorkDir),
		WithParallelTools(true),
		// File operation tools: 30s
		WithToolTimeout("Glob", 30*time.Second),
		WithToolTimeout("Grep", 30*time.Second),
		WithToolTimeout("Read", 30*time.Second),
		WithToolTimeout("Write", 30*time.Second),
		WithToolTimeout("Edit", 30*time.Second),
		// Network tools: 10min
		WithToolTimeout("WebFetch", 10*time.Minute),
		WithToolTimeout("WebSearch", 10*time.Minute),
	}
	if tmpl.IsLeader {
		// L2 can enable PriorityMailbox for high-priority delivery of L3 results
		// Not enabled for now; L2 synchronously blocks waiting for L3, so priority is not needed
	}

	// 4b. Apply CreateOptions: extra tools and system prompt
	if len(opts.ExtraTools) > 0 {
		agentOpts = append(agentOpts, WithTools(opts.ExtraTools...))
	}
	if opts.ExtraSystemPrompt != "" {
		def.SystemPrompt += "\n\n" + opts.ExtraSystemPrompt
	}
	if opts.SchedulingPending {
		agentOpts = append(agentOpts, WithSchedulingPending())
	}

	// 5. Create Agent
	a = NewAgent(def, llm, f.log, agentOpts...)
	a.SetMCPServers(mcpServers)
	a.targets = catalog
	if f.workDir != "" {
		a.globalDir = filepath.Join(f.workDir, "persona", "global")
	}
	// L1 delegates to a copy of the leader template that is not marked as one.
	if f.harnessTasks.Pool != nil && harnessLeader {
		a.harnessTask = f.harnessTasks.engine(a, tmpl)
	}

	// 7. Create ContextWindow
	//   Use the context window size from the model config; fallback to DefaultContextWindow if not configured
	maxTokens := def.ContextWindow
	if maxTokens <= 0 {
		maxTokens = DefaultContextWindow
	}
	cw := ctxwin.NewContextWindow(maxTokens, 2000, 0, ctxwin.NewTokenizer())
	if a.Def.SystemPrompt != "" {
		cw.Push(ctxwin.RoleSystem, a.Def.SystemPrompt)
	}
	if a.Def.ProjectInstructions != "" {
		cw.Push(ctxwin.RoleUser, a.Def.ProjectInstructions, ctxwin.WithProjectInstructions())
	}

	// 8. Register to registry
	if err := f.registry.Register(a); err != nil {
		return nil, nil, fmt.Errorf("factory: register agent %q: %w", tmpl.ID, err)
	}

	// 9. Start Agent
	if err := a.Start(ctx); err != nil {
		f.registry.Unregister(a.InstanceID)
		return nil, nil, fmt.Errorf("factory: start agent %q: %w", tmpl.ID, err)
	}

	return a, cw, nil
}

// projectResources holds all project-level configuration loaded from .claude/.
type projectResources struct {
	agents        []AgentTemplate
	skills        []*skill.Skill
	mcpCfg        *mcp.Config
	projectPrompt string // AGENTS.md or CLAUDE.md content
}

// loadProjectResources loads all project-level configuration from the project
// directory's .claude/ folder (and AGENTS.md/CLAUDE.md in the project root).
//
// Loaded resources:
//   - .claude/agents/*.md   → project-level agent definitions
//   - .claude/skills/*/SKILL.md → project-level skills
//   - .claude/mcp.json      → project-level MCP server config
//   - AGENTS.md / CLAUDE.md → initial project instructions as user input
func (f *DefaultFactory) loadProjectResources(projectDir string) projectResources {
	var res projectResources
	if f.isTemporaryWorkspace(projectDir) {
		// Scratch files are task data, not implicit project configuration.
		return res
	}

	// 1. AGENTS.md or CLAUDE.md (project root)
	agentsMDPath := filepath.Join(projectDir, "AGENTS.md")
	claudeMDPath := filepath.Join(projectDir, "CLAUDE.md")
	if data, err := os.ReadFile(agentsMDPath); err == nil {
		res.projectPrompt = "\n\n# Project Instructions (from AGENTS.md)\n\n" + string(data)
	} else if data, err := os.ReadFile(claudeMDPath); err == nil {
		res.projectPrompt = "\n\n# Project Instructions (from CLAUDE.md)\n\n" + string(data)
	}

	// 2. .claude/agents/*.md
	agentsDir := filepath.Join(projectDir, ".claude", "agents")
	if agents, err := LoadAgentTemplates(agentsDir); err == nil {
		res.agents = agents
		if f.log != nil && len(agents) > 0 {
			f.log.InfoContext(context.Background(), logger.CatConfig,
				"loadProjectResources: loaded project agents",
				"count", len(agents), "project", projectDir)
		}
	}

	// 3. .claude/skills/
	skillsDir := filepath.Join(projectDir, ".claude", "skills")
	if skills, err := skill.LoadSkillsFromDir(skillsDir); err == nil {
		res.skills = skills
		if f.log != nil && len(skills) > 0 {
			f.log.InfoContext(context.Background(), logger.CatConfig,
				"loadProjectResources: loaded project skills",
				"count", len(skills), "project", projectDir)
		}
	}

	// 4. .claude/mcp.json
	mcpPath := filepath.Join(projectDir, ".claude", "mcp.json")
	if data, err := os.ReadFile(mcpPath); err == nil {
		var cfg mcp.Config
		if json.Unmarshal(data, &cfg) == nil && len(cfg.Servers) > 0 {
			res.mcpCfg = &cfg
			if f.log != nil {
				f.log.InfoContext(context.Background(), logger.CatConfig,
					"loadProjectResources: loaded project MCP config",
					"servers", len(cfg.Servers), "project", projectDir)
			}
		}
	}

	return res
}

func (f *DefaultFactory) isTemporaryWorkspace(dir string) bool {
	if f.workDir == "" {
		return false
	}
	within := func(root, path string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	root := filepath.Join(f.workDir, "workspace")
	if within(root, dir) {
		return true
	}
	// Delegated paths may use a symlink or the platform's canonical spelling.
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	return err == nil && within(resolvedRoot, resolvedDir)
}

// ─── Template loading ──────────────────────────────────────────────────────

// LoadAgentTemplates scans the agents directory and parses all .md files into AgentTemplate
//
// Returns all agent templates (without filtering IsLeader); the caller decides how to use them.
func LoadAgentTemplates(agentsDir string) ([]AgentTemplate, error) {
	agentFiles, err := prompt.LoadAgentFiles(agentsDir)
	if err != nil {
		return nil, err
	}

	var templates []AgentTemplate
	for _, af := range agentFiles {
		fm := af.Frontmatter
		id := strings.TrimSpace(fm.ID)
		if id == "" {
			id = fm.Name
		}
		tmpl := AgentTemplate{
			ID:              strings.ToLower(id),
			Name:            fm.Name,
			Description:     fm.Description,
			SystemPrompt:    af.Body,
			ModelID:         fm.Model,
			ReasoningEffort: fm.ReasoningEffort,
			IsLeader:        fm.IsLeader,
			Group:           fm.Group,
			MCPServers:      fm.MCPServers,
			Harness:         fm.Harness,
			Channels:        fm.Channels,
			NotifyChannel:   fm.NotifyChannel,
		}
		templates = append(templates, tmpl)
	}

	return templates, nil
}

// LoadSkillAgentTemplate attempts to load an agent template from a skill's agents/ subdirectory.
func LoadSkillAgentTemplate(skillDir string, agentName string) (AgentTemplate, bool) {
	if skillDir == "" || agentName == "" {
		return AgentTemplate{}, false
	}
	agentsDir := filepath.Join(skillDir, "agents")
	if fi, err := os.Stat(agentsDir); err == nil && fi.IsDir() {
		if tmpls, err := LoadAgentTemplates(agentsDir); err == nil {
			for _, t := range tmpls {
				if strings.EqualFold(t.ID, agentName) || strings.EqualFold(t.Name, agentName) {
					return t, true
				}
			}
		}
	}
	return AgentTemplate{}, false
}

// visibleWorkers returns the merged list of global agent templates in the same group as tmpl + project-level agent templates.
// Project-level agents override global agents with the same ID.
// Used to inject delegate_* tools for L2 leaders.
func visibleWorkers(templates map[string]AgentTemplate, tmpl AgentTemplate, projectAgents []AgentTemplate) []AgentTemplate {
	merged := make(map[string]AgentTemplate)

	// Global workers from the same group
	for _, t := range templates {
		if t.IsLeader || t.ID == tmpl.ID {
			continue
		}
		if t.Group == tmpl.Group && t.Group != "" {
			merged[t.ID] = t
		}
	}

	// Project-level workers override global ones with the same ID
	for _, t := range projectAgents {
		if t.IsLeader || t.ID == tmpl.ID {
			continue
		}
		merged[t.ID] = t
	}

	var workers []AgentTemplate
	for _, t := range merged {
		workers = append(workers, t)
	}
	return workers
}

// findLeaderTemplate finds a leader template by ID (case-insensitive).
func findLeaderTemplate(templates map[string]AgentTemplate, id string) (AgentTemplate, bool) {
	for _, t := range templates {
		if t.IsLeader && strings.EqualFold(t.ID, id) {
			return t, true
		}
	}
	return AgentTemplate{}, false
}

// isTeamLeader reports whether tmpl is a team's leader. A caller may create a
// leader with IsLeader cleared (the L1 delegate resolver does), so the template
// index is consulted as well.
func isTeamLeader(tmpl AgentTemplate, templates map[string]AgentTemplate) bool {
	if tmpl.Group == "" {
		return false
	}
	if tmpl.IsLeader {
		return true
	}
	leader, ok := findLeaderTemplate(templates, tmpl.ID)
	return ok && strings.EqualFold(leader.Group, tmpl.Group)
}

// templatesSlice converts the internal template map to a slice for APIs
// that accept []AgentTemplate (e.g., Supervisor.WireSpawnFns).
func templatesSlice(templates map[string]AgentTemplate) []AgentTemplate {
	out := make([]AgentTemplate, 0, len(templates))
	for _, t := range templates {
		out = append(out, t)
	}
	return out
}

// ─── L2 System Prompt three-segment concatenation ─────────────────────────────────────────────

// buildL2SystemPrompt builds a three-segment System Prompt for the L2 Supervisor.
//
// Segment 1 (User Defined Area): User's business Role + System Prompt
// Segment 2 (Dynamic Capability Area): Same-Group Agents Directory + MCP Servers
// Segment 3 (Framework Mandatory Area): Immutable underlying contract, emitted before dynamic catalogs for stable prompt prefixes.
func buildL2SystemPrompt(tmpl AgentTemplate, templates map[string]AgentTemplate, _ map[string]prompt.GroupFile, planDir, workDir, exploreDir string, projectAgents []AgentTemplate, hasPermanentMemory bool) string {
	var b strings.Builder

	// ── Identity ──────────────────────────────────────────
	b.WriteString("# Identity\n\n")
	fmt.Fprintf(&b, "You are %s.\n\n", tmpl.Name)
	b.WriteString("Your responses must be extremely concise and direct. Answer exactly what is asked without any unnecessary fluff, conversational filler, or pleasantries.\n\n")

	// ── Segment 1: User Defined Area ──────────────────────────────
	// tmpl.SystemPrompt is a markdown body, containing the user's custom full role definition
	// tmpl.Description serves as a fallback only when SystemPrompt is empty
	if tmpl.SystemPrompt != "" {
		b.WriteString(tmpl.SystemPrompt)
		b.WriteString("\n\n")
	} else if tmpl.Description != "" {
		b.WriteString("# Role\n")
		b.WriteString(tmpl.Description)
		b.WriteString("\n\n")
	}

	// ── Stable identity and framework prefix ─────────────────────────────
	// Keep the immutable contract before the dynamic target catalogs so repeated
	// turns can reuse the largest stable prompt prefix.
	b.WriteString("# Working Directory\n\nFile and shell operations run in the current working directory by default; relative paths resolve against it.\n\n")

	// Inject the supervisor-specific executor policy. The dynamic worker and
	// visible-target sections below provide data only; they do not redefine it.
	b.WriteString(prompt.L2ExecutionOwnershipPolicy)
	b.WriteString("\n\n")
	b.WriteString(prompt.MemoryUsePolicy)
	b.WriteString("\n\n")

	var dynamic strings.Builder

	// ── Segment 3: Framework Mandatory Area ──────────────────────────────
	b.WriteString(prompt.EnvSection(workDir, exploreDir, false, false))
	b.WriteString("\n\n")
	if hasPermanentMemory {
		b.WriteString(prompt.MemoryEngineSection)
		b.WriteString("\n\n")
	}
	b.WriteString(prompt.RenderSharedRules(planDir, exploreDir))
	b.WriteString(prompt.L2Directives)
	if hasMCPServer(tmpl.MCPServers, "builtin-lsp") {
		b.WriteString(prompt.LSPToolAwarenessSection)
	}

	// Same-group Agents Directory (excluding the leader itself) + merged project-level agents
	mergedWorkers := make(map[string]AgentTemplate)
	for id, t := range templates {
		if id == tmpl.ID || t.IsLeader {
			continue
		}
		if tmpl.Group != "" && t.Group == tmpl.Group {
			mergedWorkers[CanonicalTargetID(t)] = t
		}
	}
	// Project-level agents override global agents with the same ID
	for _, t := range projectAgents {
		if t.ID == tmpl.ID || t.IsLeader {
			continue
		}
		mergedWorkers[CanonicalTargetID(t)] = t
	}
	if len(mergedWorkers) > 0 {
		dynamic.WriteString("# Available Workers\n\n")
		dynamic.WriteString("You can delegate tasks to the following workers:\n\n")
		workerIDs := make([]string, 0, len(mergedWorkers))
		for id := range mergedWorkers {
			workerIDs = append(workerIDs, id)
		}
		sort.Strings(workerIDs)
		for _, id := range workerIDs {
			peer := mergedWorkers[id]
			desc := peer.Description
			if desc == "" {
				desc = "no description"
			}
			fmt.Fprintf(&dynamic, "- **%s** (target=%s): %s\n", peer.Name, CanonicalTargetID(peer), desc)
		}
		dynamic.WriteString("\n")
	}

	// 2b-peer. Peer Teams (cross-team collaboration)
	// List other team leaders so the L2 knows who it can ask for help.
	peerLeaders := VisibleLeaderTargets(templates, tmpl)
	if len(peerLeaders) > 0 {
		dynamic.WriteString("# Peer Teams (Cross-Team Collaboration)\n\n")
		dynamic.WriteString("Use the canonical target IDs below in delegate calls. Use inspect_delegation for progress or detail questions; do not dispatch a new task only to check status.\n\n")
		dynamic.WriteString("## Available Peer Teams\n\n")
		for _, peer := range peerLeaders {
			desc := peer.Description
			if desc == "" {
				desc = "no description"
			}
			fmt.Fprintf(&dynamic, "- **%s** (target=%s): %s\n", peer.DisplayName, peer.ID, desc)
		}
		dynamic.WriteString("\n")
		dynamic.WriteString("## Rules\n")
		dynamic.WriteString("- Peer help is for SUB-TASKS within your current task. Do NOT outsource the entire task.\n")
		dynamic.WriteString("- Do NOT form delegation loops (system enforced, auto-rejected).\n")
		dynamic.WriteString("- If a peer team is unreachable, report the blocker to the caller with details.\n\n")
	}

	// 2c. MCP Servers
	if len(tmpl.MCPServers) > 0 {
		dynamic.WriteString("# Available MCP Servers\n\n")
		for _, name := range tmpl.MCPServers {
			fmt.Fprintf(&dynamic, "- %s\n", name)
		}
		dynamic.WriteString("\n")
	}
	b.WriteString(dynamic.String())
	return b.String()
}

// ─── L3 System Prompt Two-Segment Assembly ─────────────────────────────────────────────

func hasMCPServer(servers []string, target string) bool {
	for _, s := range servers {
		if s == target {
			return true
		}
	}
	return false
}

// buildL3SystemPrompt builds a two-segment System Prompt for the L3 Worker.
//
// Segment 1 (User Defined Area): User's business Role + System Prompt
// Segment 2 (Framework Mandatory Area): Immutable underlying contract
func buildL3SystemPrompt(tmpl AgentTemplate, groups map[string]prompt.GroupFile, planDir, workDir, exploreDir string) string {
	var b strings.Builder

	// ── Identity ──────────────────────────────────────────
	b.WriteString("# Identity\n\n")
	fmt.Fprintf(&b, "You are %s.\n\n", tmpl.Name)
	b.WriteString("Your responses must be extremely concise and direct. Answer exactly what is asked without any unnecessary fluff, conversational filler, or pleasantries.\n\n")

	// ── Segment 1: User Defined Area ──────────────────────────────
	if tmpl.SystemPrompt != "" {
		b.WriteString(tmpl.SystemPrompt)
		b.WriteString("\n\n")
	} else if tmpl.Description != "" {
		b.WriteString("# Role\n")
		b.WriteString(tmpl.Description)
		b.WriteString("\n\n")
	}

	// ── Working Directory (Static instructions for 100% prompt cache hit rate) ──
	b.WriteString("# Working Directory\n\nFile and shell operations run in the current working directory by default; relative paths resolve against it.\n\n")

	// ── Segment 2: Framework Mandatory Area ──────────────────────────────
	b.WriteString(prompt.EnvSection(workDir, exploreDir, false, false))
	b.WriteString("\n\n")
	b.WriteString(prompt.RenderSharedRules(planDir, exploreDir))
	b.WriteString(prompt.L3Directives)
	if hasMCPServer(tmpl.MCPServers, "builtin-lsp") {
		b.WriteString(prompt.LSPToolAwarenessSection)
	}

	return b.String()
}
