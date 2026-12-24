package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/runwatch"
)

const (
	// A harness reports less often than a model stream, and its tools have no
	// timeout SoloQueue could know, so both limits are wider than the native ones.
	harnessTurnIdle = 30 * time.Minute
	harnessToolIdle = 2 * time.Hour
)

var errHarnessToolInterrupted = errors.New("interrupted before the tool reported a result")

// SetHarness makes conversation turns (AskStreamWithHistory) run on engine
// instead of the native model loop. Delegated tasks (AskStream) stay native, so
// a delegation served by this agent never enters the user's conversation.
// It must be called before the agent accepts work.
func (a *Agent) SetHarness(engine harness.Engine) { a.harness = engine }

// ConversationHarness returns the harness that runs a's conversation turns, or
// nil for the native engine.
func (a *Agent) ConversationHarness() *harness.Ref { return engineRef(a.harness) }

// TaskHarness returns the harness that runs the tasks delegated to a, or nil.
func (a *Agent) TaskHarness() *harness.Ref { return engineRef(a.harnessTask) }

func engineRef(e harness.Engine) *harness.Ref {
	if e == nil {
		return nil
	}
	ref := e.Ref()
	return &ref
}

// runHarnessTurn is the harness counterpart of streamLoop. The context window
// is only the visible record here: it is written for history and the timeline,
// never compacted and never sent back as a whole.
func (a *Agent) runHarnessTurn(ctx context.Context, cw *ctxwin.ContextWindow, prompt string, out chan<- AgentEvent) {
	defer close(out)
	defer a.recoverAndEmit(ctx, out)

	inputs := 0
	// The session pushed the prompt before queueing this job. A continuation has
	// none: it only drains what was queued meanwhile.
	if last, ok := cw.MessageAt(cw.Len() - 1); prompt != "" || (ok && last.Role == ctxwin.RoleUser && len(last.Images) > 0) {
		inputs++
	}
	if ids := cw.DrainPending(); len(ids) > 0 {
		inputs++
		drained, _ := cw.MessageAt(cw.Len() - 1)
		var ok bool
		if ctx, ok = a.announcePendingInput(ctx, out, ids, drained); !ok {
			return
		}
	}
	turn, ok := harnessInput(cw.BuildPayload(), inputs)
	if !ok {
		a.emit(ctx, out, ErrorEvent{Err: errors.New("there is no message to send")})
		return
	}
	a.driveHarness(ctx, a.harness, cw, turn, out)
}

// runHarnessTask runs a delegated task: no history, and nothing is recorded.
func (a *Agent) runHarnessTask(ctx context.Context, prompt string, out chan<- AgentEvent) {
	defer close(out)
	defer a.recoverAndEmit(ctx, out)
	a.driveHarness(ctx, a.harnessTask, nil, harness.Turn{Input: harness.Input{Text: prompt}}, out)
}

// driveHarness runs turn on engine and reports it on out. cw is nil when the
// steps are not kept.
func (a *Agent) driveHarness(ctx context.Context, engine harness.Engine, cw *ctxwin.ContextWindow, turn harness.Turn, out chan<- AgentEvent) {
	turnCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r := &harnessRecorder{a: a, engine: engine.Name(), ctx: ctx, out: out, cw: cw, cancel: cancel, started: time.Now()}
	turnCtx = harness.WithCallClaim(turnCtx, r.claim)
	if parent := runwatch.HandleFromContext(ctx); parent != nil {
		var err error
		turnCtx, r.watch, err = parent.BeginLocalOperation(turnCtx, runwatch.KindTool, "harness:"+a.InstanceID, runwatch.Policy{OrphanIdle: harnessTurnIdle})
		if err != nil {
			a.emit(ctx, out, ErrorEvent{Err: err})
			return
		}
		defer r.watch.Complete()
	}

	a.logInfo(ctx, logger.CatLLM, "harness turn start", "agent_id", a.Def.ID, "harness", r.engine, "prompt_len", len(turn.Input.Text))
	res, err := engine.RunTurn(turnCtx, turn, r.handle)
	if err == nil && turnCtx.Err() != nil {
		err = context.Cause(turnCtx)
	}
	// Show the real window from this turn on. Only grow it: shrinking evicts
	// messages, and this window is just the visible record.
	if cw != nil {
		if _, current, _ := cw.TokenUsage(); res.ContextWindow > current {
			cw.Resize(res.ContextWindow, 0, 0)
		}
	}
	r.finish(err)
	a.logInfo(ctx, logger.CatLLM, "harness turn end", "agent_id", a.Def.ID, "harness", r.engine,
		"iters", r.iter+1, "duration_ms", time.Since(r.started).Milliseconds(), "failed", err != nil)
}

// harnessInput splits the visible conversation into the last inputs user
// messages, which are sent, and the history before them.
func harnessInput(payload []ctxwin.PayloadMessage, inputs int) (harness.Turn, bool) {
	split := len(payload)
	for i := len(payload) - 1; i >= 0 && inputs > 0; i-- {
		if payload[i].Role == string(ctxwin.RoleUser) {
			split = i
			inputs--
		}
	}
	var turn harness.Turn
	for _, p := range payload[:split] {
		if p.IsPersonaState || p.IsProjectInstructions || strings.TrimSpace(p.Content) == "" {
			continue
		}
		if user := p.Role == string(ctxwin.RoleUser); user || p.Role == string(ctxwin.RoleAssistant) {
			turn.History = append(turn.History, harness.HistoryMessage{User: user, Text: p.Content})
		}
	}
	var texts []string
	for _, m := range payloadToLLMMessages(payload[split:]) {
		if m.Role != string(ctxwin.RoleUser) {
			continue
		}
		texts = append(texts, m.Content)
		for _, img := range m.Images {
			turn.Input.Images = append(turn.Input.Images, harness.Image{Data: img.Data, MimeType: img.MimeType})
		}
	}
	turn.Input.Text = strings.Join(texts, "\n\n")
	return turn, strings.TrimSpace(turn.Input.Text) != "" || len(turn.Input.Images) > 0
}

// harnessRecorder turns harness events into agent events and persists each
// finished step the way the native loop persists an iteration.
type harnessRecorder struct {
	a      *Agent
	engine string
	ctx    context.Context
	out    chan<- AgentEvent
	cw     *ctxwin.ContextWindow // nil when the steps are not kept
	cancel context.CancelCauseFunc
	watch  *runwatch.Handle

	started time.Time

	mu     sync.Mutex // events arrive on the driver's goroutine
	closed bool
	iter   int
	step   harnessStep
}

type harnessStep struct {
	content, reasoning strings.Builder
	calls              []*harnessCall
	usage              llm.Usage
	firstToken         time.Time
	reported           bool // IterationDoneEvent sent
}

type harnessCall struct {
	call    llm.ToolCall
	started time.Time
	watch   *runwatch.Handle
	done    bool
	claimed bool // a SoloQueue tool serves this call
	result  string
}

func (s *harnessStep) empty() bool {
	return s.content.Len() == 0 && s.reasoning.Len() == 0 && len(s.calls) == 0
}

func (r *harnessRecorder) handle(ev harness.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.ctx.Err() != nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			r.closed = true
			r.cancel(fmt.Errorf("agent panic: %v", p))
		}
	}()
	if ev.Kind != harness.EventSession {
		r.watch.Pulse(runwatch.ProgressStructural, "harness")
	}
	s := &r.step
	switch ev.Kind {
	case harness.EventStep:
		if !s.empty() {
			r.persistStep(errHarnessToolInterrupted)
		}
		r.step = harnessStep{}
	case harness.EventText, harness.EventThinking:
		if ev.Text == "" {
			return
		}
		if s.firstToken.IsZero() {
			s.firstToken = time.Now()
		}
		if ev.Kind == harness.EventText {
			s.content.WriteString(ev.Text)
			r.a.emit(r.ctx, r.out, ContentDeltaEvent{Iter: r.iter, Delta: ev.Text})
			return
		}
		s.reasoning.WriteString(ev.Text)
		r.a.emit(r.ctx, r.out, ReasoningDeltaEvent{Iter: r.iter, Delta: ev.Text})
	case harness.EventToolStart:
		c := &harnessCall{started: time.Now(), call: llm.ToolCall{ID: ev.CallID, Type: "function",
			Function: llm.FunctionCall{Name: ev.Name, Arguments: ev.Args}}}
		if r.watch != nil {
			// While a tool runs, the turn itself is not expected to report.
			c.watch, _ = r.watch.BeginOperation(runwatch.KindTool, "harness-tool:"+r.a.InstanceID+":"+ev.CallID, runwatch.Policy{OrphanIdle: harnessToolIdle})
		}
		s.calls = append(s.calls, c)
		r.a.setWorkTool(ev.Name, ev.Args)
		r.a.emit(r.ctx, r.out, ToolExecStartEvent{Iter: r.iter, CallID: ev.CallID, Name: ev.Name, Args: ev.Args})
	case harness.EventToolEnd:
		for _, c := range s.calls {
			if c.call.ID == ev.CallID && !c.done {
				var err error
				result := ev.Text
				if ev.Failed {
					err = errors.New(ev.Text)
					result = "error: " + ev.Text
				}
				r.endCall(c, result, err)
			}
		}
	case harness.EventUsage:
		s.usage = llm.Usage{
			PromptTokens: ev.Usage.InputTokens, CompletionTokens: ev.Usage.OutputTokens,
			TotalTokens: ev.Usage.InputTokens + ev.Usage.OutputTokens,
		}
		if !ev.Usage.CacheUnknown {
			s.usage.CacheDetailsReported = true
			s.usage.PromptCacheHitTokens = ev.Usage.CachedTokens
			s.usage.PromptCacheMissTokens = ev.Usage.InputTokens - ev.Usage.CachedTokens
		}
		r.reportStep()
	}
}

// claimWait bounds the wait for a harness to report a call it already made.
const claimWait = 2 * time.Second

// claim finds the reported call of tool name that a tool is about to serve. Of
// several unserved ones it prefers the one with the same arguments.
func (r *harnessRecorder) claim(ctx context.Context, name, args string) string {
	for deadline := time.Now().Add(claimWait); ; {
		last := time.Now().After(deadline)
		if id := r.tryClaim(name, args, last); id != "" || last {
			return id
		}
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (r *harnessRecorder) tryClaim(name, args string, any bool) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var found *harnessCall
	for _, c := range r.step.calls {
		if c.claimed || c.done || c.call.Function.Name != name {
			continue
		}
		if sameJSON(c.call.Function.Arguments, args) {
			found = c
			break
		}
		if any && found == nil {
			found = c
		}
	}
	if found == nil {
		return ""
	}
	found.claimed = true
	return found.call.ID
}

func sameJSON(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

func (r *harnessRecorder) endCall(c *harnessCall, result string, err error) {
	c.done, c.result = true, result
	c.watch.Complete()
	r.a.clearWorkTool()
	r.a.emit(r.ctx, r.out, ToolExecDoneEvent{Iter: r.iter, CallID: c.call.ID, Name: c.call.Function.Name,
		Result: result, Err: err, Duration: time.Since(c.started)})
}

// reportStep closes the model part of the current step and books its usage.
func (r *harnessRecorder) reportStep() {
	s := &r.step
	if s.reported {
		return
	}
	s.reported = true
	finish := llm.FinishStop
	if len(s.calls) > 0 {
		finish = llm.FinishToolCalls
	}
	ev := IterationDoneEvent{Iter: r.iter, FinishReason: finish, Usage: s.usage}
	// GenMs stays unset: a CLI passes its output on in bursts, so a speed
	// computed from here would be fiction.
	if r.iter == 0 && !s.firstToken.IsZero() {
		ev.TTFTMs = s.firstToken.Sub(r.started).Milliseconds()
	}
	r.a.emit(r.ctx, r.out, ev)
	if s.usage.PromptTokens == 0 {
		return
	}
	if r.cw != nil {
		r.cw.Calibrate(s.usage.PromptTokens)
	}
	// No usage type: these are not calls SoloQueue made, so they count as
	// tokens but describe neither its prefix cache nor its prices.
	if book := telemetryctx.FromContext(r.ctx).OnUsage; book != nil {
		book(telemetryctx.Usage{InputTokens: s.usage.PromptTokens, OutputTokens: s.usage.CompletionTokens,
			TotalTokens: s.usage.TotalTokens, CacheHitTokens: s.usage.PromptCacheHitTokens,
			CacheMissTokens: s.usage.PromptCacheMissTokens, CacheDetailsReported: true})
	}
}

// persistStep writes the finished step to the conversation and opens the next
// iteration. A call without a result is closed with missing.
func (r *harnessRecorder) persistStep(missing error) {
	r.reportStep()
	s := &r.step
	calls := make([]llm.ToolCall, len(s.calls))
	for i, c := range s.calls {
		if !c.done {
			r.endCall(c, "error: "+missing.Error(), missing)
		}
		calls[i] = c.call
	}
	if r.cw != nil {
		r.push(calls)
	}
	r.iter++
	r.a.setWorkIter(r.iter)
	r.step = harnessStep{}
}

func (r *harnessRecorder) push(calls []llm.ToolCall) {
	s := &r.step
	opts := append(requestPushOptions(r.ctx), ctxwin.WithReasoningContent(s.reasoning.String()), ctxwin.WithIter(r.iter))
	if len(calls) > 0 {
		opts = append(opts, ctxwin.WithToolCalls(calls))
	}
	r.cw.Push(ctxwin.RoleAssistant, s.content.String(), opts...)
	for _, c := range s.calls {
		r.cw.Push(ctxwin.RoleTool, c.result, append(requestPushOptions(r.ctx),
			ctxwin.WithToolCallID(c.call.ID), ctxwin.WithToolName(c.call.Function.Name), ctxwin.WithEphemeral(true))...)
	}
}

// finish ends the turn with exactly one Done or Error event.
func (r *harnessRecorder) finish(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	s := &r.step
	if r.ctx.Err() != nil {
		// The session owns the history of a cancelled request.
		for _, c := range s.calls {
			if !c.done {
				r.endCall(c, "error: "+errHarnessToolInterrupted.Error(), errHarnessToolInterrupted)
			}
		}
		r.a.emit(r.ctx, r.out, ErrorEvent{Err: context.Cause(r.ctx)})
		return
	}
	// The session persists the final answer, and the text of a failed turn. A
	// step with tool calls is persisted here, also when an error cut it off.
	if len(s.calls) > 0 {
		r.persistStep(errHarnessToolInterrupted)
	} else if !s.empty() {
		r.reportStep()
	}
	if err != nil {
		r.a.logError(r.ctx, logger.CatLLM, "harness turn failed", err, "harness", r.engine, "iter", r.iter)
		r.a.RecordError(err)
		r.a.emit(r.ctx, r.out, ErrorEvent{Err: err})
		return
	}
	r.a.emit(r.ctx, r.out, DoneEvent{Content: r.step.content.String(), ReasoningContent: r.step.reasoning.String()})
}
