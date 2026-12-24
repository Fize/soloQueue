package session

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/drivers"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/memory/timeline"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
	"github.com/xiaobaitu/soloqueue/internal/router"
	"github.com/xiaobaitu/soloqueue/internal/runtime"
	"github.com/xiaobaitu/soloqueue/internal/tasktype"
	"github.com/xiaobaitu/soloqueue/internal/team"
	"github.com/xiaobaitu/soloqueue/internal/transcript"
)

// summaryRequestID returns the request that explicitly asked for a compaction.
// Automatic compactions belong to no request and stay hidden from the chat.
func summaryRequestID(ctx context.Context) string {
	if compactionReason(ctx) != compactionReasonUserCommand {
		return ""
	}
	return telemetry.MetadataFromContext(ctx).RequestID
}

// summaryItemID binds an explicit compaction summary to the live item that
// the /compact request published for it.
func summaryItemID(ctx context.Context) string {
	if requestID := summaryRequestID(ctx); requestID != "" {
		return transcript.OutputItemID(requestID, 0)
	}
	return ""
}

func timelineTemporalParts(parts []ctxwin.TemporalPart) []timeline.TemporalPartPayload {
	if len(parts) == 0 {
		return nil
	}
	out := make([]timeline.TemporalPartPayload, len(parts))
	for i, part := range parts {
		var timestamp string
		if !part.Timestamp.IsZero() {
			timestamp = part.Timestamp.Format(time.RFC3339Nano)
		}
		out[i] = timeline.TemporalPartPayload{
			Content:         part.Content,
			Timestamp:       timestamp,
			ExposeTimestamp: part.ExposeTimestamp,
			RequestID:       part.RequestID,
			Source:          part.Source.Clone(),
		}
	}
	return out
}

// timelinePushHook persists every ContextWindow push to the session timeline,
// including the transcript identity stamped by the Session.
func timelinePushHook(tl *timeline.Writer, agentID string, sessLog *logger.Logger) ctxwin.PushHook {
	return func(msg ctxwin.Message) {
		var toolCalls []timeline.ToolCallRec
		for _, tc := range msg.ToolCalls {
			toolCalls = append(toolCalls, timeline.ToolCallRec{
				ID:        tc.ID,
				Type:      tc.Type,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			})
		}
		var files []timeline.FileAttachment
		for _, f := range msg.Files {
			files = append(files, timeline.FileAttachment{Name: f.Name, Path: f.Path})
		}
		if err := tl.AppendMessage(&timeline.MessagePayload{
			Role:                  string(msg.Role),
			Content:               msg.Content,
			Timestamp:             msg.Timestamp.Format(time.RFC3339Nano),
			ReasoningContent:      msg.ReasoningContent,
			Name:                  msg.Name,
			ToolCallID:            msg.ToolCallID,
			ToolCalls:             toolCalls,
			Files:                 files,
			IsEphemeral:           msg.IsEphemeral,
			IsProjectInstructions: msg.IsProjectInstructions,
			AgentID:               agentID,
			ExposeTimestamp:       msg.ExposeTimestamp,
			TemporalParts:         timelineTemporalParts(msg.TemporalParts),
			RequestID:             msg.RequestID,
			Source:                msg.Source.Clone(),
			ItemID:                msg.ItemID,
			Seq:                   msg.Seq,
		}); err != nil && sessLog != nil {
			sessLog.Error(logger.CatActor, "timeline append failed",
				"err", err.Error(), "role", string(msg.Role), "agent_id", agentID)
		}
	}
}

// Builder encapsulates session creation logic. Each Build() call produces
// an independent session with its own agent, context window, and timeline writer.
type Builder struct {
	RT         *runtime.Stack
	WorkDir    string
	Cfg        *config.GlobalService
	ConsoleLog bool

	l1LoggerMu sync.Mutex
	l1Logger   *logger.Logger
}

func (b *Builder) l1SessionLogger() (*logger.Logger, error) {
	b.l1LoggerMu.Lock()
	defer b.l1LoggerMu.Unlock()
	if b.l1Logger != nil {
		return b.l1Logger, nil
	}
	l, err := b.newSessionLogger()
	if err != nil {
		return nil, err
	}
	b.l1Logger = l
	return l, nil
}

// NewBuilder creates a Builder instance.
func NewBuilder(rt *runtime.Stack, workDir string, cfg *config.GlobalService, consoleLog bool) *Builder {
	return &Builder{
		RT:         rt,
		WorkDir:    workDir,
		Cfg:        cfg,
		ConsoleLog: consoleLog,
	}
}

// newSessionLogger creates a session-level logger from the current settings.
func (b *Builder) newSessionLogger() (*logger.Logger, error) {
	settings := b.Cfg.Get()
	return logger.System(b.WorkDir,
		logger.WithLevel(logger.ParseLogLevel(settings.Log.Level)),
		logger.WithConsole(b.ConsoleLog),
		logger.WithFile(settings.Log.File),
	)
}

// newTimelineWriter creates a timeline writer for the given directory.
func (b *Builder) newTimelineWriter(dir string, sessLog *logger.Logger) (*timeline.Writer, error) {
	settings := b.Cfg.Get()
	policy := settings.EffectiveStorage().SessionHistory
	tlMaxBytes := int64(policy.MaxFileMB) * 1024 * 1024
	return timeline.NewWriter(dir, "timeline", tlMaxBytes, policy.RetentionDays, timeline.WithWriterLogger(sessLog))
}

// Build creates a new session with its own agent, context window, and
// timeline writer. Implements AgentFactory signature.
func (b *Builder) Build(ctx context.Context, teamID string) (*agent.Agent, *ctxwin.ContextWindow, *timeline.Writer, error) {
	return b.buildL1(ctx, teamID, "")
}

func (b *Builder) buildL1(ctx context.Context, teamID, cronLogDir string) (*agent.Agent, *ctxwin.ContextWindow, *timeline.Writer, error) {
	var a *agent.Agent
	isCronBuild := cronLogDir != ""
	// L1 orchestrator uses a fixed agent ID so timeline replays are deterministic
	// across restarts and never mix with old sessions.
	agentID := "l1-agent"

	// Snapshot configuration-derived fields (concurrency-safe, each Build uses latest hot-reload values).
	defModel := b.RT.ReadDefaultModel()
	llmClient := b.RT.ReadLLMClient()
	toolsCfg := b.RT.ReadToolsCfg()

	effectiveModelID := defModel.APIModel
	if effectiveModelID == "" {
		effectiveModelID = defModel.ID
	}
	thinkingEnabled, thinkingType, reasoningEffort := config.ThinkingParams(defModel, b.RT.ReadDefaultEffort())
	def := agent.Definition{
		ID:              agentID,
		Name:            prompt.ReadSoulName(b.RT.PromptCfg),
		Kind:            agent.KindCustom,
		ModelID:         effectiveModelID,
		Temperature:     defModel.Generation.Temperature,
		MaxTokens:       defModel.Generation.MaxTokens,
		ThinkingEnabled: thinkingEnabled,
		ThinkingType:    thinkingType,
		ReasoningEffort: reasoningEffort,
		MaxIterations:   200,
		ProviderID:      defModel.ProviderID,
		ContextWindow:   defModel.ContextWindow,
		SystemPrompt:    b.RT.SystemPrompt,
		Channels:        b.RT.L1Channels,
		NotifyChannel:   b.RT.L1NotifyChannel,
	}

	effectiveTeam := teamID
	if effectiveTeam == "" {
		effectiveTeam = "default"
	}
	var sessLog *logger.Logger
	var err error
	if isCronBuild {
		sessLog, err = b.newSessionLogger()
	} else {
		sessLog, err = b.l1SessionLogger()
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("build session logger: %w", err)
	}
	ownsSessionLogger := isCronBuild
	defer func() {
		if ownsSessionLogger {
			_ = sessLog.Close()
		}
	}()

	// Tools: built-in tools plus DelegateTool (async mode: assistant -> Team)
	sessionToolsCfg := toolsCfg
	sessionToolsCfg.WorkDir = b.WorkDir
	sessionToolsCfg.Logger = sessLog
	sessionToolsCfg.TeamStore = b.RT.TeamStore
	// Only the interactive L1 session manages scheduled tasks. A scheduled run
	// must never create, modify, or delete scheduled tasks, including itself.
	sessionToolsCfg.ManageCron = !isCronBuild
	// A scheduled run has nobody to open or stop a dev server.
	if isCronBuild {
		sessionToolsCfg.Previews = nil
	}
	baseTools := tools.BuildBase(sessionToolsCfg)
	if b.RT.MemoryEngine != nil {
		baseTools = append(baseTools, tools.BuildMemory(sessionToolsCfg, b.RT.MemoryEngine.BindL1())...)
	}
	if isCronBuild {
		// The scheduled run's root agent reports through SubmitCronResult.
		baseTools = append(baseTools, tools.NewSubmitCronResultTool())
		// Scheduled runs may import external todos into the errand inbox.
		if t := tools.NewSyncErrandsTool(sessionToolsCfg.ErrandStore); t != nil {
			baseTools = append(baseTools, t)
		}
	}

	// Auto-reload: wrap file-writing tools so writes to agents/ or groups/ dirs
	// trigger automatic parsing and instantiation.
	autoReloadCfg := &team.AutoReloadConfig{
		AgentsDir:    filepath.Join(b.WorkDir, "agents"),
		GroupsDir:    filepath.Join(b.WorkDir, "groups"),
		AgentFactory: b.RT.AgentFactory,
		Logger:       sessLog,
		OnWorkerCreated: func(ctx context.Context, name, group string, ag *agent.Agent, tmpl agent.AgentTemplate) {
			supervisors := b.RT.SupervisorsSnapshot()
			for _, sv := range supervisors {
				if sv.Group() == group {
					sv.AdoptChild(ag)
					l2 := sv.Agent()
					if l2.HasTool("delegate") {
						sessLog.Info(logger.CatActor, "auto-reload: worker adopted & delegate tool active",
							"name", name, "group", group)
						return
					}
					sessLog.Info(logger.CatActor, "auto-reload: worker adopted & spawn fn wired",
						"name", name, "group", group)
					return
				}
			}
		},
	}
	for i, t := range baseTools {
		switch t.Name() {
		case "Write", "Edit":
			baseTools[i] = team.WrapWithAutoReload(t, autoReloadCfg)
		}
	}

	// Tool availability does not determine routing. The prompt's execution
	// ownership contract chooses between direct execution and a Team.
	allTools := baseTools

	// Add inspect_agent tool for L1 to query all agent status
	inspectTool := tools.NewInspectAgentTool(agent.RegistryInspectQuery(b.RT.AgentRegistry))
	allTools = append(allTools, inspectTool)

	// Only the interactive L1 session maintains learned rules; the quote check
	// reads this session's context window, which is created further below.
	var l1Window *ctxwin.ContextWindow
	if !isCronBuild && b.RT.PromptCfg != nil && b.RT.PromptCfg.GlobalDir != "" {
		allTools = append(allTools, tools.NewManageRuleTool(b.RT.PromptCfg.GlobalDir,
			newUserQuoteCheck(func() *ctxwin.ContextWindow { return l1Window }), sessLog))
	}
	// Only the interactive L1 manages errands for the user. Scheduled runs,
	// L2 teams and skill forks never receive this tool.
	if !isCronBuild {
		if t := tools.NewManageErrandsTool(sessionToolsCfg); t != nil {
			allTools = append(allTools, t)
		}
	}

	// Skills: use the global registry of installed skills.
	skillList := b.RT.SkillRegistry.Skills()

	// Keep SkillTool registered when the catalog is empty so an L1 session can
	// discover skills installed through ClawHub after startup.
	// Fork spawn function: creates a temporary child agent to execute a fork-mode skill
	forkSpawn := func(ctx context.Context, s *skill.Skill, content, args string) (iface.Locatable, func(), error) {
		var basePrompt string
		if s.Agent != "" {
			// 1. Try loading base agent template from the skill's own agents/ directory
			if baseTmpl, ok := agent.LoadSkillAgentTemplate(s.Dir, s.Agent); ok {
				basePrompt = baseTmpl.SystemPrompt
			} else {
				// 2. Fallback to templates stack
				for i := range b.RT.AllTemplates {
					if strings.EqualFold(b.RT.AllTemplates[i].ID, s.Agent) {
						basePrompt = b.RT.AllTemplates[i].SystemPrompt
						break
					}
				}
			}
		}

		finalSystemPrompt := prompt.BuildSkillForkSystemPrompt(basePrompt, content)

		forkDef := agent.Definition{
			ID:           fmt.Sprintf("skill-fork-%s", s.ID),
			ModelID:      def.ModelID,
			SystemPrompt: finalSystemPrompt,
		}
		// Skill forks never manage scheduled tasks.
		forkCfg := sessionToolsCfg
		forkCfg.ManageCron = false
		forkTools := tools.BuildBase(forkCfg)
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
		child := agent.NewAgent(forkDef, llmClient, sessLog,
			agent.WithTools(forkTools...),
			agent.WithAgentWorkDir(b.WorkDir),
			agent.WithParallelTools(true),
		)
		if err := child.Start(ctx); err != nil {
			return nil, nil, fmt.Errorf("start fork agent: %w", err)
		}
		cleanup := func() { child.Stop(5) }
		return &agent.LocatableAdapter{Agent: child}, cleanup, nil
	}

	skillOpts := []skill.SkillToolOption{skill.WithSkillLogger(sessLog), skill.WithAgentID(def.ID)}
	if b.RT.SharedDB != nil {
		skillOpts = append(skillOpts, skill.WithInvocationStats(skill.NewSQLiteInvocationStats(b.RT.SharedDB)))
	}
	skillTool := skill.NewSkillTool(b.RT.SkillRegistry, forkSpawn, skillOpts...)
	allTools = append(allTools, skillTool)

	// Inject unified delegate tool for L1 agent
	delegateResolver := func(ctx context.Context, name, systemPrompt, modelID, task, workDir, skillID string) (iface.Locatable, bool, error) {
		if tools.DynamicWorkerRequested(ctx) {
			tmpl := agent.AgentTemplate{ID: "temporary-" + uuid.NewString(), Name: name, Description: "Temporary task executor", SystemPrompt: systemPrompt, MCPServers: b.RT.L1MCPServers()}
			child, _, err := b.RT.AgentFactory.Create(ctx, tmpl, workDir)
			if err != nil {
				return nil, false, err
			}
			sv := agent.NewSupervisor(child, b.RT.AgentFactory, sessLog)
			b.RT.AddSupervisor(sv)
			return agent.NewSelfReapableAdapterWithCleanup(child, sv, func() { b.RT.RemoveSupervisor(sv) }), true, nil
		}
		// Resolve the prompt-visible display name to the same canonical ID used by
		// the validator, registry and template lookup. This keeps legacy display
		// names working without creating a second target-resolution rule.
		b.RT.CfgMu.RLock()
		refs := make([]agent.TargetRef, 0, len(b.RT.AllTemplates))
		for _, leader := range b.RT.AllTemplates {
			if leader.IsLeader {
				refs = append(refs, agent.TargetRef{ID: agent.CanonicalTargetID(leader), DisplayName: leader.Name, Kind: agent.TargetLeader, Group: leader.Group, Description: leader.Description})
			}
		}
		b.RT.CfgMu.RUnlock()
		if ref, ok := agent.ResolveTarget(name, refs); ok {
			name = ref.ID
		}

		if loc, ok := b.RT.AgentRegistry.LocateIdleInWorkDir(name, workDir); ok {
			return loc, false, nil
		}

		var tmpl agent.AgentTemplate
		var ok bool
		var baseAgentName string
		var skillDir string

		if skillID != "" && b.RT.SkillRegistry != nil {
			if s, okSkill := b.RT.SkillRegistry.GetSkill(skillID); okSkill {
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
			tmpl, ok = agent.LoadSkillAgentTemplate(skillDir, name)
			if !ok && baseAgentName != "" {
				tmpl, ok = agent.LoadSkillAgentTemplate(skillDir, baseAgentName)
			}
		}

		if !ok && baseAgentName != "" {
			for i := range b.RT.AllTemplates {
				if strings.EqualFold(b.RT.AllTemplates[i].ID, baseAgentName) {
					tmpl = b.RT.AllTemplates[i]
					ok = true
					break
				}
			}
		}

		if !ok {
			for i := range b.RT.AllTemplates {
				if strings.EqualFold(b.RT.AllTemplates[i].ID, name) {
					tmpl = b.RT.AllTemplates[i]
					ok = true
					break
				}
			}
		}

		tmpl.ID = strings.ToLower(name)
		tmpl.Name = name
		tmpl.IsLeader = false

		if ok {
			if systemPrompt != "" {
				if tmpl.SystemPrompt != "" {
					tmpl.SystemPrompt = tmpl.SystemPrompt + "\n\n# Skill/Custom execution logic:\n" + systemPrompt
				} else {
					tmpl.SystemPrompt = systemPrompt
				}
			}
		} else {
			tmpl.Description = "Dynamic worker agent"
			tmpl.SystemPrompt = systemPrompt
		}

		child, _, err := b.RT.AgentFactory.Create(ctx, tmpl, workDir)
		if err != nil {
			return nil, false, err
		}
		sv := agent.NewSupervisor(child, b.RT.AgentFactory, sessLog)
		sv.WireSpawnFns(b.RT.AllTemplates)
		b.RT.AddSupervisor(sv)

		return agent.NewSelfReapableAdapterWithCleanup(child, sv, func() {
			b.RT.RemoveSupervisor(sv)
		}), true, nil
	}

	allowedTeam := func(name string) bool {
		b.RT.CfgMu.RLock()
		defer b.RT.CfgMu.RUnlock()
		refs := make([]agent.TargetRef, 0, len(b.RT.AllTemplates))
		for _, leader := range b.RT.AllTemplates {
			if leader.IsLeader {
				refs = append(refs, agent.TargetRef{ID: agent.CanonicalTargetID(leader), DisplayName: leader.Name, Kind: agent.TargetLeader, Group: leader.Group, Description: leader.Description})
			}
		}
		_, ok := agent.ResolveTarget(name, refs)
		return ok
	}
	dt := tools.NewDelegateTool("assistant", 0, delegateResolver, b.RT.AgentRegistry, sessLog, tools.WorkDirExplicitOrInherited,
		tools.WithAlwaysAsyncDelegation(), tools.WithTargetValidator(allowedTeam), tools.WithL1DynamicWorkers())
	dt.SkillInstructionsLook = func(skillID string) (string, string, string, bool) {
		if s, ok := b.RT.SkillRegistry.GetSkill(skillID); ok {
			return s.Instructions, s.Agent, s.Dir, true
		}
		return "", "", "", false
	}
	allTools = append(allTools, dt)

	// MCP tools for L1: register tools from agent.mcpServers whitelist.
	if b.RT.MCPManager != nil {
		for _, name := range b.RT.L1MCPServers() {
			mcpTools := b.RT.MCPManager.GetTools(ctx, name)
			if mcpTools != nil {
				allTools = append(allTools, mcpTools...)
			}
		}
	}

	a = agent.NewAgent(def, llmClient, sessLog,
		agent.WithTools(allTools...),
		agent.WithSkills(skillList...),
		agent.WithAgentWorkDir(b.WorkDir),
		agent.WithParallelTools(true),
		agent.WithPriorityMailbox(),
		agent.WithSchedulingPending(),
		agent.WithToolTimeout("Glob", 30*time.Second),
		agent.WithToolTimeout("Grep", 30*time.Second),
		agent.WithToolTimeout("Read", 30*time.Second),
		agent.WithToolTimeout("Write", 30*time.Second),
		agent.WithToolTimeout("Edit", 30*time.Second),
		agent.WithToolTimeout("WebFetch", 10*time.Minute),
		agent.WithToolTimeout("WebSearch", 10*time.Minute),
	)
	registeredInstanceID := ""
	ownsRegistryEntry := false
	// A per-run Cron L1 is owned and addressed directly by its temporary
	// Session. Publishing it in the global registry would expose a duplicate
	// l1-agent to ordinary locators and UI enumeration.
	if !isCronBuild {
		if err := b.RT.AgentRegistry.Register(a); err != nil {
			return nil, nil, nil, fmt.Errorf("register L1 agent: %w", err)
		}
		registeredInstanceID = a.InstanceID
		ownsRegistryEntry = true
	}
	defer func() {
		if ownsRegistryEntry {
			b.RT.AgentRegistry.Unregister(registeredInstanceID)
		}
	}()

	// Set the OnLeaderCreated hook after agent construction so the closure
	// can reference 'a'. The hook fires when a leader agent file is written
	// and auto-instantiated — it dynamically registers a delegate_* tool on L1.
	autoReloadCfg.OnLeaderCreated = func(ctx context.Context, name, group string, ag *agent.Agent, _ agent.AgentTemplate) {
		cleanupSupervisor := func(sv *agent.Supervisor) {
			if sv == nil || sv.Agent() == nil {
				return
			}
			_ = sv.Agent().Stop(10 * time.Second)
			_ = sv.ReapAll(10 * time.Second)
			if b.RT.AgentFactory != nil && b.RT.AgentFactory.Registry() != nil {
				b.RT.AgentFactory.Registry().Unregister(sv.Agent().InstanceID)
			}
			b.RT.RemoveSupervisor(sv)
		}

		// If a supervisor for this leader template already exists, reap the
		// old leader (stop + unregister) before creating the new one.
		var oldSV *agent.Supervisor
		for _, sv := range b.RT.SupervisorsSnapshot() {
			if sv.Agent() != nil && strings.EqualFold(sv.Agent().Def.ID, name) {
				oldSV = sv
				break
			}
		}
		if oldSV != nil {
			cleanupSupervisor(oldSV)
			sessLog.Info(logger.CatActor, "auto-reload: reaped old leader",
				"name", name, "group", group)
		}

		sv := agent.NewSupervisor(ag, b.RT.AgentFactory, sessLog)
		sv.WireSpawnFns(b.RT.AllTemplates)
		sv.SetGroup(group)
		b.RT.AddSupervisor(sv)
		sessLog.Info(logger.CatActor, "auto-reload: leader supervisor created",
			"name", name, "group", group)

		// Register supervisor-scoped inspect_agent for the auto-reloaded leader.
		if err := ag.RegisterTool(tools.NewInspectAgentTool(agent.SupervisorInspectQuery(sv))); err != nil {
			sessLog.Warn(logger.CatActor, "register inspect_agent for auto-reload leader failed",
				"name", name, "err", err.Error())
		}

		if a.HasTool("delegate") {
			return
		}
	}

	if isCronBuild {
		tl, timelineErr := b.newTimelineWriter(cronLogDir, sessLog)
		if timelineErr != nil {
			return nil, nil, nil, fmt.Errorf("build L1 cron timeline writer: %w", timelineErr)
		}
		effectiveCW := def.ContextWindow
		if effectiveCW <= 0 {
			effectiveCW = agent.DefaultContextWindow
		}
		cw := ctxwin.NewContextWindow(
			effectiveCW,
			effectiveCW/10,
			0,
			b.RT.Tokenizer,
			ctxwin.WithCompactor(b.RT.Compactor),
		)
		cw.SetReplayMode(true)
		if def.SystemPrompt != "" {
			cw.Push(ctxwin.RoleSystem, def.SystemPrompt)
		}
		cw.SetReplayMode(false)
		if err := a.Start(context.Background()); err != nil {
			tl.Close()
			return nil, nil, nil, err
		}
		ownsRegistryEntry = false
		ownsSessionLogger = false
		return a, cw, tl, nil
	}

	// Timeline writer + push hook
	tlDir := filepath.Join(b.WorkDir, "logs", "timelines", effectiveTeam)
	tl, err := b.newTimelineWriter(tlDir, sessLog)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("build timeline writer: %w", err)
	}
	summaryHook := func(ctx context.Context, segments []ctxwin.SummarySegment, finalSummary string) {
		// Reflection completes within the compaction owner context, so cancellation
		// and shutdown cannot leave a detached LLM call behind.
		var raw strings.Builder
		for _, seg := range segments {
			raw.WriteString(FormatCtxwinMessages(seg.Msgs))
			raw.WriteString("\n")
		}
		var daily string
		if b.RT.MemoryManager != nil {
			daily, _ = b.RT.MemoryManager.ReadRecentMemory(1)
		}
		statePath := filepath.Join(b.WorkDir, "persona", "roles", "state.md")
		if err := UpdatePersonaStateAs(ctx, sessLog, b.RT.ReadLLMClient(), statePath, prompt.ReadSoulName(b.RT.PromptCfg), raw.String(), daily, time.Now(), b.RT.BackgroundModel()); err != nil {
			sessLog.Error(logger.CatApp, "persona reflection failed", "err", err.Error())
		}

		cutoff := time.Now().AddDate(0, 0, -7)
		cursor := time.Time{}
		if b.RT.MemoryManager != nil {
			cursor = b.RT.MemoryManager.LastRecordedAt()
		}
		var latest time.Time

		// Strip <memories> from the merged final summary once, so the timeline
		// record matches what the CW now stores. Per-segment memory routing
		// below still works off the per-segment summaries (their memories).
		_, finalClean := extractMemoriesFromSummary(finalSummary)

		// Emit a single timeline summary event from the merged finalSummary.
		// Per-segment summaries are still routed to long-term / short-term
		// memory below, but the chat UI now sees one consolidated segment.
		if finalClean != "" {
			if err := tl.AppendControl(&timeline.ControlPayload{
				Action:    "summary",
				Reason:    compactionReason(ctx),
				Content:   finalClean,
				RequestID: summaryRequestID(ctx),
				ItemID:    summaryItemID(ctx),
			}); err != nil {
				sessLog.Error(logger.CatActor, "timeline summary append failed",
					"err", err.Error(), "agent_id", agentID)
			}
		}

		for _, seg := range segments {
			// Dedup: skip messages already recorded by cursor
			filtered := filterMessagesSince(seg.Msgs, cursor)
			if len(filtered) == 0 {
				continue
			}

			// Extract <memories> block from the per-segment summary and save
			// separately to the long-term memory engine.
			memories, _ := extractMemoriesFromSummary(seg.Summary)
			for _, mem := range memories {
				if b.RT.MemoryEngine != nil {
					_, err := b.RT.MemoryEngine.BindL1().Ingest(context.Background(), engine.MemoryCandidate{
						Content:    mem,
						MemoryType: engine.MemoryTypeStableFact,
						SourceType: engine.SourceCompaction,
						SourceID:   effectiveTeam,
						Date:       seg.Date.Format("2006-01-02"),
						EventTime:  seg.Date.Format(time.RFC3339),
						Confidence: 0.8,
					})
					if err != nil {
						sessLog.Error(logger.CatActor, "memory extraction: save failed",
							"err", err.Error())
					}
				}
			}

			if seg.Date.Before(cutoff) {
				// >7 days old: the durable facts above may enter long-term
				// memory, while the full task summary remains in the timeline.
			} else if b.RT.MemoryManager != nil {
				// ≤7 days: short-term memory only (timeline event already
				// emitted above from the merged finalSummary).
				go func(date time.Time, msgs []ctxwin.Message) {
					defer func() {
						if r := recover(); r != nil {
							sessLog.Error(logger.CatApp, "memory record goroutine panic recovered",
								"panic", fmt.Sprintf("%v", r))
						}
					}()
					text := FormatCtxwinMessages(msgs)
					_ = b.RT.MemoryManager.RecordAt(context.Background(), text, date)
				}(seg.Date, filtered)
			}

			for _, m := range filtered {
				if m.Timestamp.After(latest) {
					latest = m.Timestamp
				}
			}
		}

		if b.RT.MemoryManager != nil && !latest.IsZero() {
			b.RT.MemoryManager.AdvanceLastRecordedAt(latest)
		}
	}

	pushHook := timelinePushHook(tl, agentID, sessLog)

	// ContextWindow + system prompt
	cw := ctxwin.NewContextWindow(
		defModel.ContextWindow,
		defModel.ContextWindow/10,
		0,
		b.RT.Tokenizer,
		ctxwin.WithPushHook(pushHook),
		ctxwin.WithSummaryHook(summaryHook),
		ctxwin.WithCompactionStatusHook(compactionStatusHook(tl, sessLog)),
		ctxwin.WithCompactor(b.RT.Compactor),
	)
	l1Window = cw
	// Push system prompt without writing to timeline. The timeline is a
	// conversation event stream; the system prompt is CW metadata, not
	// conversation — persisting it floods the timeline with duplicate
	// copies on every startup, evicting real history during replay.
	cw.SetReplayMode(true)
	if def.SystemPrompt != "" {
		cw.Push(ctxwin.RoleSystem, def.SystemPrompt)
	}

	// Replay all conversation turns since the last compact/clear boundary (maxTurns=0 = no limit).
	// This ensures ctxwin_used accurately reflects the real token count after restart.
	// UI history rendering uses its own paginated ReadTail calls with explicit limits.
	segments, _, err := timeline.ReadTail(tlDir, "timeline", 0, agentID)
	if err != nil {
		sessLog.Warn(logger.CatActor, "builder: ReadTail failed", "err", err.Error(), "dir", tlDir)
	} else if len(segments) == 0 {
		sessLog.Warn(logger.CatActor, "builder: ReadTail returned no segments", "dir", tlDir)
	} else {
		sessLog.Info(logger.CatActor, "builder: ReadTail returned segments, replaying", "segments", len(segments), "msgs", len(segments[0].Messages))
		timeline.ReplayInto(cw, segments)
	}
	cw.SetReplayMode(false)

	if err := a.Start(context.Background()); err != nil {
		tl.Close()
		return nil, nil, nil, err
	}
	// A successful return transfers lifecycle ownership to Session.
	// Until then Builder must roll back the exact pending generation it registered.
	ownsRegistryEntry = false
	return a, cw, tl, nil
}

func (b *Builder) ReconcileL1TeamCatalog(sess *Session, systemPrompt string) error {
	if sess == nil {
		return nil
	}
	// Queue first so a busy session applies the latest prompt on its next turn.
	sess.cw.QueuePrimarySystem(systemPrompt)
	flight, acquired := sess.acquireFlight()
	if !acquired {
		return ErrSessionBusy
	}
	defer sess.releaseFlight(flight)
	if sess.delegationPending.Load() {
		return ErrSessionBusy
	}
	return nil
}

// BuildFactory constructs the AgentFactory function used by SessionManager.
//
// consoleLog controls whether the session logger outputs to stderr
// (serve=settings.Log.Console).
func BuildFactory(rt *runtime.Stack, workDir string, cfg *config.GlobalService, consoleLog bool) AgentFactory {
	b := NewBuilder(rt, workDir, cfg, consoleLog)
	return b.Build
}

// BuildRouterFunc creates a TaskRouterFunc from the runtime Stack's task router.
// Returns nil if no router is configured (routing disabled).
func BuildRouterFunc(rt *runtime.Stack) TaskRouterFunc {
	if rt.TaskRouter == nil {
		return nil
	}
	rtr := rt.TaskRouter
	return func(ctx context.Context, prompt string, priorLevel string, history []ctxwin.PayloadMessage) (RouteResult, error) {
		prior, _ := tasktype.Parse(priorLevel)
		classification, err := rtr.Route(ctx, router.ClassifyInput{Text: prompt, PreviousTaskType: prior}, history)

		// Always record classification in usage_metrics for observability.
		// On error the level is empty and source is "error" — still valuable
		// for diagnosing classifier failures.
		if rt.SharedDB != nil {
			metadata := telemetry.MetadataFromContext(ctx)
			bgCtx := context.Background()

			level := classification.TaskType.String()
			source := string(classification.Source)
			if err != nil {
				source = "error"
			}
			providerID, modelID := effectiveModelIdentity(rt)

			go func() {
				_ = rt.SharedDB.InsertRouterClassification(
					bgCtx,
					telemetry.UsageRouter, // usageType
					metadata.TeamID,
					level,
					source,
				)
				status := telemetry.StatusSuccess
				if err != nil {
					status = telemetry.StatusError
				}
				_ = rt.SharedDB.InsertRouteDecisionMetric(bgCtx, db.RouteDecisionMetric{
					DecisionID:           uuid.NewString(),
					RequestID:            metadata.RequestID,
					SessionID:            metadata.SessionID,
					RunID:                metadata.RunID,
					TeamID:               metadata.TeamID,
					TaskType:             level,
					ProviderID:           providerID,
					ModelID:              modelID,
					ClassificationSource: source,
					Status:               status,
					DecidedAt:            time.Now().UTC(),
				})
			}()
		}

		if err != nil {
			return RouteResult{}, err
		}

		return RouteResult{Level: classification.TaskType.String()}, nil
	}
}

// effectiveModelIdentity reports the model the session will actually use. Task
// routing no longer picks models, so this is the configured default.
func effectiveModelIdentity(rt *runtime.Stack) (providerID, modelID string) {
	model := rt.ReadDefaultModel()
	if model == nil {
		return "", ""
	}
	modelID = model.APIModel
	if modelID == "" {
		modelID = model.ID
	}
	return model.ProviderID, modelID
}

// BuildMemoryHook creates a MemoryHook that records conversation segments
// to the short-term memory system.
func BuildMemoryHook(rt *runtime.Stack) MemoryHook {
	if rt.MemoryManager == nil {
		return nil
	}
	return func(ctx context.Context, conversationText string, recordedAt time.Time) {
		_ = rt.MemoryManager.RecordAt(ctx, conversationText, recordedAt)
	}
}

// extractMemoriesFromSummary parses a <memories> block from the compactor's
// output and returns:
//   - extracted: individual memory statements (each a concise fact worth saving)
//   - cleaned:   the summary with the <memories> block removed
//
// If no <memories> block is found, returns nil and the original text unchanged.
func extractMemoriesFromSummary(summary string) (extracted []string, cleaned string) {
	startTag := "<memories>"
	endTag := "</memories>"

	start := strings.Index(summary, startTag)
	if start < 0 {
		return nil, summary
	}
	end := strings.Index(summary[start+len(startTag):], endTag)
	if end < 0 {
		return nil, summary
	}
	end = start + len(startTag) + end + len(endTag)

	// Extract content between tags
	block := summary[start+len(startTag) : end-len(endTag)]
	lines := strings.Split(block, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		// Lines starting with "- " are memory items
		if strings.HasPrefix(trimmed, "- ") {
			item := strings.TrimSpace(trimmed[2:])
			if item != "" {
				extracted = append(extracted, item)
			}
		}
	}

	// Remove the <memories> block from the summary
	cleaned = strings.TrimSpace(summary[:start] + summary[end:])
	return extracted, cleaned
}

// FormatCtxwinMessages converts ctxwin messages to a plain-text representation
// suitable for memory summarization. Skips system messages.
func FormatCtxwinMessages(msgs []ctxwin.Message) string {
	var buf strings.Builder
	var lastTS time.Time
	for _, m := range msgs {
		if m.Role == ctxwin.RoleSystem || m.IsSummary || m.IsPersonaState {
			continue
		}
		if !m.Timestamp.IsZero() && !m.Timestamp.Equal(lastTS) {
			buf.WriteString("[" + m.Timestamp.Format("2006-01-02 15:04") + "]\n")
			lastTS = m.Timestamp
		}
		switch m.Role {
		case ctxwin.RoleUser:
			buf.WriteString("User: ")
		case ctxwin.RoleAssistant:
			buf.WriteString("Assistant: ")
		case ctxwin.RoleTool:
			buf.WriteString("Tool(" + m.Name + "): ")
		default:
			buf.WriteString(string(m.Role) + ": ")
		}
		content := m.Content
		if len(content) > 2000 {
			content = content[:2000] + "...(truncated)"
		}
		buf.WriteString(content)
		buf.WriteString("\n\n")
	}
	return buf.String()
}

// BuildL2 creates a standalone L2 session with its own agent, context window,
// and timeline writer. It uses the leader template matching the given group.
//
// The returned Session has full infrastructure: timeline persistence at
// logs/timelines/l2-<id>/, context window compaction, memory hooks,
// and timeline replay on restart.
//
// L1→L2 delegation is NOT affected — this creates an independent session
// for direct user conversation.
func (b *Builder) BuildL2(ctx context.Context, id, group, workDir string) (*Session, error) {
	agentID := "l2-" + id + "-agent"
	sessionID := "l2-" + id + "-session"

	// Find the leader template matching the group.
	var leaderTmpl *agent.AgentTemplate
	for i := range b.RT.AllTemplates {
		t := &b.RT.AllTemplates[i]
		if t.IsLeader && strings.EqualFold(t.Group, group) {
			leaderTmpl = t
			break
		}
	}
	if leaderTmpl == nil {
		return nil, fmt.Errorf("no leader template found for group %q", group)
	}
	leaderTemplate := *leaderTmpl

	sessLog, err := b.newSessionLogger()
	if err != nil {
		return nil, fmt.Errorf("build L2 session logger: %w", err)
	}

	// Create the L2 agent via the factory — this gets the correct L2 system
	// prompt, delegate tools for workers in this group, MCP tools, and skills.
	// Pass the project workDir so tools operate in the project directory.
	agentWorkDir := workDir
	if agentWorkDir == "" {
		agentWorkDir = b.WorkDir
	}
	binding, err := b.bindHarness(id, leaderTemplate, sessLog)
	if err != nil {
		return nil, fmt.Errorf("team %q: %w", group, err)
	}
	var errandPrompt string
	createGeneration := func(createCtx context.Context) (*agent.Agent, *agent.Supervisor, error) {
		child, _, createErr := b.RT.AgentFactory.CreateWithOptions(createCtx, leaderTemplate, agentWorkDir, agent.CreateOptions{
			MemoryPolicy:      agent.MemoryL2Group,
			SchedulingPending: true,
		})
		if createErr != nil {
			return nil, nil, fmt.Errorf("create L2 agent for group %q: %w", group, createErr)
		}
		if binding != nil {
			child.SetHarness(binding)
		}
		supervisor := agent.NewSupervisor(child, b.RT.AgentFactory, sessLog)
		supervisor.WireSpawnFns(b.RT.AllTemplates)
		supervisor.SetGroup(group)
		if registerErr := child.RegisterTool(tools.NewInspectAgentTool(agent.SupervisorInspectQuery(supervisor))); registerErr != nil {
			sessLog.Warn(logger.CatActor, "register inspect_agent for L2 failed",
				"name", leaderTemplate.ID, "err", registerErr.Error())
		}
		// An errand session reports on its own errand, and only on it. The
		// binding is read from the errand table, never from the model.
		if errands := b.RT.ReadToolsCfg().ErrandStore; errands != nil {
			if bound, findErr := errands.FindBySession(createCtx, id); findErr == nil {
				if registerErr := child.RegisterTool(tools.NewReportErrandTool(errands, bound.ID)); registerErr != nil {
					sessLog.Warn(logger.CatActor, "register report_errand for L2 failed",
						"errand", bound.ID, "err", registerErr.Error())
				}
				projectPath := ""
				if b.RT.TeamStore != nil {
					if p, pErr := b.RT.TeamStore.GetProject(createCtx, bound.ProjectID); pErr == nil {
						projectPath = p.Path
					}
				}
				errandPrompt = errandWorkspacePrompt(bound, workDir, projectPath)
				child.SetSystemPrompt(child.Def.SystemPrompt + "\n\n" + errandPrompt)
			}
		}
		if binding != nil {
			binding.tools.SetTools(child.HarnessTools(harnessSessionTools...))
		}
		return child, supervisor, nil
	}
	childAgent, sv, err := createGeneration(ctx)
	if err != nil {
		binding.discard()
		return nil, err
	}
	systemPrompt, projectInstructions := childAgent.Def.SystemPrompt, childAgent.Def.ProjectInstructions
	if binding != nil {
		// The factory resolved the directory of a session without a project.
		binding.workDir = childAgent.WorkDir
		var toolNames []string
		for _, t := range childAgent.HarnessTools(harnessSessionTools...) {
			toolNames = append(toolNames, t.Name())
		}
		binding.prompt = harness.SystemPrompt(harness.PromptSpec{Rules: leaderTemplate.SystemPrompt, Name: leaderTemplate.Name,
			WorkDir: childAgent.WorkDir, Tools: toolNames, Extra: errandPrompt})
		systemPrompt, projectInstructions = binding.prompt, ""
	}

	// Timeline writer.
	tlDir := timelineDirFor(b.WorkDir, id)
	tl, err := b.newTimelineWriter(tlDir, sessLog)
	if err != nil {
		binding.discard()
		_ = childAgent.Stop(5 * time.Second)
		b.RT.AgentRegistry.Unregister(childAgent.InstanceID)
		b.RT.RemoveSupervisor(sv)
		return nil, fmt.Errorf("build L2 timeline writer: %w", err)
	}

	// Persist session metadata (group, work_dir, git_base_ref, baseline) into
	// the unified meta.json. Subsequent writes (name, plans, level) also go
	// through metastore.MergeAndSave.
	baseline := CaptureBaseline(agentWorkDir)
	if err := MergeAndSave(b.WorkDir, id, func(m *SessionMeta) {
		if m.Group == "" {
			m.Group = group
			m.WorkDir = workDir
			m.GitBaseRef = baseline.GitBaseRef
			if baseline.Snapshot != nil {
				m.Baseline = baseline.Snapshot
			}
		}
		if binding != nil && m.Harness == nil {
			chosen := binding.ref
			m.Harness = &chosen
		}
	}); err != nil {
		if binding != nil {
			// Without the record the session would come back on the native engine.
			binding.discard()
			b.discardL2Generation(childAgent, sv, tl)
			return nil, fmt.Errorf("record the harness of session %q: %w", id, err)
		}
		sessLog.Warn(logger.CatApp, "BuildL2: initial meta.json write failed",
			"id", id, "err", err.Error())
	}

	// Context window model config — use the L2 leader's resolved model.
	effectiveCW := childAgent.Def.ContextWindow
	if effectiveCW <= 0 {
		effectiveCW = agent.DefaultContextWindow
	}
	compactor := b.RT.Compactor
	if binding != nil {
		// The harness compacts its own context; this window is only the record.
		effectiveCW, compactor = binding.ref.window(), nil
	}

	// Summary hook records the successful compact boundary in both the timeline
	// and meta.json so every compaction path starts the next usage segment.
	var l2Session *Session
	summaryHook := func(ctx context.Context, _ []ctxwin.SummarySegment, finalSummary string) {
		if finalSummary == "" {
			return
		}
		if err := tl.AppendControl(&timeline.ControlPayload{
			Action:    "summary",
			Reason:    compactionReason(ctx),
			Content:   finalSummary,
			RequestID: summaryRequestID(ctx),
			ItemID:    summaryItemID(ctx),
		}); err != nil {
			sessLog.Error(logger.CatActor, "timeline summary append failed",
				"err", err.Error(), "agent_id", agentID)
		}
		if l2Session != nil {
			l2Session.advanceUsageSegment()
		}
	}

	// Push hook: writes every message to timeline.
	pushHook := timelinePushHook(tl, agentID, sessLog)

	cw := ctxwin.NewContextWindow(
		effectiveCW,
		effectiveCW/10,
		0,
		b.RT.Tokenizer,
		ctxwin.WithPushHook(pushHook),
		ctxwin.WithSummaryHook(summaryHook),
		ctxwin.WithCompactionStatusHook(compactionStatusHook(tl, sessLog)),
		ctxwin.WithCompactor(compactor),
	)

	// Push L2 system prompt without writing to timeline.
	cw.SetReplayMode(true)
	if systemPrompt != "" {
		cw.Push(ctxwin.RoleSystem, systemPrompt)
	}

	// Replay all conversation turns since the last compact/clear boundary (maxTurns=0 = no limit).
	// This ensures ctxwin_used accurately reflects the real token count after restart.
	segments, _, err := timeline.ReadTail(tlDir, "timeline", 0, agentID)
	if err != nil {
		sessLog.Warn(logger.CatActor, "BuildL2: ReadTail failed", "err", err.Error(), "dir", tlDir)
	} else if len(segments) > 0 {
		sessLog.Info(logger.CatActor, "BuildL2: replaying timeline segments",
			"segments", len(segments), "msgs", len(segments[0].Messages))
		timeline.ReplayInto(cw, segments)
	}
	cw.SetReplayMode(false)
	// Persist the initial input once. Replayed history (including a summary)
	// already owns the conversation context and must not receive another copy.
	if err == nil && cw.Len() == 1 && projectInstructions != "" {
		cw.Push(ctxwin.RoleUser, projectInstructions, ctxwin.WithProjectInstructions())
	}

	// Build the Session.
	sessLogger := sessLog.Child()
	s := NewSession(sessionID, group, childAgent, cw, tl, sessLogger)
	s.harness = binding
	l2Session = s
	s.SetRunWatch(b.RT.RunWatch)
	s.SetAgentRegistry(b.RT.AgentRegistry)
	s.SetSupervisor(sv, b.RT.RemoveSupervisor)
	s.SetSupervisorPublisher(b.RT.AddSupervisor)
	s.SetGenerationRebuilder(createGeneration)
	s.PublishInitialGeneration()
	// Direct L2 conversations compact only on user command or CW waterlines.
	// Idle time must not interrupt the user's next message with compression.

	// Wire router (same as L1).
	if b.RT.TaskRouter != nil {
		s.Router = BuildRouterFunc(b.RT)
	}
	s.modelLookup = ModelLookupForStack(b.RT)
	s.leaderModelLookup = LeaderModelLookupForStack(b.RT, group)
	s.defaultModelLookup = LeaderOrDefault(s.leaderModelLookup, DefaultModelLookupForStack(b.RT))

	// Wire L2 meta.json coordinates so router-driven level writes (and any
	// other session code path) can persist without re-deriving paths.
	s.metaWorkDir = b.WorkDir
	s.metaL2ID = id
	s.usageMetaPath = MetaFilePath(b.WorkDir, id)
	if meta, err := LoadMeta(b.WorkDir, id); err == nil {
		s.usageIndex = meta.Usage.CurrentSegment
		s.hydrateModelSelection(meta)
	}
	s.refreshLifecycleTelemetry()
	s.gitBaseRef = baseline.GitBaseRef
	if baseline.Snapshot != nil {
		s.metaBaseline = baseline.Snapshot
	}

	// Restore last task level from meta.json so follow-up questions after
	// restart don't lose their task context (e.g., "is this feature completed?" staying
	// at L0).
	if persisted, lerr := LoadMeta(b.WorkDir, id); lerr == nil && persisted.Level != "" {
		s.SetLastLevel(persisted.Level)
		sessLog.Debug(logger.CatApp, "BuildL2: restored task level from meta.json",
			"level", persisted.Level,
		)
	} else if lerr != nil && !errors.Is(lerr, ErrNoGroup) {
		sessLog.Warn(logger.CatApp, "BuildL2: meta.json read failed",
			"id", id, "err", lerr.Error())
	}

	sessLog.Info(logger.CatActor, "BuildL2: session created",
		"target_id", sessionID,
		"group", group,
		"agent_id", agentID,
	)

	return s, nil
}

// bindHarness resolves who runs the turns of L2 session id: the harness it was
// created with, or for a new session the one its leader selects now. nil means
// the native engine.
func (b *Builder) bindHarness(id string, leader agent.AgentTemplate, log *logger.Logger) (*harnessBinding, error) {
	var ref SessionHarness
	if meta, err := LoadMeta(b.WorkDir, id); err == nil && meta.Harness != nil {
		ref = *meta.Harness
	} else if chosen := leader.Harness.Clone(); chosen != nil {
		// Metadata may exist before the first message (a chosen model or name);
		// a timeline exists only once the session was used.
		files, err := timeline.ListTimelineFiles(timelineDirFor(b.WorkDir, id), "timeline")
		if err != nil {
			return nil, fmt.Errorf("inspect session history: %w", err)
		}
		if len(files) > 0 {
			return nil, nil
		}
		ref = SessionHarness{ID: chosen.ID, Model: chosen.Model, Effort: chosen.Effort}
	} else {
		return nil, nil
	}
	driver, err := drivers.Lookup(ref.ID)
	if err != nil {
		return nil, err
	}
	if b.RT.Harnesses == nil || b.RT.HarnessTools == nil {
		return nil, errors.New("harness support is not running")
	}
	grant, err := b.RT.HarnessTools.Grant(nil) // filled with the agent's tools
	if err != nil {
		return nil, err
	}
	return &harnessBinding{
		key: id, ref: ref, driver: driver, pool: b.RT.Harnesses, tools: grant, log: log, busy: make(chan struct{}, 1),
		path: func() string {
			if b.Cfg == nil {
				return ""
			}
			return b.Cfg.Get().Harnesses[ref.ID].Path
		},
		save: func(h SessionHarness) error {
			return MergeAndSave(b.WorkDir, id, func(m *SessionMeta) { m.Harness = &h })
		},
	}, nil
}

func (b *Builder) discardL2Generation(child *agent.Agent, sv *agent.Supervisor, tl *timeline.Writer) {
	_ = tl.Close()
	_ = child.Stop(5 * time.Second)
	b.RT.AgentRegistry.Unregister(child.InstanceID)
	b.RT.RemoveSupervisor(sv)
}

// BuildL1ForCron builds a fresh L1 session for one scheduled-task execution.
// It reuses the normal L1 agent construction so tools, skills, MCP access,
// delegation, durable memory access, and model defaults stay aligned, while
// intentionally skipping permanent conversation replay and memory hooks.
func (b *Builder) BuildL1ForCron(ctx context.Context, id, cronLogDir string) (*Session, error) {
	a, cw, tl, err := b.buildL1(iface.ContextWithCronExecution(ctx), "L1", cronLogDir)
	if err != nil {
		return nil, fmt.Errorf("build L1 cron agent: %w", err)
	}
	s := NewSession("cron-l1-"+id+"-session", "L1", a, cw, tl, a.Log.Child())
	s.SetRunWatch(b.RT.RunWatch)
	s.SetAgentRegistry(b.RT.AgentRegistry)
	s.modelLookup = ModelLookupForStack(b.RT)
	s.defaultModelLookup = DefaultModelLookupForStack(b.RT)
	return s, nil
}

// BuildL2ForCron builds a simplified L2 session for cron/scheduled tasks.
// Compared to BuildL2, it skips timeline replay, memory hooks,
// supervisor registration, router, level file restore, meta file, and baseline
// capture — cron sessions are short-lived and start fresh every time.
func (b *Builder) BuildL2ForCron(ctx context.Context, id, group, cronLogDir string) (*Session, error) {
	agentID := "cron-l2-" + id + "-agent"
	sessionID := "cron-l2-" + id + "-session"

	// Find the leader template matching the group.
	var leaderTmpl *agent.AgentTemplate
	for i := range b.RT.AllTemplates {
		t := &b.RT.AllTemplates[i]
		if t.IsLeader && strings.EqualFold(t.Group, group) {
			leaderTmpl = t
			break
		}
	}
	if leaderTmpl == nil {
		return nil, fmt.Errorf("no leader template found for group %q", group)
	}

	sessLog, err := b.newSessionLogger()
	if err != nil {
		return nil, fmt.Errorf("build L2 cron session logger: %w", err)
	}

	// Create the L2 agent via the factory.
	// Scheduled-task level selection owns the per-run model. Clear a template
	// model pin for this temporary agent so the scheduler override can apply;
	// normal interactive team sessions retain the template pin.
	cronTmpl := *leaderTmpl
	cronTmpl.ModelID = ""
	cronTmpl.ReasoningEffort = ""
	createGeneration := func(createCtx context.Context) (*agent.Agent, *agent.Supervisor, error) {
		createCtx = iface.ContextWithCronExecution(createCtx)
		child, _, createErr := b.RT.AgentFactory.CreateWithOptions(createCtx, cronTmpl, b.WorkDir, agent.CreateOptions{
			MemoryPolicy:      agent.MemoryL2Group,
			SchedulingPending: true,
		})
		if createErr != nil {
			return nil, nil, fmt.Errorf("create L2 agent for cron group %q: %w", group, createErr)
		}
		// The scheduled run's root agent reports through SubmitCronResult;
		// workers it delegates to never receive the tool.
		if registerErr := child.RegisterTool(tools.NewSubmitCronResultTool()); registerErr != nil {
			_ = child.Stop(5 * time.Second)
			b.RT.AgentRegistry.Unregister(child.InstanceID)
			return nil, nil, fmt.Errorf("register SubmitCronResult for cron group %q: %w", group, registerErr)
		}
		if sync := tools.NewSyncErrandsTool(b.RT.ReadToolsCfg().ErrandStore); sync != nil {
			if registerErr := child.RegisterTool(sync); registerErr != nil {
				sessLog.Warn(logger.CatActor, "register sync_errands for cron L2 failed",
					"group", group, "err", registerErr.Error())
			}
		}
		supervisor := agent.NewSupervisor(child, b.RT.AgentFactory, sessLog)
		supervisor.WireSpawnFns(b.RT.AllTemplates)
		supervisor.SetGroup(group)
		if registerErr := child.RegisterTool(tools.NewInspectAgentTool(agent.SupervisorInspectQuery(supervisor))); registerErr != nil {
			sessLog.Warn(logger.CatActor, "register inspect_agent for cron L2 failed",
				"name", leaderTmpl.ID, "err", registerErr.Error())
		}
		return child, supervisor, nil
	}
	childAgent, sv, err := createGeneration(ctx)
	if err != nil {
		return nil, err
	}

	// Timeline writer — use the caller-supplied cronLogDir.
	tl, err := b.newTimelineWriter(cronLogDir, sessLog)
	if err != nil {
		_ = childAgent.Stop(5 * time.Second)
		b.RT.AgentRegistry.Unregister(childAgent.InstanceID)
		return nil, fmt.Errorf("build L2 cron timeline writer: %w", err)
	}

	// Context window model config.
	effectiveCW := childAgent.Def.ContextWindow
	if effectiveCW <= 0 {
		effectiveCW = agent.DefaultContextWindow
	}

	// Summary hook (timeline-only).
	summaryHook := func(ctx context.Context, _ []ctxwin.SummarySegment, finalSummary string) {
		if finalSummary == "" {
			return
		}
		if err := tl.AppendControl(&timeline.ControlPayload{
			Action:    "summary",
			Reason:    compactionReason(ctx),
			Content:   finalSummary,
			RequestID: summaryRequestID(ctx),
			ItemID:    summaryItemID(ctx),
		}); err != nil {
			sessLog.Error(logger.CatActor, "timeline summary append failed",
				"err", err.Error(), "agent_id", agentID)
		}
	}

	// Push hook: writes every message to timeline.
	pushHook := func(msg ctxwin.Message) {
		var toolCalls []timeline.ToolCallRec
		for _, tc := range msg.ToolCalls {
			toolCalls = append(toolCalls, timeline.ToolCallRec{
				ID:        tc.ID,
				Type:      tc.Type,
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			})
		}
		var files []timeline.FileAttachment
		for _, f := range msg.Files {
			files = append(files, timeline.FileAttachment{
				Name: f.Name,
				Path: f.Path,
			})
		}
		if err := tl.AppendMessage(&timeline.MessagePayload{
			Role:                  string(msg.Role),
			Content:               msg.Content,
			Timestamp:             msg.Timestamp.Format(time.RFC3339Nano),
			ReasoningContent:      msg.ReasoningContent,
			Name:                  msg.Name,
			ToolCallID:            msg.ToolCallID,
			ToolCalls:             toolCalls,
			Files:                 files,
			IsEphemeral:           msg.IsEphemeral,
			IsProjectInstructions: msg.IsProjectInstructions,
			AgentID:               agentID,
			ExposeTimestamp:       msg.ExposeTimestamp,
			TemporalParts:         timelineTemporalParts(msg.TemporalParts),
		}); err != nil {
			sessLog.Error(logger.CatActor, "timeline append failed",
				"err", err.Error(), "role", string(msg.Role), "agent_id", agentID)
		}
	}

	cw := ctxwin.NewContextWindow(
		effectiveCW,
		effectiveCW/10,
		0,
		b.RT.Tokenizer,
		ctxwin.WithPushHook(pushHook),
		ctxwin.WithSummaryHook(summaryHook),
		ctxwin.WithCompactor(b.RT.Compactor),
	)

	// Push L2 system prompt without writing to timeline.
	cw.SetReplayMode(true)
	if childAgent.Def.SystemPrompt != "" {
		cw.Push(ctxwin.RoleSystem, childAgent.Def.SystemPrompt)
	}
	cw.SetReplayMode(false)

	if childAgent.Def.ProjectInstructions != "" {
		cw.Push(ctxwin.RoleUser, childAgent.Def.ProjectInstructions, ctxwin.WithProjectInstructions())
	}
	// Build the Session — no idle reaper, no router, no level file, no supervisor
	// registration, no memory hooks. Cron sessions are short-lived.
	sessLogger := sessLog.Child()
	s := NewSession(sessionID, group, childAgent, cw, tl, sessLogger)
	s.SetRunWatch(b.RT.RunWatch)
	s.SetAgentRegistry(b.RT.AgentRegistry)
	s.modelLookup = ModelLookupForStack(b.RT)
	s.defaultModelLookup = DefaultModelLookupForStack(b.RT)
	s.SetSupervisor(sv, b.RT.RemoveSupervisor)
	s.SetGenerationRebuilder(createGeneration)
	s.PublishInitialGeneration()

	sessLog.Info(logger.CatActor, "BuildL2ForCron: session created",
		"target_id", sessionID,
		"group", group,
		"agent_id", agentID,
	)

	return s, nil
}

// compactionStatusHook persists compaction lifecycle rows. The Session that
// owns the context window publishes the matching transcript frame.
func compactionStatusHook(tl *timeline.Writer, log *logger.Logger) ctxwin.CompactionStatusHook {
	return func(_ context.Context, status ctxwin.CompactionStatus) {
		if tl == nil {
			return
		}
		payload := compactionPayload(status)
		if err := tl.AppendControl(&timeline.ControlPayload{Action: "compaction_status", Reason: status.Reason, Compaction: &payload}); err != nil && log != nil {
			log.Error(logger.CatActor, "compaction status timeline append failed", "err", err.Error(), "compaction_id", status.ID)
		}
	}
}
