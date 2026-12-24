// Package iface defines shared interfaces for the agent framework.
//
// This package breaks the circular dependency between agent and tools:
//
//	iface  ← agent (implements interfaces)
//	iface  ← tools (consumes interfaces)
//
// Without iface, tools could not reference agent event types, leading to
// reflect-based field access and interface{} channels.
package iface

import "context"

// AgentEvent is the shared event interface produced by agent streams.
//
// Concrete implementations live in the agent package. The exported marker
// method allows cross-package implementation. The agent package adds its
// own unexported marker for local sealing (exhaustive switch checking).
type AgentEvent interface {
	IsAgentEvent() // exported marker — enables cross-package implementation
}

// EventConsumer extracts typed data from agent events without requiring
// a type switch on concrete types. This allows the tools package to
// consume event data safely without importing the agent package.
//
// Each method returns (value, true) if the event carries that kind of
// data, or (zero, false) otherwise. Only the relevant event type returns
// true for each method:
//
//   - ContentDeltaEvent  → ContentDelta() returns (delta, true)
//   - DoneEvent          → DoneContent() returns (content, true)
//   - ErrorEvent         → Error() returns (err, true)
type EventConsumer interface {
	ContentDelta() (delta string, ok bool)
	DoneContent() (content string, ok bool)
	Error() (err error, ok bool)
}

// Locatable is the minimal Agent abstraction for delegation.
//
// DelegateTool uses this interface to communicate with target agents,
// decoupled from the concrete Agent type.
type Locatable interface {
	// Ask sends a blocking request and returns the final result.
	Ask(ctx context.Context, prompt string) (string, error)

	// AskStream sends a streaming request and returns a typed event channel.
	// The caller must consume the channel until close or cancel ctx.
	AskStream(ctx context.Context, prompt string) (<-chan AgentEvent, error)

	// ErrorCount returns the number of tool errors in the current job.
	ErrorCount() int32

	// LastError returns the most recent error message, or "".
	LastError() string
}

// AgentLocator looks up running Agent instances by ID.
//
// Implemented by agent.Registry. Used by DelegateTool to find target agents.
type AgentLocator interface {
	Locate(id string) (Locatable, bool)
}

// ─── Model Override Propagation ──────────────────────────────────────────────

// ModelOverrideParams carries model override data across package boundaries.
//
// Used to propagate task-level model configuration from parent to child agents
// during delegation (L1→L2→L3). Lives in iface to avoid circular imports
// between agent and tools packages.
type ModelOverrideParams struct {
	ProviderID      string // LLM provider (e.g., "deepseek"); empty = default
	ModelID         string // API model name (e.g., "deepseek-v4-pro")
	ThinkingEnabled bool   // enable thinking/reasoning mode
	ReasoningEffort string // "high" | "max" | ""
	ThinkingType    string // thinking.type value: "enabled" (DeepSeek) or "adaptive" (MiniMax etc.)
	TaskType        string // task type: general, engineering, or research
	ContextWindow   int    // model context window capacity (tokens); 0 = unchanged
	Vision          bool   // model supports multimodal image_url content parts
}

// DoneNotifier is optionally implemented by Locatable targets returned from
// SpawnFn/SpawnChild. The delegation caller (sync DelegateTool.Execute or
// async execToolsWithAsync goroutine) calls OnDelegationDone after the event
// stream closes, signaling that the spawned agent can be reaped.
type DoneNotifier interface {
	OnDelegationDone()
}

// ModelOverridable is optionally implemented by Locatable targets that
// support per-ask model override propagation during delegation.
//
// DelegateTool checks this via type assertion before calling AskStream,
// allowing the parent's task-level model to flow to child agents.
type ModelOverridable interface {
	SetModelOverride(params *ModelOverrideParams)
}

// ModelPinner is optionally implemented by delegation targets that run on a
// model of their own. PinnedModelOverride returns nil when the target inherits
// the caller's model.
type ModelPinner interface {
	PinnedModelOverride() *ModelOverrideParams
}

// ContextForDelegateTarget returns the context a delegated task runs under. A
// target with its own model replaces the caller's model override, so a team
// leader keeps its configured model under any L1 model choice, and a member
// with its own model keeps it under its leader's. A target without one inherits
// the caller's override unchanged. The caller's task type is kept either way.
func ContextForDelegateTarget(ctx context.Context, target any) context.Context {
	pinner, ok := target.(ModelPinner)
	if !ok {
		return ctx
	}
	pinned := pinner.PinnedModelOverride()
	if pinned == nil {
		return ctx
	}
	next := *pinned
	if inherited := ModelOverrideFromContext(ctx); inherited != nil {
		next.TaskType = inherited.TaskType
	}
	return ContextWithModelOverride(ctx, &next)
}

// ─── Transcript Sink ─────────────────────────────────────────────────────────

// TranscriptSink receives agent events at the moment they are produced, before
// any consumer sees them. The Session installs one per request; the sink
// ignores events whose owner is not the session's leader agent, so delegated
// child agents never write into the parent conversation.
type TranscriptSink interface {
	PublishAgentEvent(owner string, ev AgentEvent)
}

type transcriptSinkCtxKey struct{}

// ContextWithTranscriptSink installs the transcript sink for a request.
func ContextWithTranscriptSink(ctx context.Context, sink TranscriptSink) context.Context {
	if sink == nil {
		return ctx
	}
	return context.WithValue(ctx, transcriptSinkCtxKey{}, sink)
}

// TranscriptSinkFromContext returns the request's transcript sink, or nil.
func TranscriptSinkFromContext(ctx context.Context) TranscriptSink {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(transcriptSinkCtxKey{}).(TranscriptSink)
	return v
}

// ─── WorkDir Context Propagation ──────────────────────────────────────────────

type workDirCtxKey struct{}

// ContextWithWorkDir injects a working directory into the context.
// Used by the agent framework to propagate the agent's workDir to tools.
func ContextWithWorkDir(ctx context.Context, dir string) context.Context {
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, workDirCtxKey{}, dir)
}

// WorkDirFromContext extracts the working directory from context.
// Returns "" if not set.
func WorkDirFromContext(ctx context.Context) string {
	v, _ := ctx.Value(workDirCtxKey{}).(string)
	return v
}

// Context helpers for model override propagation through tool execution.

type modelOverrideCtxKey struct{}

// ContextWithModelOverride injects model override params into a context.
// Used by agent.execToolStream to propagate the override to DelegateTool.
func ContextWithModelOverride(ctx context.Context, params *ModelOverrideParams) context.Context {
	if params == nil {
		return ctx
	}
	return context.WithValue(ctx, modelOverrideCtxKey{}, params)
}

// ContextWithoutModelOverride drops a propagated override, so a delegated agent
// runs on its own configuration.
func ContextWithoutModelOverride(ctx context.Context) context.Context {
	return context.WithValue(ctx, modelOverrideCtxKey{}, (*ModelOverrideParams)(nil))
}

// ModelOverrideFromContext extracts model override params from context.
// Returns nil if no override was propagated.
func ModelOverrideFromContext(ctx context.Context) *ModelOverrideParams {
	v, _ := ctx.Value(modelOverrideCtxKey{}).(*ModelOverrideParams)
	return v
}

// ─── AgentName Context Propagation ──────────────────────────────────────────────

type agentNameCtxKey struct{}

// ContextWithAgentName injects an agent name into the context.
func ContextWithAgentName(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, agentNameCtxKey{}, name)
}

// AgentNameFromContext extracts the agent name from context.
// Returns "" if not set.
func AgentNameFromContext(ctx context.Context) string {
	v, _ := ctx.Value(agentNameCtxKey{}).(string)
	return v
}

type cronExecutionCtxKey struct{}

// ContextWithCronExecution marks a temporary agent that is executing an
// already-triggered cron job. Such an agent must not create or manage jobs.
func ContextWithCronExecution(ctx context.Context) context.Context {
	return context.WithValue(ctx, cronExecutionCtxKey{}, true)
}

// IsCronExecution reports whether the agent is running inside a cron trigger.
func IsCronExecution(ctx context.Context) bool {
	v, _ := ctx.Value(cronExecutionCtxKey{}).(bool)
	return v
}

type qbotCtxKey struct{}

type mediaDeliveryCtxKey struct{}

// ContextWithMediaDelivery marks a request as originating from a channel that
// can deliver files produced by the SendFile tool.
func ContextWithMediaDelivery(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, mediaDeliveryCtxKey{}, enabled)
}

// MediaDeliveryFromContext reports whether the current request has a bound
// channel media delivery route.
func MediaDeliveryFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(mediaDeliveryCtxKey{}).(bool)
	return v
}

// ContextWithIsQBot injects the QQ Bot status into context.
func ContextWithIsQBot(ctx context.Context, isQBot bool) context.Context {
	return context.WithValue(ctx, qbotCtxKey{}, isQBot)
}

// IsQBotFromContext extracts the QQ Bot status from context.
// Returns false if not present.
func IsQBotFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(qbotCtxKey{}).(bool)
	return v
}
