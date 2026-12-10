package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/dispatch"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
	workdirutil "github.com/xiaobaitu/soloqueue/internal/infra/workdir"
	"github.com/xiaobaitu/soloqueue/internal/runwatch"
)

// --- Delegate constants ---

const (
	// maxPeerDepth limits how many L2→L2 hops a single task can make.
	maxPeerDepth = 2
)

// ─── Delegation chain context propagation ────────────────────────────────────

type delegationChainCtxKey struct{}

type dynamicWorkerCtxKey struct{}

// ContextWithDelegationChain injects the L2 peer delegation chain into context.
func ContextWithDelegationChain(ctx context.Context, chain []string) context.Context {
	if len(chain) == 0 {
		return ctx
	}
	return context.WithValue(ctx, delegationChainCtxKey{}, chain)
}

// DelegationChainFromContext extracts the peer delegation chain from context.
func DelegationChainFromContext(ctx context.Context) []string {
	v, _ := ctx.Value(delegationChainCtxKey{}).([]string)
	return v
}

// ContextWithDynamicWorker marks a resolver call as an explicit dynamic-worker
// request. The marker keeps the resolver signature stable while preventing an
// unknown target from silently becoming a dynamic worker.
func ContextWithDynamicWorker(ctx context.Context) context.Context {
	return context.WithValue(ctx, dynamicWorkerCtxKey{}, true)
}

// DynamicWorkerRequested reports whether the current delegate call explicitly
// requested dynamic-worker creation.
func DynamicWorkerRequested(ctx context.Context) bool {
	v, _ := ctx.Value(dynamicWorkerCtxKey{}).(bool)
	return v
}

// --- DelegateWorkDirPolicy ---

// DelegateWorkDirPolicy controls whether a delegated agent must inherit the
// caller's project scope or may explicitly select another existing directory.
type DelegateWorkDirPolicy int

const (
	WorkDirInheritOnly DelegateWorkDirPolicy = iota
	WorkDirExplicitOrInherited
)

// --- delegateArgs ---

type delegateArgs struct {
	Target           string   `json:"target"`
	TaskName         string   `json:"task_name"`
	Task             string   `json:"task"`
	DynamicWorker    bool     `json:"dynamic_worker,omitempty"`
	ParallelTasks    []string `json:"parallel_tasks,omitempty"`
	EfficiencyReason string   `json:"efficiency_reason,omitempty"`
	Context          string   `json:"context,omitempty"`
	SystemPrompt     string   `json:"system_prompt,omitempty"`
	SkillID          string   `json:"skill_id,omitempty"`
	WorkDir          string   `json:"work_dir,omitempty"`
}

// LocateOrSpawnResolver resolves or spawns a target agent.
type LocateOrSpawnResolver func(ctx context.Context, targetName, systemPrompt, modelID, task, workDir, skillID string) (loc iface.Locatable, spawned bool, err error)

// DelegateToolOption configures a DelegateTool at construction time.
type DelegateToolOption func(*DelegateTool)

// WithDynamicWorkers allows an L2 leader to create a worker explicitly when
// parallel execution is expected to improve the result. L1 and L3 delegates do
// not receive this capability.
func WithL1DynamicWorkers() DelegateToolOption {
	return func(dt *DelegateTool) { dt.allowDynamicWorkers = true; dt.l1DynamicWorkers = true }
}

func WithDynamicWorkers() DelegateToolOption {
	return func(dt *DelegateTool) { dt.allowDynamicWorkers = true }
}

// WithAlwaysAsyncDelegation makes every delegation asynchronous. L1 uses this
// framework policy to preserve message parallelism while L2/L3 retain the
// default synchronous behavior.
func WithAlwaysAsyncDelegation() DelegateToolOption {
	return func(dt *DelegateTool) {
		dt.alwaysAsync = true
	}
}

// WithPeerTarget identifies targets that represent lateral L2 help.
func WithPeerTarget(match func(string) bool) DelegateToolOption {
	return func(dt *DelegateTool) { dt.isPeerTarget = match }
}

// WithTargetValidator restricts delegation to targets that are valid for the
// caller's delegation boundary. The validator is evaluated for every call;
// callers that support hot reload should resolve against their current catalog
// inside the callback.
func WithTargetValidator(allowed func(string) bool) DelegateToolOption {
	return func(dt *DelegateTool) { dt.targetValidator = allowed }
}

func WithProgressCheckpointInterval(interval time.Duration) DelegateToolOption {
	return func(dt *DelegateTool) {
		if interval > 0 {
			dt.progressCheckpointInterval = interval
		}
	}
}

// DelegateTool delegates tasks to other agents or team leaders.
// Statically named "delegate" to guarantee LLM Prompt Caching is never broken.
type DelegateTool struct {
	SelfName string
	// Timeout is retained for constructor/source compatibility only. Delegated
	// execution is supervised by progress leases and does not use a total cap.
	Timeout                    time.Duration
	WorkDirPolicy              DelegateWorkDirPolicy
	logger                     *logger.Logger
	Locator                    iface.AgentLocator
	LocateOrSpawn              LocateOrSpawnResolver
	PeerLocateOrSpawn          LocateOrSpawnResolver
	Reap                       func(loc iface.Locatable)
	SkillInstructionsLook      func(skillID string) (instructions string, agentName string, skillDir string, ok bool)
	targetValidator            func(string) bool
	allowDynamicWorkers        bool
	l1DynamicWorkers           bool
	alwaysAsync                bool
	isPeerTarget               func(string) bool
	progressCheckpointInterval time.Duration

	// delegationContextHook lets tests observe each async delegation's
	// cancelable context as soon as it is created. It is nil in production.
	delegationContextHook func(context.Context)
}

var (
	_ Tool      = (*DelegateTool)(nil)
	_ AsyncTool = (*DelegateTool)(nil)
)

func NewDelegateTool(selfName string, timeout time.Duration, resolver LocateOrSpawnResolver, locator iface.AgentLocator, l *logger.Logger, workDirPolicy DelegateWorkDirPolicy, opts ...DelegateToolOption) *DelegateTool {
	if l == nil {
		var err error
		l, err = logger.System("/tmp", logger.WithConsole(false), logger.WithFile(false))
		if err != nil {
			l = nil
		}
	}
	dt := &DelegateTool{
		SelfName:                   selfName,
		Timeout:                    timeout,
		LocateOrSpawn:              resolver,
		Locator:                    locator,
		WorkDirPolicy:              workDirPolicy,
		logger:                     l,
		progressCheckpointInterval: 30 * time.Second,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(dt)
		}
	}
	return dt
}

func (dt *DelegateTool) SetLogger(l *logger.Logger) {
	dt.logger = l
}

func (dt *DelegateTool) Name() string { return "delegate" }

func (dt *DelegateTool) Description() string {
	if dt.l1DynamicWorkers {
		return "Delegate to a visible Team, or use dynamic_worker=true with a new target for a complex task when no Team matches. Provide a stable task_name and exact work content."
	}
	return "Delegate a task to a visible Team Leader or worker using its canonical target ID. For L2 parallel work only, set dynamic_worker=true with a new stable target ID, at least two independent parallel_tasks, and explain the expected efficiency gain. Provide a stable task_name and the exact work content."
}

func (dt *DelegateTool) Parameters() json.RawMessage {
	workDirProperty := ""
	if dt.WorkDirPolicy == WorkDirExplicitOrInherited {
		workDirProperty = `,
    "work_dir": {
      "type": "string",
      "description": "Optional working directory for the agent. Defaults to caller's working directory."
    }`
	}
	schema := fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "target": {
      "type": "string",
      "description": "Canonical target ID of a visible Team Leader or worker. For dynamic_worker=true, use a new stable target ID that is not in the visible catalog."
    },
	"task_name": {
	  "type": "string",
	  "description": "Stable, concise identity for this logical task. Reuse it when checking or repeating the same active work."
	},
    "task": {
      "type": "string",
      "description": "Task description or prompt to delegate."
    },
    "dynamic_worker": {
      "type": "boolean",
      "description": "L2 only: create a new worker instead of using an existing visible target. Use only when parallel execution is expected to improve efficiency."
    },
    "parallel_tasks": {
      "type": "array",
      "items": {"type": "string"},
      "description": "For dynamic_worker=true, list at least two independent subtasks that can run concurrently."
    },
    "efficiency_reason": {
      "type": "string",
      "description": "For dynamic_worker=true, explain why parallel execution is faster or more effective than direct execution or an existing Team."
    },
    "context": {
      "type": "string",
      "description": "Optional background context, previous attempt details, or constraints."
    },
    "system_prompt": {
      "type": "string",
      "description": "Optional task-specific instructions for the Team Leader."
    },
    "skill_id": {
      "type": "string",
      "description": "Optional skill ID when the selected Team explicitly supports that skill."
	}%s
  },
  "required": ["target", "task_name", "task"]
}`, workDirProperty)
	if dt.l1DynamicWorkers {
		schema = strings.ReplaceAll(schema, "L2 only: create a new worker instead of using an existing visible target. Use only when parallel execution is expected to improve efficiency.", "Create a temporary executor for a complex task only when no visible Team matches.")
		schema = strings.ReplaceAll(schema, "For dynamic_worker=true, list at least two independent subtasks that can run concurrently.", "For L2 dynamic workers only: list at least two independent subtasks.")
		schema = strings.ReplaceAll(schema, "For dynamic_worker=true, explain why parallel execution is faster or more effective than direct execution or an existing Team.", "For L2 dynamic workers only: explain the expected efficiency gain.")
	}
	return json.RawMessage(schema)
}

func (dt *DelegateTool) resolveWorkDir(ctx context.Context, requested string) (string, error) {
	inherited := iface.WorkDirFromContext(ctx)
	if dt.WorkDirPolicy == WorkDirInheritOnly {
		if inherited == "" {
			return "", fmt.Errorf("delegate: parent work directory is not configured")
		}
		return inherited, nil
	}
	if requested != "" {
		return workdirutil.NormalizeExistingDir(requested)
	}
	if inherited == "" {
		return "", fmt.Errorf("delegate: work directory is not configured")
	}
	return inherited, nil
}

func (dt *DelegateTool) prepareDelegationContext(ctx context.Context, target string) (context.Context, error) {
	chain := DelegationChainFromContext(ctx)
	for _, name := range chain {
		if strings.EqualFold(name, target) {
			if dt.logger != nil {
				dt.logger.WarnContext(ctx, logger.CatTool, "delegate: cycle detected",
					"self", dt.SelfName, "target", target, "chain", strings.Join(chain, " → "))
			}
			return nil, fmt.Errorf("delegate: delegation cycle detected (%s is already in chain: %s)",
				target, strings.Join(append(chain, dt.SelfName), " → "))
		}
	}
	if len(chain) >= maxPeerDepth {
		if dt.logger != nil {
			dt.logger.WarnContext(ctx, logger.CatTool, "delegate: depth limit exceeded",
				"self", dt.SelfName, "target", target, "chain_len", len(chain))
		}
		return nil, fmt.Errorf("delegate: delegation depth limit reached (%d >= %d) — return the blocker to the requesting assistant",
			len(chain), maxPeerDepth)
	}

	newChain := make([]string, 0, len(chain)+1)
	if dt.SelfName != "" {
		newChain = append(newChain, chain...)
		newChain = append(newChain, dt.SelfName)
	}
	return ContextWithDelegationChain(ctx, newChain), nil
}

func (dt *DelegateTool) Execute(ctx context.Context, args string) (result string, retErr error) {
	start := time.Now()

	var dArgs delegateArgs
	if err := json.Unmarshal([]byte(args), &dArgs); err != nil {
		return "", fmt.Errorf("invalid args: %w", err)
	}
	if dArgs.Target == "" {
		return "", fmt.Errorf("delegate: target is required")
	}
	if dArgs.DynamicWorker {
		if dt.l1DynamicWorkers && dArgs.SkillID != "" {
			return "", errors.New("delegate: skill_id is not supported for a temporary executor; include the skill requirement in the task")
		}
		if dt.targetValidator != nil && dt.targetValidator(dArgs.Target) {
			return "", fmt.Errorf("delegate: dynamic target %q conflicts with an available target", dArgs.Target)
		}
		if !dt.allowDynamicWorkers {
			return "", fmt.Errorf("delegate: dynamic workers are not enabled for this executor")
		}
		if !dt.l1DynamicWorkers && len(dArgs.ParallelTasks) < 2 {
			return "", fmt.Errorf("delegate: dynamic_worker requires at least two independent parallel_tasks")
		}
		if !dt.l1DynamicWorkers && strings.TrimSpace(dArgs.EfficiencyReason) == "" {
			return "", fmt.Errorf("delegate: dynamic_worker requires efficiency_reason")
		}
	} else if dt.targetValidator != nil && !dt.targetValidator(dArgs.Target) {
		return "", fmt.Errorf("delegate: target %q is not an available Team", dArgs.Target)
	}
	if strings.TrimSpace(dArgs.TaskName) == "" {
		if _, managed := dispatch.ScopeFromContext(ctx); managed {
			return "", fmt.Errorf("delegate: task_name is required")
		}
		dArgs.TaskName = dArgs.Task
	}
	if dArgs.Task == "" {
		return "", fmt.Errorf("delegate: task is required")
	}

	if dArgs.SkillID != "" && dt.SkillInstructionsLook != nil {
		if inst, _, _, ok := dt.SkillInstructionsLook(dArgs.SkillID); ok && inst != "" {
			if dArgs.SystemPrompt != "" {
				dArgs.SystemPrompt = dArgs.SystemPrompt + "\n\n# Skill Execution Instructions\n" + inst
			} else {
				dArgs.SystemPrompt = "# Skill Execution Instructions\n" + inst
			}
		}
	}

	// 1. Peer cycle detection, depth limits, and child chain construction.
	delCtx, err := dt.prepareDelegationContext(ctx, dArgs.Target)
	if err != nil {
		return "", err
	}
	if dArgs.DynamicWorker {
		delCtx = ContextWithDynamicWorker(delCtx)
	}
	dispatchID, reused, delCtx, err := dt.beginDispatch(delCtx, dArgs)
	if err != nil {
		return "", err
	}
	if reused {
		return `{"status":"running","reused":true}`, nil
	}
	var finishOnce sync.Once
	var terminalErr error
	finish := func(status dispatch.Status, finishErr error) error {
		finishOnce.Do(func() {
			terminalErr = dt.finishDispatch(delCtx, dispatchID, status, finishErr)
		})
		return terminalErr
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			panicErr := fmt.Errorf("delegated task failed unexpectedly: %v", recovered)
			result = ""
			retErr = errors.Join(panicErr, finish(dispatch.StatusFailed, panicErr))
		}
	}()
	var delegationWatch *runwatch.Handle
	if parent := runwatch.HandleFromContext(delCtx); parent != nil && dispatchID != "" {
		var localCtx context.Context
		localCtx, delegationWatch, err = parent.BeginLocalOperation(delCtx, runwatch.KindDelegation, dispatchID, runwatch.Policy{})
		if err != nil {
			return "", errors.Join(err, finish(dispatch.StatusFailed, err))
		}
		delCtx = localCtx
		defer delegationWatch.Complete()
	}
	// 2. Resolve work directory
	workDir, err := dt.resolveWorkDir(ctx, dArgs.WorkDir)
	if err != nil {
		return "", errors.Join(err, finish(dispatch.StatusFailed, err))
	}

	// 3. Locate or spawn target agent
	var targetAgent iface.Locatable
	var isSpawned bool

	if dt.LocateOrSpawn != nil {
		targetAgent, isSpawned, err = dt.LocateOrSpawn(delCtx, dArgs.Target, dArgs.SystemPrompt, "", dArgs.Task, workDir, dArgs.SkillID)
		if err != nil {
			wrapped := fmt.Errorf("failed to reach agent %q: %w", dArgs.Target, err)
			return "", errors.Join(wrapped, finish(dispatch.StatusFailed, wrapped))
		}
	} else if dt.Locator != nil {
		var ok bool
		targetAgent, ok = dt.Locator.Locate(dArgs.Target)
		if !ok {
			wrapped := fmt.Errorf("agent %q not found", dArgs.Target)
			return "", errors.Join(wrapped, finish(dispatch.StatusFailed, wrapped))
		}
	} else {
		wrapped := errors.New("delegate tool: no locator or resolver configured")
		return "", errors.Join(wrapped, finish(dispatch.StatusFailed, wrapped))
	}
	if err := dt.assignExecutorInstance(delCtx, dispatchID, targetAgent); err != nil {
		return "", errors.Join(err, finish(dispatch.StatusFailed, err))
	}
	// A target with a model of its own runs on it, not on the caller's.
	delCtx = iface.ContextForDelegateTarget(delCtx, targetAgent)

	// 4. Construct prompt (append context if present)
	prompt := dArgs.Task
	if dArgs.Context != "" {
		prompt = fmt.Sprintf("Context: %s\n\nTask: %s", dArgs.Context, dArgs.Task)
	}

	if dt.logger != nil {
		dt.logger.InfoContext(ctx, logger.CatTool, "delegate: calling AskStream on target",
			"self", dt.SelfName, "target", dArgs.Target)
	}

	evCh, err := targetAgent.AskStream(delCtx, prompt)
	if err != nil {
		dt.maybeReap(targetAgent, isSpawned)
		wrapped := fmt.Errorf("delegation to %s failed: %w", dArgs.Target, err)
		return "", errors.Join(wrapped, finish(dispatch.StatusFailed, wrapped))
	}

	parentEventCh, _ := ToolEventChannelFromCtx(ctx)

	var content string
	var finalErr error
	var persistenceErr error
	var eventCount int

eventLoop:
	for {
		var ev iface.AgentEvent
		select {
		case <-delCtx.Done():
			break eventLoop
		case next, ok := <-evCh:
			if !ok {
				break eventLoop
			}
			ev = next
		}
		if delCtx.Err() != nil {
			break
		}
		if ev == nil {
			continue
		}
		eventCount++
		runwatch.Pulse(delCtx, progressKindForAgentEvent(ev), phaseForAgentEvent(ev))
		if scope, ok := dispatch.ScopeFromContext(delCtx); ok && dispatchID != "" {
			meta := telemetryctx.FromContext(delCtx)
			if isHighFrequencyAgentEvent(ev) {
				persistenceErr = errors.Join(persistenceErr, scope.Manager.Checkpoint(dispatchID, meta.RunID, phaseForAgentEvent(ev), dt.progressCheckpointInterval))
			} else {
				persistenceErr = errors.Join(persistenceErr, scope.Manager.AppendProgress(dispatchID, fmt.Sprintf("agent_event:%T", ev), persistedAgentEvent(ev), meta.RunID, phaseForAgentEvent(ev)))
			}
		}

		if parentEventCh != nil {
			select {
			case parentEventCh <- ev:
			case <-delCtx.Done():
			}
		}

		ec, ok := ev.(iface.EventConsumer)
		if !ok {
			continue
		}

		if delta, has := ec.ContentDelta(); has {
			content += delta
		}
		if doneContent, has := ec.DoneContent(); has && doneContent != "" {
			content = doneContent
		}
		if errValue, has := ec.Error(); has && errValue != nil {
			finalErr = errValue
		}
	}
	if delCtx.Err() != nil {
		finalErr = errors.Join(finalErr, context.Cause(delCtx))
	}

	if dn, ok := targetAgent.(iface.DoneNotifier); ok {
		dn.OnDelegationDone()
	}
	dt.maybeReap(targetAgent, isSpawned)

	if finalErr != nil {
		return "", errors.Join(finalErr, persistenceErr, finish(dispatch.StatusFailed, errors.Join(finalErr, persistenceErr)))
	}
	if persistenceErr != nil {
		return "", errors.Join(persistenceErr, finish(dispatch.StatusFailed, persistenceErr))
	}

	if ec := targetAgent.ErrorCount(); ec > 0 {
		prefix := fmt.Sprintf("[WARNING: worker encountered %d error(s) during execution", ec)
		if le := targetAgent.LastError(); le != "" {
			prefix += fmt.Sprintf("; last error: %s", le)
		}
		prefix += "]\n"
		content = prefix + content
	}

	if dt.logger != nil {
		dt.logger.InfoContext(ctx, logger.CatTool, "delegate: completed successfully",
			"target", dArgs.Target, "content_len", len(content), "events_processed", eventCount, "duration_ms", time.Since(start).Milliseconds())
	}
	if err := finish(dispatch.StatusCompleted, nil); err != nil {
		return "", fmt.Errorf("delegation terminal persistence: %w", err)
	}

	return content, nil
}

func (dt *DelegateTool) maybeReap(target iface.Locatable, spawned bool) {
	if !spawned || dt.Reap == nil {
		return
	}
	dt.Reap(target)
}

func (dt *DelegateTool) ExecuteAsync(ctx context.Context, args string) (action *AsyncAction, retErr error) {
	var dArgs delegateArgs
	if err := json.Unmarshal([]byte(args), &dArgs); err != nil {
		return nil, fmt.Errorf("invalid args: %w", err)
	}

	if !dt.alwaysAsync {
		return nil, nil
	}

	if dArgs.Target == "" {
		return nil, fmt.Errorf("delegate async: target is required")
	}
	if dArgs.DynamicWorker {
		if dt.l1DynamicWorkers && dArgs.SkillID != "" {
			return nil, errors.New("delegate: skill_id is not supported for a temporary executor; include the skill requirement in the task")
		}
		if dt.targetValidator != nil && dt.targetValidator(dArgs.Target) {
			return nil, fmt.Errorf("delegate: dynamic target %q conflicts with an available target", dArgs.Target)
		}
		if !dt.allowDynamicWorkers {
			return nil, fmt.Errorf("delegate async: dynamic workers are not enabled for this executor")
		}
		if !dt.l1DynamicWorkers && len(dArgs.ParallelTasks) < 2 {
			return nil, fmt.Errorf("delegate async: dynamic_worker requires at least two independent parallel_tasks")
		}
		if !dt.l1DynamicWorkers && strings.TrimSpace(dArgs.EfficiencyReason) == "" {
			return nil, fmt.Errorf("delegate async: dynamic_worker requires efficiency_reason")
		}
	} else if dt.targetValidator != nil && !dt.targetValidator(dArgs.Target) {
		return nil, fmt.Errorf("delegate async: target %q is not an available Team", dArgs.Target)
	}
	if strings.TrimSpace(dArgs.TaskName) == "" {
		if _, managed := dispatch.ScopeFromContext(ctx); managed {
			return nil, fmt.Errorf("delegate async: task_name is required")
		}
		dArgs.TaskName = dArgs.Task
	}
	if dArgs.Task == "" {
		return nil, fmt.Errorf("delegate async: task is required")
	}
	delCtx, err := dt.prepareDelegationContext(ctx, dArgs.Target)
	if err != nil {
		return nil, err
	}
	if dArgs.DynamicWorker {
		delCtx = ContextWithDynamicWorker(delCtx)
	}
	dispatchID, reused, delCtx, err := dt.beginDispatch(delCtx, dArgs)
	if err != nil {
		return nil, err
	}
	if reused {
		return nil, nil
	}
	delCtx, cancelDelegation := context.WithCancelCause(delCtx)
	if dt.delegationContextHook != nil {
		dt.delegationContextHook(delCtx)
	}
	if scope, ok := dispatch.ScopeFromContext(delCtx); ok {
		if err := scope.Manager.RegisterCancel(dispatchID, cancelDelegation); err != nil {
			cancelDelegation(err)
			return nil, err
		}
	}
	var finishOnce sync.Once
	var terminalErr error
	finish := func(status dispatch.Status, finishErr error) error {
		finishOnce.Do(func() {
			terminalErr = dt.finishDispatch(delCtx, dispatchID, status, finishErr)
		})
		return terminalErr
	}
	var delegationWatch *runwatch.Handle
	watchTransferred := false
	defer func() {
		if watchTransferred {
			return
		}
		// Setup failed before the action was handed off, so neither the async
		// runner nor the dispatch manager will cancel the delegation context.
		// finish has already run by now (in the failing return or the recover
		// handler), so cancelling cannot interfere with recording the dispatch.
		if delegationWatch != nil {
			delegationWatch.Complete()
		}
		cancelDelegation(retErr)
	}()
	if parent := runwatch.HandleFromContext(delCtx); parent != nil && dispatchID != "" {
		var localCtx context.Context
		localCtx, delegationWatch, err = parent.BeginLocalOperation(delCtx, runwatch.KindDelegation, dispatchID, runwatch.Policy{})
		if err != nil {
			return nil, errors.Join(err, finish(dispatch.StatusFailed, err))
		}
		delCtx = localCtx
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			panicErr := fmt.Errorf("delegated task setup failed unexpectedly: %v", recovered)
			action = nil
			retErr = errors.Join(panicErr, finish(dispatch.StatusFailed, panicErr))
		}
	}()

	workDir, err := dt.resolveWorkDir(ctx, dArgs.WorkDir)
	if err != nil {
		return nil, errors.Join(err, finish(dispatch.StatusFailed, err))
	}

	var target iface.Locatable
	var spawned bool
	transferred := false
	defer func() {
		if spawned && !transferred && target != nil {
			if dn, ok := target.(iface.DoneNotifier); ok {
				dn.OnDelegationDone()
			} else {
				dt.maybeReap(target, true)
			}
		}
	}()
	if dt.LocateOrSpawn != nil {
		var err error
		target, spawned, err = dt.LocateOrSpawn(delCtx, dArgs.Target, dArgs.SystemPrompt, "", dArgs.Task, workDir, dArgs.SkillID)
		if err != nil {
			wrapped := fmt.Errorf("failed to reach agent %q: %w", dArgs.Target, err)
			return nil, errors.Join(wrapped, finish(dispatch.StatusFailed, wrapped))
		}
	} else if dt.Locator != nil {
		var ok bool
		target, ok = dt.Locator.Locate(dArgs.Target)
		if !ok {
			wrapped := fmt.Errorf("agent %q not found", dArgs.Target)
			return nil, errors.Join(wrapped, finish(dispatch.StatusFailed, wrapped))
		}
	} else {
		wrapped := errors.New("delegate tool: no locator or resolver configured")
		return nil, errors.Join(wrapped, finish(dispatch.StatusFailed, wrapped))
	}
	if err := dt.assignExecutorInstance(delCtx, dispatchID, target); err != nil {
		return nil, errors.Join(err, finish(dispatch.StatusFailed, err))
	}
	// A target with a model of its own runs on it, not on the caller's.
	delCtx = iface.ContextForDelegateTarget(delCtx, target)

	prompt := dArgs.Task
	if dArgs.Context != "" {
		prompt = fmt.Sprintf("Context: %s\n\nTask: %s", dArgs.Context, dArgs.Task)
	}

	action = &AsyncAction{
		Target:     target,
		Prompt:     prompt,
		Timeout:    0,
		Context:    delCtx,
		DispatchID: dispatchID,
		OnEvent: func(ev iface.AgentEvent) error {
			runwatch.Pulse(delCtx, progressKindForAgentEvent(ev), phaseForAgentEvent(ev))
			if scope, ok := dispatch.ScopeFromContext(delCtx); ok {
				meta := telemetryctx.FromContext(delCtx)
				if isHighFrequencyAgentEvent(ev) {
					return scope.Manager.Checkpoint(dispatchID, meta.RunID, phaseForAgentEvent(ev), dt.progressCheckpointInterval)
				}
				return scope.Manager.AppendProgress(dispatchID, fmt.Sprintf("agent_event:%T", ev), persistedAgentEvent(ev), meta.RunID, phaseForAgentEvent(ev))
			}
			return nil
		},
		OnFinish: func(err error) error {
			if delegationWatch != nil {
				defer delegationWatch.Complete()
			}
			status := dispatch.StatusCompleted
			if err != nil {
				status = dispatch.StatusFailed
			}
			return finish(status, err)
		},
	}
	watchTransferred = true
	transferred = true
	return action, nil
}

func isHighFrequencyAgentEvent(ev iface.AgentEvent) bool {
	typeName := fmt.Sprintf("%T", ev)
	return strings.Contains(typeName, "ContentDeltaEvent") || strings.Contains(typeName, "ReasoningDeltaEvent") || strings.Contains(typeName, "ToolCallDeltaEvent")
}

func progressKindForAgentEvent(ev iface.AgentEvent) runwatch.ProgressKind {
	if isHighFrequencyAgentEvent(ev) {
		return runwatch.ProgressSemantic
	}
	return runwatch.ProgressStructural
}

func phaseForAgentEvent(ev iface.AgentEvent) string {
	if isHighFrequencyAgentEvent(ev) {
		return "streaming"
	}
	return "delegating"
}

func (dt *DelegateTool) beginDispatch(ctx context.Context, args delegateArgs) (string, bool, context.Context, error) {
	if dt.logger != nil {
		dt.logger.InfoContext(ctx, logger.CatTool, "delegate: executor decision",
			"requester", dt.SelfName, "target", args.Target, "dynamic_worker", args.DynamicWorker,
			"parallel_tasks", len(args.ParallelTasks), "efficiency_reason", args.EfficiencyReason)
	}
	scope, ok := dispatch.ScopeFromContext(ctx)
	if !ok {
		return "", false, ctx, nil
	}
	kind := dispatch.KindDelegate
	if dt.isPeerTarget != nil && dt.isPeerTarget(args.Target) {
		kind = dispatch.KindPeerHelp
	}
	result, err := scope.Manager.Begin(dispatch.BeginInput{
		RequestID: telemetryctx.FromContext(ctx).RequestID, ToolCallID: telemetryctx.FromContext(ctx).ToolCallID,
		Kind: kind, TaskName: args.TaskName, Task: args.Task, Context: args.Context, Requester: dt.SelfName,
		Executor: args.Target, RootID: scope.RootID, ParentID: scope.ParentID,
		RunID: telemetryctx.FromContext(ctx).RunID, Phase: "delegating",
	})
	if err != nil {
		return "", false, ctx, err
	}
	if scope.OnBegin != nil {
		scope.OnBegin(result.Record)
	}
	childScope := dispatch.Scope{OnBegin: scope.OnBegin, OnTerminal: scope.OnTerminal, Manager: scope.Manager, RootID: result.Record.RootID, ParentID: result.Record.ID}
	ctx = telemetryctx.WithMetadata(ctx, telemetryctx.Metadata{ParentDispatchID: scope.ParentID, DispatchID: result.Record.ID})
	return result.Record.ID, result.Reused, dispatch.WithScope(ctx, childScope), nil
}

func (dt *DelegateTool) assignExecutorInstance(ctx context.Context, id string, target iface.Locatable) error {
	provider, ok := target.(interface{ InstanceID() string })
	if !ok || id == "" {
		return nil
	}
	if scope, present := dispatch.ScopeFromContext(ctx); present {
		if err := scope.Manager.AssignExecutorInstance(id, provider.InstanceID()); err != nil {
			return err
		}
		if scope.OnBegin != nil {
			if record, found := scope.Manager.Get(id); found {
				scope.OnBegin(record)
			}
		}
	}
	return nil
}

func (dt *DelegateTool) finishDispatch(ctx context.Context, id string, status dispatch.Status, err error) error {
	if scope, ok := dispatch.ScopeFromContext(ctx); ok && id != "" {
		finishErr := scope.Manager.Finish(id, status, err)
		if finishErr == nil && scope.OnTerminal != nil {
			if record, ok := scope.Manager.Get(id); ok && record.Status != dispatch.StatusRunning {
				scope.OnTerminal(record)
			}
		}
		return finishErr
	}
	return nil
}

func persistedAgentEvent(ev iface.AgentEvent) any {
	payload := map[string]any{"event_type": fmt.Sprintf("%T", ev), "event": ev}
	if consumer, ok := ev.(iface.EventConsumer); ok {
		if delta, present := consumer.ContentDelta(); present {
			payload["content_delta"] = delta
		}
		if content, present := consumer.DoneContent(); present {
			payload["done_content"] = content
		}
		if err, present := consumer.Error(); present && err != nil {
			payload["error"] = err.Error()
		}
	}
	return payload
}

func (dt *DelegateTool) IsAsync() bool {
	return true
}

func (dt *DelegateTool) ProgressSupervised() bool {
	return true
}

// --- Context helper for event relay ---

type toolEventChannelCtxKey struct{}

func WithToolEventChannel(ctx context.Context, ch chan<- iface.AgentEvent) context.Context {
	return context.WithValue(ctx, toolEventChannelCtxKey{}, ch)
}

func ToolEventChannelFromCtx(ctx context.Context) (chan<- iface.AgentEvent, bool) {
	ch, ok := ctx.Value(toolEventChannelCtxKey{}).(chan<- iface.AgentEvent)
	return ch, ok
}
