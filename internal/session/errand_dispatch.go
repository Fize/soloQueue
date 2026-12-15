package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
)

const errandDispatcherSystemPrompt = `You are the errand dispatcher of SoloQueue, a background role with no conversation partner. Each message gives you errands to decide. Act only through the dispatch_errands tool, decide every errand in the message, then end your turn with a one-line summary. Never modify files or run commands that change anything.`

// dispatcherReadOnlyTools are the base tools the Dispatcher may use to look
// at a project before deciding. It must never change files.
var dispatcherReadOnlyTools = map[string]bool{"Read": true, "Grep": true, "Glob": true}

// BuildErrandDispatcher builds the headless session for one Dispatcher pass.
// It runs on the default model with its own system prompt and only
// read-only tools plus dispatch, never appears in the session list and
// receives no user messages. The timeline goes to logDir.
func (b *Builder) BuildErrandDispatcher(ctx context.Context, runID, logDir string, dispatch tools.Tool) (*Session, error) {
	defModel := b.RT.ReadDefaultModel()
	apiModel := defModel.APIModel
	if apiModel == "" {
		apiModel = defModel.ID
	}
	thinkingEnabled, thinkingType, effort := config.ThinkingParams(defModel, b.RT.ReadDefaultEffort())
	agentID := "errand-dispatcher-" + runID
	def := agent.Definition{
		ID:              agentID,
		Name:            "Dispatcher",
		Kind:            agent.KindCustom,
		ModelID:         apiModel,
		Temperature:     defModel.Generation.Temperature,
		MaxTokens:       defModel.Generation.MaxTokens,
		ThinkingEnabled: thinkingEnabled,
		ThinkingType:    thinkingType,
		ReasoningEffort: effort,
		MaxIterations:   60,
		ProviderID:      defModel.ProviderID,
		ContextWindow:   defModel.ContextWindow,
		SystemPrompt:    errandDispatcherSystemPrompt,
	}

	sessLog, err := b.newSessionLogger()
	if err != nil {
		return nil, fmt.Errorf("build dispatcher logger: %w", err)
	}
	cfg := b.RT.ReadToolsCfg()
	cfg.WorkDir = b.WorkDir
	cfg.Logger = sessLog
	cfg.ManageCron = false
	var ts []tools.Tool
	for _, t := range tools.BuildBase(cfg) {
		if dispatcherReadOnlyTools[t.Name()] {
			ts = append(ts, t)
		}
	}
	ts = append(ts, dispatch)
	a := agent.NewAgent(def, b.RT.ReadLLMClient(), sessLog,
		agent.WithTools(ts...),
		agent.WithAgentWorkDir(b.WorkDir),
		agent.WithParallelTools(true),
		agent.WithToolTimeout("Glob", 30*time.Second),
		agent.WithToolTimeout("Grep", 30*time.Second),
		agent.WithToolTimeout("Read", 30*time.Second),
	)

	tl, err := b.newTimelineWriter(logDir, sessLog)
	if err != nil {
		_ = sessLog.Close()
		return nil, fmt.Errorf("build dispatcher timeline: %w", err)
	}
	window := def.ContextWindow
	if window <= 0 {
		window = agent.DefaultContextWindow
	}
	cw := ctxwin.NewContextWindow(window, window/10, 0, b.RT.Tokenizer,
		ctxwin.WithPushHook(timelinePushHook(tl, agentID, sessLog)),
		ctxwin.WithCompactor(b.RT.Compactor),
	)
	cw.SetReplayMode(true)
	cw.Push(ctxwin.RoleSystem, def.SystemPrompt)
	cw.SetReplayMode(false)
	if err := a.Start(context.Background()); err != nil {
		tl.Close()
		_ = sessLog.Close()
		return nil, fmt.Errorf("start dispatcher agent: %w", err)
	}
	s := NewSession("errand-dispatcher-"+runID+"-session", "L1", a, cw, tl, sessLog.Child())
	s.SetRunWatch(b.RT.RunWatch)
	s.SetAgentRegistry(b.RT.AgentRegistry)
	s.modelLookup = ModelLookupForStack(b.RT)
	s.defaultModelLookup = DefaultModelLookupForStack(b.RT)
	return s, nil
}

// ErrandDispatchHost runs Dispatcher passes (errand.DispatchHost), each in
// a fresh headless session whose log is kept under
// logs/errands/dispatcher/<run_id>/.
type ErrandDispatchHost struct {
	builder *Builder
	store   *errand.Store
	dir     *errand.Directory
	// Timeout bounds one pass.
	Timeout time.Duration
}

// NewErrandDispatchHost returns a host that builds Dispatcher sessions.
func NewErrandDispatchHost(b *Builder, store *errand.Store, dir *errand.Directory) *ErrandDispatchHost {
	return &ErrandDispatchHost{builder: b, store: store, dir: dir, Timeout: 15 * time.Minute}
}

var _ errand.DispatchHost = (*ErrandDispatchHost)(nil)

// Dispatch runs one pass and waits for it to end.
func (h *ErrandDispatchHost) Dispatch(ctx context.Context, runID, prompt string) error {
	logDir := filepath.Join(h.builder.WorkDir, "logs", "errands", "dispatcher", runID)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return fmt.Errorf("dispatcher log dir: %w", err)
	}
	sess, err := h.builder.BuildErrandDispatcher(ctx, runID, logDir, tools.NewDispatchErrandsTool(h.store, h.dir, runID))
	if err != nil {
		return err
	}
	defer sess.DisposeGeneration(5 * time.Second)

	if h.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, h.Timeout)
		defer cancel()
	}
	ctx = telemetry.WithTelemetryMetadata(ctx, telemetry.Metadata{
		RequestID: runID,
		RunID:     runID,
		Origin:    telemetry.OriginErrand,
		OwnerID:   "errand-dispatcher",
	})
	events, err := sess.AskIsolated(ctx, prompt)
	if err != nil {
		return err
	}
	// The turn runs detached from ctx; a timeout or shutdown cancels it.
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.CancelCurrent("errand dispatcher stopped")
		case <-finished:
		}
	}()
	var turnErr error
	for ev := range events {
		if e, ok := ev.(agent.ErrorEvent); ok && e.Err != nil {
			turnErr = e.Err
		}
	}
	if turnErr == nil && ctx.Err() != nil {
		turnErr = ctx.Err()
	}
	return turnErr
}
