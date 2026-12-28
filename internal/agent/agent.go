package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/skill"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
)

// ─── Types ───────────────────────────────────────────────────────────────────

// job is a "unit of work" flowing in the mailbox
//
// It is a closure, encapsulating "what needs to be done this time" (including caller data and reply channel).
// All upper-layer APIs (Ask / Submit / future Session) construct and deliver jobs with different semantics.
// Not exposed externally.
type job func(ctx context.Context)

// ─── Agent ───────────────────────────────────────────────────────────────────

// Agent is a long-running unit bound with LLM + configuration + logs
//
// Lifecycle:
//
//	NewAgent → Start → [ Ask / Submit ]* → Stop → Stopped
//	                                                 ↓
//	                                                 Restartable after Stop
//
// Concurrency safety:
//   - Ask / Submit / State / Done / Err / Stop can be called concurrently by multiple goroutines
//   - Jobs in the mailbox are executed serially within the run goroutine (naturally mutually exclusive)
//   - Start and Stop are mutually exclusive (only one modifies the lifecycle field at a time)
type Agent struct {
	promptMu sync.RWMutex // guards live SystemPrompt updates and runtime reads
	Def      Definition
	LLM      LLMClient
	Log      *logger.Logger

	// Configuration (immutable after construction)
	mailboxCap    int
	tools         *tools.ToolRegistry  // Underlying execution primitives
	skills        *skill.SkillRegistry // Context injection mechanism
	parallelTools bool                 // When true, multiple tool_calls in one turn are executed concurrently using errgroup

	// toolTimeouts specifies the timeout duration for Execute by tool.Name() (0/nil = no single tool timeout)
	// execToolStream wraps ctx with context.WithTimeout; timeout errors are formatted
	// as "error: tool timeout after Xs" and fed back to LLM (without interrupting the loop).
	toolTimeouts map[string]time.Duration

	// runtime fields: allocated at Start, 'done' retained after Stop until next Start overwrites it
	// mu is only for mutual exclusion on Start/Stop paths; hot paths (Ask/Submit) read via snapshot
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	mailbox chan job
	done    chan struct{}

	// WorkDir is the working directory for this agent's tool execution.
	// L1 uses the global workDir (~/.soloqueue). L2/L3 use a project-specific
	// directory chosen at delegation time. Tools like Bash default their cwd
	// to this path. Project configs (.claude/, AGENTS.md, CLAUDE.md) are
	// loaded relative to this directory.
	WorkDir string

	// mcpServers are the MCP servers this agent was built with; a hot reload
	// refreshes those servers' tools in place.
	mcpServers atomic.Pointer[[]MCPServer]

	// harness runs conversation turns when set; nil means the native loop.
	harness harness.Engine
	// harnessTask runs delegated tasks when set.
	harnessTask harness.Engine
	// peerTeams returns the leaders of other teams a leader may ask now. nil for
	// an agent that leads no team.
	peerTeams func() []TargetRef

	// InstanceID is the unique identifier (UUID) for an Agent instance, separate from Def.ID (template/role identifier).
	// Supports multiple Agent instances of the same template coexisting (parallel scheduling).
	InstanceID string

	// Asynchronous delegation tracking (L1 specific). The map key is a
	// per-Agent registry key, not the LLM iteration number: multiple requests
	// may legitimately be at iter=0 while L1 is serving concurrent work.
	turnMu       sync.RWMutex
	asyncTurns   map[int]*asyncTurnState
	asyncTurnSeq atomic.Uint64

	// taskWg tracks spawned async goroutines (execToolsWithAsync, watchDelegatedTask).
	// When Stop is called, runJob waits for taskWg before closing done, ensuring
	// all spawned goroutines have completed and are not left as orphans.
	taskWg sync.WaitGroup

	// Priority mailbox (L1 enabled; nil means a regular job channel)
	priorityMailbox *PriorityMailbox

	// modelOverride is a per-ask model parameter override.
	// Set by the router before submitting an ask job, consumed by streamLoop,
	// and auto-cleared when the ask completes. Thread-safe via atomic pointer.
	modelOverride atomic.Pointer[ModelParams]
	// activeModelOverride projects the currently executing tracked job for
	// runtime/UI observation. Execution itself reads the request context.
	activeModelOverride atomic.Pointer[ModelParams]

	// turnTerminated is set by execToolStream when a TurnTerminator tool
	// successfully completes and signals the turn should end. streamLoop
	// checks this flag after postIteration and breaks the loop.
	turnTerminated atomic.Bool
	quarantined    atomic.Bool
	schedulable    atomic.Bool

	jobMu      sync.Mutex
	scheduleMu sync.Mutex
	currentJob *jobTracker
	// recoveryFence rejects new mailbox work while the exact request that
	// tripped a watchdog is being given its cancellation grace period.
	recoveryFence *jobTracker
	jobSeq        atomic.Uint64

	// runtime bundles all mutable runtime observability state under a single
	// RWMutex. Includes lifecycle state, error tracking, circuit breaker,
	// exit error, and work-tracking fields. Read by inspect_agent tool and API;
	// written by the agent's own goroutine (single writer).
	runtimeMu sync.RWMutex
	runtime   agentRuntime

	watchSlots []watchSlot
	watchMu    sync.RWMutex
	watchSeq   int64

	onStateChange func(State) // called after every state transition
}

// Option is a functional option for NewAgent
type Option func(*Agent)

// WithMailboxCap sets the mailbox capacity (default DefaultMailboxCap = 16)
// cap <= 0 will be ignored (uses default value)
func WithMailboxCap(cap int) Option {
	return func(a *Agent) {
		if cap > 0 {
			a.mailboxCap = cap
		}
	}
}

// WithSkills registers a batch of Skills to the agent's SkillRegistry
//
// A Skill is an executable skill definition, called by the LLM via built-in tools.
// Multiple calls to WithSkills accumulate (on the same SkillRegistry); a Skill with the same name will still panic.
func WithSkills(skills ...*skill.Skill) Option {
	return func(a *Agent) {
		if len(skills) == 0 {
			return
		}
		if a.skills == nil {
			a.skills = skill.NewSkillRegistry()
		}
		for _, s := range skills {
			if err := a.skills.Register(s); err != nil {
				panic(fmt.Sprintf("agent: WithSkills: %v", err))
			}
		}
	}
}

// WithTools registers a batch of Tools to the agent's ToolRegistry
//
// A Tool is an underlying execution primitive, called by the LLM via function calling.
// Duplicate name / empty Tool.Name() / nil tool will panic — this is a build-time programming error,
// must fail early. Production code should ensure tool names are unique.
//
// Multiple calls to WithTools accumulate (on the same registry); a tool with the same name will still panic.
func WithTools(ts ...tools.Tool) Option {
	return func(a *Agent) {
		if len(ts) == 0 {
			return
		}
		if a.tools == nil {
			a.tools = tools.NewToolRegistry()
		}
		for _, t := range ts {
			if err := a.tools.Register(t); err != nil {
				panic(fmt.Sprintf("agent: WithTools: %v", err))
			}
		}
	}
}

// WithParallelTools enables/disables concurrent execution of multiple tool_calls in the same turn
//
// Defaults to false (sequential, maintaining current behavior).
//
// When enabled: if len(toolCalls) > 1 in runOnceStream, it uses the errgroup concurrent path;
// a single tool_call still executes sequentially (no concurrency benefit, saves goroutine creation).
//
// Event order guarantee:
//   - In concurrent scenarios, the relative order of `ToolExecStart` / `ToolExecDone` events
//     is determined by goroutine scheduling; for any given `call_id`, `Start` always precedes `Done`.
//   - The `role=tool` messages fed back to the LLM are **strictly in the original LLM tool_calls order**,
//     not disrupted by goroutine completion order.
//
// Error semantics are consistent with sequential execution: tool execution errors (including panic / ctx cancellation) are formatted as
// `"error: ..."` and fed back to the LLM, without interrupting the loop; errgroup never short-circuits.
func WithParallelTools(enabled bool) Option {
	return func(a *Agent) {
		a.parallelTools = enabled
	}
}

// WithToolTimeout sets the timeout duration for Execute for a given tool.Name()
//
// Semantics:
//   - d > 0: wraps ctx with context.WithTimeout inside execToolStream; upon timeout,
//     it is **formatted as** `"error: tool timeout after <d>"` and fed back to LLM,
//     without interrupting the entire Ask loop (consistent with regular tool errors)
//   - d <= 0: removes the timeout configuration for this tool (reverts to no timeout, inherits upstream ctx)
//   - Multiple calls for the same name: the last call takes precedence
//
// Example:
//
//	agent.NewAgent(def, llm, log,
//	    agent.WithTools(tools...),
//	    agent.WithToolTimeout("Bash", 30*time.Second),
//	    agent.WithToolTimeout("WebFetch", 10*time.Second),
//	)
//
// Does not affect ctx cancellation path: caller ctx cancellation (Stop / Ask ctx) still propagates according to original semantics
// immediately to the current tool (WithTimeout is an **additional** deadline, not overwriting the parent ctx).
func WithToolTimeout(name string, d time.Duration) Option {
	return func(a *Agent) {
		if a.toolTimeouts == nil {
			a.toolTimeouts = make(map[string]time.Duration)
		}
		if d <= 0 {
			delete(a.toolTimeouts, name)
			return
		}
		a.toolTimeouts[name] = d
	}
}

// WithPriorityMailbox enables priority mailbox (L1 specific)
//
// When enabled:
//   - High-priority jobs (delegation callbacks, timeout events) are delivered via highCh
//   - Normal-priority jobs (user Ask/Submit) are delivered via normalCh
//   - The run goroutine prioritizes consuming from highCh to ensure delegation results are not blocked by new messages
func WithPriorityMailbox() Option {
	return func(a *Agent) {
		a.priorityMailbox = NewPriorityMailbox()
	}
}

// WithSchedulingPending constructs an Agent that may be started and registered
// but cannot be selected through Registry scheduling until its lifecycle owner
// publishes the generation with ActivateScheduling.
func WithSchedulingPending() Option {
	return func(a *Agent) { a.schedulable.Store(false) }
}

// ActivateScheduling publishes a fully owned Agent generation to Registry
// locators. Direct lifecycle calls remain available while pending so Session
// can prepare and retire a rejected candidate safely.
func (a *Agent) ActivateScheduling() {
	if a != nil {
		a.schedulable.Store(true)
	}
}

// DeactivateScheduling removes an Agent generation from scheduling selection
// before its replacement is published.
func (a *Agent) DeactivateScheduling() {
	if a != nil {
		a.schedulable.Store(false)
	}
}

// Schedulable reports whether Registry locators may hand this Agent to new
// external work.
func (a *Agent) Schedulable() bool {
	return a != nil && a.schedulable.Load()
}

// WithInstanceID overrides the auto-generated UUID instance ID.
// Primarily for deterministic testing.
func WithInstanceID(id string) Option {
	return func(a *Agent) {
		a.InstanceID = id
	}
}

// WithAgentWorkDir sets the working directory for this agent's tool execution.
//
// When set, tools like Bash will default their cwd to this directory.
// Project configs (.claude/, AGENTS.md, CLAUDE.md) are loaded relative to
// this path. L1 uses the global ~/.soloqueue; L2/L3 use a project-specific
// directory chosen at delegation time.
func WithAgentWorkDir(dir string) Option {
	return func(a *Agent) {
		a.WorkDir = dir
	}
}

// SetDelegateSpawnFn replaces the SpawnFn on the DelegateTool with the given
// leaderID. This is used after Supervisor creation to wire L2→L3 delegation
// through the Supervisor so spawned L3 children are tracked.
//
// SetDelegateSpawnFn checks if the delegate tool is registered on this agent.
func (a *Agent) SetDelegateSpawnFn(leaderID string, spawnFn func(ctx context.Context, task string, workDir string) (iface.Locatable, error)) bool {
	if a.tools == nil {
		return false
	}
	_, ok := a.tools.Get("delegate")
	return ok
}

// SetSystemPrompt replaces the agent's system prompt.
// The caller is responsible for also updating the context window
// via ctxwin.ContextWindow.ReplacePrimarySystem().
// Runtime reads take a snapshot, so reload is safe during asynchronous jobs.
func (a *Agent) SetSystemPrompt(prompt string) {
	a.promptMu.Lock()
	defer a.promptMu.Unlock()
	a.Def.SystemPrompt = prompt
}

func (a *Agent) systemPrompt() string {
	a.promptMu.RLock()
	defer a.promptMu.RUnlock()
	return a.Def.SystemPrompt
}

// RegisterTool registers a tool into the agent's ToolRegistry at runtime.
func (a *Agent) RegisterTool(t tools.Tool) error {
	if a.tools == nil {
		return fmt.Errorf("agent %q: ToolRegistry is nil", a.Def.ID)
	}
	return a.tools.Register(t)
}

// MCPServer is an MCP server whose tools this agent carries. Project marks a
// server defined by the agent's project config rather than the global mcp.json.
type MCPServer struct {
	Name    string
	Project bool
}

// SetMCPServers records the MCP servers whose tools this agent carries.
func (a *Agent) SetMCPServers(servers []MCPServer) {
	cp := append([]MCPServer(nil), servers...)
	a.mcpServers.Store(&cp)
}

// MCPServers returns the recorded MCP servers.
func (a *Agent) MCPServers() []MCPServer {
	if p := a.mcpServers.Load(); p != nil {
		return *p
	}
	return nil
}

// ReplaceToolPrefix unregisters every tool under prefix and registers repl
// instead, so a live agent picks up MCP server changes without a rebuild.
func (a *Agent) ReplaceToolPrefix(prefix string, repl []tools.Tool) {
	if a.tools == nil {
		return
	}
	for _, name := range a.tools.Names() {
		if strings.HasPrefix(name, prefix) {
			a.tools.Unregister(name)
		}
	}
	for _, t := range repl {
		if err := a.tools.Register(t); err != nil && a.Log != nil {
			a.Log.Warn(logger.CatMCP, "re-register MCP tool failed", "tool", t.Name(), "err", err.Error())
		}
	}
}

func (a *Agent) HasTool(name string) bool {
	if a.tools == nil {
		return false
	}
	_, ok := a.tools.Get(name)
	return ok
}

// PendingDelegations returns the number of pending asynchronous delegation turns
func (a *Agent) PendingDelegations() int {
	a.turnMu.RLock()
	defer a.turnMu.RUnlock()
	return len(a.asyncTurns)
}

// MailboxDepth returns the mailbox queue depth
//
// For PriorityMailbox, returns (high, normal); for a regular mailbox, returns (0, len(mailbox)).
// The values are approximate (channel length is not precisely locked).
func (a *Agent) MailboxDepth() (high, normal int) {
	a.mu.Lock()
	pm := a.priorityMailbox
	mb := a.mailbox
	a.mu.Unlock()

	if pm != nil {
		return pm.Len()
	}
	if mb != nil {
		return 0, len(mb)
	}
	return 0, 0
}

// SetModelOverride sets per-ask model parameters that take precedence over
// Definition defaults. Called by the router BEFORE AskStream/Ask.
// The override is automatically cleared when the ask completes.
//
// Thread-safe (atomic pointer store). Calling with nil clears the override.
func (a *Agent) SetModelOverride(params *ModelParams) {
	a.modelOverride.Store(params)
	a.mu.Lock()
	fn := a.onStateChange
	a.mu.Unlock()
	if fn != nil {
		fn(a.State())
	}
}

// ClearModelOverride removes the per-ask override, reverting to Definition defaults.
func (a *Agent) ClearModelOverride() {
	a.modelOverride.Store(nil)
	a.mu.Lock()
	fn := a.onStateChange
	a.mu.Unlock()
	if fn != nil {
		fn(a.State())
	}
}

// ModelOverride returns the current per-ask model override, or nil if none is active.
// Thread-safe (atomic pointer load).
func (a *Agent) ModelOverride() *ModelParams {
	if active := a.activeModelOverride.Load(); active != nil {
		return active
	}
	return a.modelOverride.Load()
}

// EffectiveModelID returns the model selected for the current request, if any.
func (a *Agent) EffectiveModelID() string {
	if mp := a.ModelOverride(); mp != nil {
		return mp.ModelID
	}
	return ""
}

// PinnedModelOverride implements iface.ModelPinner: an agent whose model is its
// own (Definition.ModelPinned) runs a delegated task on that model rather than
// on the caller's. nil means the agent inherits the caller's model.
func (a *Agent) PinnedModelOverride() *iface.ModelOverrideParams {
	if a == nil || !a.Def.ModelPinned {
		return nil
	}
	return &iface.ModelOverrideParams{
		ProviderID:      a.Def.ProviderID,
		ModelID:         a.Def.ModelID,
		ThinkingEnabled: a.Def.ThinkingEnabled,
		ReasoningEffort: a.Def.ReasoningEffort,
		ThinkingType:    a.Def.ThinkingType,
		ContextWindow:   a.Def.ContextWindow,
		Vision:          a.Def.Vision,
	}
}

// EffectiveProviderID returns the provider selected for the current request, if any.
func (a *Agent) EffectiveProviderID() string {
	if mp := a.ModelOverride(); mp != nil {
		return mp.ProviderID
	}
	return ""
}

// EffectiveContextWindow returns the request capacity or the default.
func (a *Agent) EffectiveContextWindow() int {
	if mp := a.ModelOverride(); mp != nil && mp.ContextWindow > 0 {
		return mp.ContextWindow
	}
	return a.Def.ContextWindow
}

// EffectiveTaskType returns the task type from the current per-ask override.
// Thread-safe (atomic pointer load).
func (a *Agent) EffectiveTaskType() string {
	if mp := a.ModelOverride(); mp != nil {
		return mp.TaskType
	}
	return ""
}

// RecordError increments the error counter and stores the error message.
// Called from streamLoop (LLM errors) and watchDelegatedTask (delegation failures).
func (a *Agent) RecordError(err error) {
	a.runtimeMu.Lock()
	a.runtime.errCount++
	a.runtime.lastErr = err.Error()
	a.runtimeMu.Unlock()
}

// ResetErrors clears the per-job error counters. Called at the start of
// each new job in run.go.
func (a *Agent) ResetErrors() {
	a.runtimeMu.Lock()
	a.runtime.errCount = 0
	a.runtime.lastErr = ""
	a.runtimeMu.Unlock()
}

// ErrorCount returns the number of errors recorded in the current job.
func (a *Agent) ErrorCount() int32 {
	a.runtimeMu.RLock()
	defer a.runtimeMu.RUnlock()
	return a.runtime.errCount
}

// LastError returns the most recent error message, or "" if none.
func (a *Agent) LastError() string {
	a.runtimeMu.RLock()
	defer a.runtimeMu.RUnlock()
	return a.runtime.lastErr
}

// ─── Circuit breaker ────────────────────────────────────────────────────

// IncrementConsecutiveFailures increments the circuit breaker counter and
// returns the new value. Called by streamLoop on fatal errors.
func (a *Agent) IncrementConsecutiveFailures() int32 {
	a.runtimeMu.Lock()
	a.runtime.consecutiveFailures++
	a.runtime.lastFailureAt = time.Now()
	v := a.runtime.consecutiveFailures
	a.runtimeMu.Unlock()
	return v
}

func (a *Agent) ResetConsecutiveFailures() {
	a.runtimeMu.Lock()
	a.runtime.consecutiveFailures = 0
	a.runtime.lastFailureAt = time.Time{}
	a.runtimeMu.Unlock()
}

// CircuitBreakerOpen reports whether new work must be rejected. After the
// cooldown it resets the failure count and permits one recovery attempt.
func (a *Agent) CircuitBreakerOpen() bool {
	a.runtimeMu.Lock()
	defer a.runtimeMu.Unlock()

	if a.runtime.consecutiveFailures < DefaultMaxConsecutiveFailures {
		return false
	}
	if !a.runtime.lastFailureAt.IsZero() && time.Since(a.runtime.lastFailureAt) >= DefaultCircuitBreakerResetTimeout {
		a.runtime.consecutiveFailures = 0
		a.runtime.lastFailureAt = time.Time{}
		return false
	}
	return true
}

func (a *Agent) ConsecutiveFailures() int32 {
	a.runtimeMu.RLock()
	defer a.runtimeMu.RUnlock()
	return a.runtime.consecutiveFailures
}

// CurrentWork returns a consistent snapshot of the agent's current runtime
// observability state including lifecycle state, work tracking, errors, and
// delegation count.
func (a *Agent) CurrentWork() WorkStatus {
	a.runtimeMu.RLock()
	defer a.runtimeMu.RUnlock()
	var elapsed string
	if !a.runtime.startedAt.IsZero() {
		elapsed = time.Since(a.runtime.startedAt).Truncate(time.Millisecond).String()
	}
	return WorkStatus{
		State:               a.runtime.state,
		Prompt:              a.runtime.prompt,
		Iteration:           int(a.runtime.iter),
		CurrentTool:         a.runtime.tool,
		CurrentToolArgs:     a.runtime.toolArgs,
		Elapsed:             elapsed,
		ErrorCount:          int(a.runtime.errCount),
		LastError:           a.runtime.lastErr,
		ConsecutiveFailures: int(a.runtime.consecutiveFailures),
		PendingDelegations:  a.pendingDelegationsLocked(),
	}
}

func (a *Agent) pendingDelegationsLocked() int {
	return len(a.asyncTurns)
}

// ─── Runtime state helpers (agent goroutine only) ────────────────────────

// SetOnStateChange registers a callback invoked (outside any lock) after every
// state transition. Must be set before Start. The callback receives the new state.
func (a *Agent) SetOnStateChange(fn func(State)) {
	a.mu.Lock()
	a.onStateChange = fn
	a.mu.Unlock()
}

func (a *Agent) setRuntimeState(s State) {
	if a.quarantined.Load() {
		s = StateQuarantined
	}
	a.runtimeMu.Lock()
	a.runtime.state = s
	a.runtimeMu.Unlock()
	if fn := a.onStateChange; fn != nil {
		fn(s)
	}
}

func (a *Agent) setRuntimeExitErr(err error) {
	a.runtimeMu.Lock()
	a.runtime.exitErr = err
	a.runtimeMu.Unlock()
}

func (a *Agent) setWorkStart(prompt string) {
	a.runtimeMu.Lock()
	if a.quarantined.Load() {
		a.runtime.state = StateQuarantined
	} else {
		a.runtime.state = StateProcessing
	}
	a.runtime.prompt = prompt
	a.runtime.startedAt = time.Now()
	a.runtimeMu.Unlock()
}

func (a *Agent) setWorkIter(iter int) {
	a.runtimeMu.Lock()
	a.runtime.iter = int32(iter)
	a.runtimeMu.Unlock()
}

func (a *Agent) setWorkTool(name, args string) {
	a.runtimeMu.Lock()
	a.runtime.tool = name
	a.runtime.toolArgs = args
	a.runtimeMu.Unlock()
}

func (a *Agent) clearWorkTool() {
	a.runtimeMu.Lock()
	a.runtime.tool = ""
	a.runtime.toolArgs = ""
	a.runtimeMu.Unlock()
}

func (a *Agent) clearWork() {
	a.runtimeMu.Lock()
	a.runtime.prompt = ""
	a.runtime.iter = 0
	a.runtime.tool = ""
	a.runtime.toolArgs = ""
	if a.quarantined.Load() {
		a.runtime.state = StateQuarantined
	} else {
		a.runtime.state = StateIdle
	}
	a.runtimeMu.Unlock()
}

// cleanupAsyncTurns terminalizes all pending turns. Exact stream exits use
// abandonAsyncTurnForOutput so a foreground L1 completion cannot cancel an
// unrelated yielded delegation.
func (a *Agent) cleanupAsyncTurns() {
	a.turnMu.Lock()
	turns := make([]*asyncTurnState, 0, len(a.asyncTurns))
	for iter, turn := range a.asyncTurns {
		turns = append(turns, turn)
		delete(a.asyncTurns, iter)
	}
	a.turnMu.Unlock()
	for _, turn := range turns {
		a.terminateAsyncTurn(turn)
	}
}

// ─── Event subscription (Watch mode) ────────────────────────────────────

type watchSlot struct {
	ch chan AgentEvent
	id int64
}

// Watch returns a buffered channel that receives a copy of all AgentEvent
// produced by this agent's current (or next) job execution. Returns a cancel
// function to unsubscribe and close the channel.
//
// The channel has a 64-slot buffer. If the watcher falls behind, events are
// silently dropped (non-blocking fan-out) to avoid backpressure on the
// primary consumer.
//
// Only events from the current/next streamLoop are broadcast; idle agents
// produce no events. Call after Ask/AskStream has started.
func (a *Agent) Watch() (<-chan AgentEvent, func()) {
	ch := make(chan AgentEvent, 64)
	a.watchMu.Lock()
	defer a.watchMu.Unlock()
	a.watchSeq++
	id := a.watchSeq
	a.watchSlots = append(a.watchSlots, watchSlot{ch: ch, id: id})
	cancel := func() {
		a.watchMu.Lock()
		defer a.watchMu.Unlock()
		for i, s := range a.watchSlots {
			if s.id == id {
				a.watchSlots = append(a.watchSlots[:i], a.watchSlots[i+1:]...)
				close(ch)
				return
			}
		}
	}
	return ch, cancel
}

// emitToWatchers never backpressures the primary consumer. Pending-input
// boundaries are delivery-critical: when full, a watcher drops one older
// ordinary event to retain the ownership transition.
func (a *Agent) emitToWatchers(ev AgentEvent) {
	a.watchMu.Lock()
	defer a.watchMu.Unlock()
	_, boundary := ev.(PendingInputStartedEvent)
	for _, s := range a.watchSlots {
		select {
		case s.ch <- ev:
		default:
			if !boundary {
				continue
			}
			buffered := make([]AgentEvent, 0, cap(s.ch))
		Drain:
			for {
				select {
				case queued := <-s.ch:
					buffered = append(buffered, queued)
				default:
					break Drain
				}
			}
			drop := -1
			for i, queued := range buffered {
				if _, critical := queued.(PendingInputStartedEvent); !critical {
					drop = i
					break
				}
			}
			if drop < 0 && len(buffered) > 0 {
				// A completely boundary-saturated watcher coalesces by replacing
				// the oldest transition. The latest ownership state stays visible.
				drop = 0
			}
			for i, queued := range buffered {
				if i != drop {
					s.ch <- queued
				}
			}
			if drop >= 0 || len(buffered) == 0 {
				// Cancellation and producers share watchMu, so the channel cannot
				// close or be refilled before this bounded priority send.
				s.ch <- ev
			}
		}
	}
}

// NewAgent constructs an agent that is not yet Started
//
// log can be nil (in which case log calls are skipped).
// Start must be called before it can begin receiving Ask / Submit.
func NewAgent(def Definition, llm LLMClient, log *logger.Logger, opts ...Option) *Agent {
	a := &Agent{
		Def:        def,
		LLM:        llm,
		Log:        log,
		InstanceID: uuid.NewString(),
		mailboxCap: DefaultMailboxCap,
		asyncTurns: make(map[int]*asyncTurnState),
	}
	a.schedulable.Store(true)
	for _, opt := range opts {
		opt(a)
	}
	a.runtime.state = StateStopped
	return a
}
