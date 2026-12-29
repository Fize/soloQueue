package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/runwatch"
)

// ─── Context Keys for Tool Execution ───────────────────────────────────────
//
// Note: toolEventChannelCtxKey is defined in the tools package and is injected
// via tools.WithToolEventChannel.

// streamAccumulator holds state accumulated during a single streaming iteration.
type streamAccumulator struct {
	content   strings.Builder
	reasoning strings.Builder
	tcSlots   map[int]*llm.ToolCall // by ToolCallDelta.Index
	finish    llm.FinishReason
	usage     llm.Usage
	// firstToken is when the first semantic delta arrived; zero if none did.
	firstToken time.Time
	// ttftMs/genMs come from the telemetry wrapper when present so the chat
	// bubble and the trace report the same measurement.
	ttftMs, genMs int64
}

func requestPushOptions(ctx context.Context) []ctxwin.PushOption {
	requestID := telemetryctx.FromContext(ctx).RequestID
	if requestID == "" {
		return nil
	}
	return []ctxwin.PushOption{ctxwin.WithRequestID(requestID)}
}

// processStreamEvents reads LLM events and accumulates response into acc.
func (a *Agent) processStreamEvents(
	ctx context.Context,
	iter int,
	evCh <-chan llm.Event,
	out chan<- AgentEvent,
	start time.Time,
	acc *streamAccumulator,
) error {
	streamDone := false
	for !streamDone {
		select {
		case <-ctx.Done():
			cause := context.Cause(ctx)
			a.emit(ctx, out, ErrorEvent{Err: cause})
			return cause
		case ev, ok := <-evCh:
			if !ok {
				// channel close but no Done/Error — abnormal end, report as error
				// Stream interrupted unexpectedly without EventDone or EventError.
				err := fmt.Errorf("agent: llm stream ended unexpectedly without done event")
				durMs := time.Since(start).Milliseconds()
				a.logError(ctx, logger.CatLLM, "llm chat failed", err,
					"iter", iter,
					"duration_ms", durMs,
				)
				a.emit(ctx, out, ErrorEvent{Err: err})
				a.RecordError(err)
				return err
			}
			switch ev.Type {
			case llm.EventDelta:
				if isSemanticModelEvent(ev) {
					runwatch.Pulse(ctx, runwatch.ProgressSemantic, "streaming")
					if acc.firstToken.IsZero() {
						acc.firstToken = time.Now()
					}
				}
				// Preserve reasoning before content in the event stream.
				if ev.ReasoningContentDelta != "" {
					acc.reasoning.WriteString(ev.ReasoningContentDelta)
					if !a.emit(ctx, out, ReasoningDeltaEvent{
						Iter: iter, Delta: ev.ReasoningContentDelta,
					}) {
						return ctx.Err()
					}
				}
				if ev.ContentDelta != "" {
					acc.content.WriteString(ev.ContentDelta)
					if !a.emit(ctx, out, ContentDeltaEvent{
						Iter: iter, Delta: ev.ContentDelta,
					}) {
						return ctx.Err()
					}
				}
				if ev.ToolCallDelta != nil {
					d := ev.ToolCallDelta
					accumulateToolCall(acc.tcSlots, d)
					if !a.emit(ctx, out, ToolCallDeltaEvent{
						Iter:      iter,
						CallID:    d.ID,
						Name:      d.Name,
						ArgsDelta: d.Arguments,
					}) {
						return ctx.Err()
					}
				}
			case llm.EventDone:
				runwatch.Pulse(ctx, runwatch.ProgressStructural, "model_done")
				acc.finish = ev.FinishReason
				if ev.Usage != nil {
					acc.usage = *ev.Usage
				}
				acc.ttftMs, acc.genMs = ev.TTFTMs, ev.GenMs
				streamDone = true
			case llm.EventError:
				durMs := time.Since(start).Milliseconds()
				a.logError(ctx, logger.CatLLM, "llm chat failed", ev.Err,
					"iter", iter,
					"duration_ms", durMs,
				)
				a.emit(ctx, out, ErrorEvent{Err: ev.Err})
				a.RecordError(ev.Err)
				return ev.Err
			}
		}
	}
	return nil
}

func isSemanticModelEvent(ev llm.Event) bool {
	return ev.Type == llm.EventDelta &&
		(ev.ContentDelta != "" || ev.ReasoningContentDelta != "" || ev.ToolCallDelta != nil)
}

func beginModelWatch(ctx context.Context, agentID string, iter int) (context.Context, *runwatch.Handle, error) {
	parent := runwatch.HandleFromContext(ctx)
	if parent == nil {
		return ctx, nil, nil
	}
	id := fmt.Sprintf("model:%s:%d", agentID, iter)
	handle, err := parent.BeginOperation(runwatch.KindModel, id, runwatch.Policy{})
	if err != nil {
		return nil, nil, err
	}
	return runwatch.ContextWithHandle(ctx, handle), handle, nil
}

// streamStrategy abstracts variant behavior across streaming functions.
type streamStrategy interface {
	// buildMessages returns the LLM messages for this iteration.
	// Returns an error for overflow or other pre-flight failures.
	buildMessages(ctx context.Context, a *Agent, iter int) ([]LLMMessage, []string, error)

	// execTools runs all tool calls and returns per-call results plus the async
	// turn created by this exact batch, if any.
	execTools(a *Agent, ctx context.Context, iter int, calls []llm.ToolCall, out chan<- AgentEvent) toolExecutionResult

	// postIteration handles post-LLM-response processing: calibration,
	// context window push, async delegation check, tool result storage.
	// Returns true if the loop should yield (async delegation started).
	postIteration(a *Agent, ctx context.Context, iter int, acc *streamAccumulator, calls []llm.ToolCall, execution toolExecutionResult, out chan<- AgentEvent) (yield bool)

	// promptLen returns the original prompt length for logging.
	promptLen() int
}

// recoverAndEmit catches panics, emits ErrorEvent, and re-panics for outer recovery.
func (a *Agent) recoverAndEmit(ctx context.Context, out chan<- AgentEvent) {
	if r := recover(); r != nil {
		a.emit(ctx, out, ErrorEvent{
			Err: fmt.Errorf("agent panic: %v", r),
		})
		panic(r) // propagate to run goroutine's outer recover
	}
}

// startRelayGoroutine forwards child errors while a tool call is active.
func (a *Agent) startRelayGoroutine(ctx context.Context, relayCh <-chan iface.AgentEvent, out chan<- AgentEvent) <-chan struct{} {
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		defer func() {
			if r := recover(); r != nil {
				a.RecordError(fmt.Errorf("relay goroutine panic: %v", r))
				if a.Log != nil {
					a.Log.ErrorContext(ctx, logger.CatTool, "relay goroutine panic recovered",
						"panic", fmt.Sprintf("%v", r))
				}
				for range relayCh {
				}
			}
		}()
		for ev := range relayCh {
			if ctx.Err() != nil {
				continue
			}
			if ee, isError := ev.(ErrorEvent); isError {
				a.emit(ctx, out, ee)
			}
		}
	}()
	return relayDone
}

// announcePendingInput marks the point where queued user input joined the turn
// and moves the turn to the request of the latest queued message. It reports
// false when the event could not be delivered.
func (a *Agent) announcePendingInput(ctx context.Context, out chan<- AgentEvent, requestIDs []string, input ctxwin.Message) (context.Context, bool) {
	metadata := telemetryctx.FromContext(ctx)
	boundary := PendingInputStartedEvent{
		RequestID:         requestIDs[len(requestIDs)-1],
		PreviousRequestID: metadata.RequestID,
		RequestIDs:        requestIDs,
		Prompt:            input.Content,
		ReceivedAt:        input.Timestamp,
	}
	if parts := input.TemporalParts; len(parts) > 0 && !parts[0].Timestamp.IsZero() {
		boundary.ReceivedAt = parts[0].Timestamp
	}
	metadata.RequestID = boundary.RequestID
	metadata.RequestIDs = append([]string(nil), requestIDs...)
	ctx = telemetryctx.WithMetadata(ctx, metadata)
	return ctx, a.emit(ctx, out, boundary)
}

// streamLoop is the unified LLM tool-use loop.
// Caller MUST either consume out until close or cancel ctx before abandoning.
func (a *Agent) streamLoop(ctx context.Context, out chan<- AgentEvent, strat streamStrategy, startIter int) (yielded bool) {
	// Only close out when the stream finishes normally (yielded == false).
	// When async delegation starts, streamLoop yields (returns true) and out
	// must stay open so resumeTurn can continue writing events and launch the
	// next streamLoop call which will close out on its final exit.
	defer func() {
		if !yielded {
			if !a.abandonAsyncTurnForOutput(out) {
				close(out)
			}
		}
	}()
	defer a.recoverAndEmit(ctx, out)

	if a.LLM == nil {
		a.emit(ctx, out, ErrorEvent{
			Err: fmt.Errorf("agent %q: llm client is nil", a.Def.ID),
		})
		return
	}

	// Cron owns its bounded retry budget, including the fourth actual attempt.
	// Interactive turns retain the cross-turn circuit breaker.
	if !iface.IsCronExecution(ctx) && a.CircuitBreakerOpen() {
		cf := a.ConsecutiveFailures()
		a.logError(ctx, logger.CatLLM, "circuit breaker open — too many consecutive failures",
			ErrCircuitBreakerOpen,
			"consecutive_failures", int(cf),
		)
		a.emit(ctx, out, ErrorEvent{Err: ErrCircuitBreakerOpen})
		return false
	}
	specs := a.ToolSpecs()

	maxIter := a.Def.MaxIterations
	if maxIter <= 0 {
		maxIter = DefaultMaxIterations
	}

	a.logInfo(ctx, logger.CatLLM, "agent turn start",
		"agent_id", a.Def.ID,
		"max_iter", maxIter,
		"start_iter", startIter,
	)

	for iter := startIter; iter < maxIter; iter++ {
		if err := ctx.Err(); err != nil {
			a.emit(ctx, out, ErrorEvent{Err: context.Cause(ctx)})
			return
		}

		a.setWorkIter(iter)

		msgs, pendingRequestIDs, err := strat.buildMessages(ctx, a, iter)
		if len(pendingRequestIDs) > 0 {
			var input ctxwin.Message
			if history, ok := strat.(*historyStrategy); ok {
				input = history.pendingInput
			}
			var ok bool
			if ctx, ok = a.announcePendingInput(ctx, out, pendingRequestIDs, input); !ok {
				return
			}
		}
		if err != nil {
			a.logError(ctx, logger.CatLLM, "build messages failed", err,
				"iter", iter,
			)
			a.IncrementConsecutiveFailures()
			a.emit(ctx, out, ErrorEvent{Err: err})
			return
		}
		req := LLMRequest{
			ProviderID:      a.Def.ProviderID,
			Model:           a.Def.ModelID,
			Temperature:     a.Def.Temperature,
			MaxTokens:       a.Def.MaxTokens,
			Messages:        msgs,
			Tools:           specs,
			ReasoningEffort: a.Def.ReasoningEffort,
			ThinkingEnabled: a.Def.ThinkingEnabled,
			ThinkingType:    a.Def.ThinkingType,
			Vision:          a.Def.Vision,
			IncludeUsage:    true,
		}

		// The request context is the routing authority. The Agent-global value
		// remains a compatibility fallback for direct callers and observability.
		override := modelOverrideForContext(ctx, a)
		if override != nil {
			if override.ModelID != "" {
				req.Model = override.ModelID
			}
			if override.ProviderID != "" {
				req.ProviderID = override.ProviderID
			}
			req.ThinkingEnabled = override.ThinkingEnabled
			req.ReasoningEffort = override.ReasoningEffort
			req.ThinkingType = override.ThinkingType
			req.Vision = override.Vision
		}

		a.logInfo(ctx, logger.CatLLM, "llm chat start",
			"iter", iter,
			"model", req.Model,
			"prompt_len", strat.promptLen(),
			"messages", len(msgs),
			"tools", len(specs),
		)

		start := time.Now()
		modelCtx, modelWatch, watchErr := beginModelWatch(ctx, a.InstanceID, iter)
		if watchErr != nil {
			a.emit(ctx, out, ErrorEvent{Err: watchErr})
			return
		}
		modelCtx = telemetryctx.WithMetadata(modelCtx, telemetryctx.Metadata{AgentID: a.InstanceID})
		evCh, err := a.LLM.ChatStream(modelCtx, req)
		if err != nil {
			if modelWatch != nil {
				modelWatch.Complete()
			}
			durMs := time.Since(start).Milliseconds()
			a.logError(ctx, logger.CatLLM, "llm chat failed", err,
				"iter", iter,
				"duration_ms", durMs,
			)
			// Auto-recover from context overflow: compact/truncate and retry once
			if strings.Contains(err.Error(), "maximum context length") && iter < maxIter-1 {
				a.logInfo(ctx, logger.CatLLM, "llm chat overflow, compacting and retrying")
				switch s := strat.(type) {
				case *historyStrategy:
					compressed, cerr := s.cw.CompactAndReplace(ctx)
					if cerr == nil && strings.TrimSpace(compressed) != "" {
						continue
					}
					if cerr == nil {
						cerr = fmt.Errorf("context compression returned an empty summary")
					}
					a.logError(ctx, logger.CatLLM, "compact on overflow retry failed", cerr)
				case *simpleStrategy:
					s.truncateLargeResults()
					continue
				}
			}
			a.RecordError(err)
			a.IncrementConsecutiveFailures()
			a.emit(ctx, out, ErrorEvent{Err: err})
			return
		}

		acc := &streamAccumulator{
			tcSlots: make(map[int]*llm.ToolCall),
		}
		if err := a.processStreamEvents(modelCtx, iter, evCh, out, start, acc); err != nil {
			if modelWatch != nil {
				modelWatch.Complete()
			}
			return
		}
		if modelWatch != nil {
			modelWatch.Complete()
		}

		durMs := time.Since(start).Milliseconds()
		toolCalls := sortedToolCalls(acc.tcSlots)

		a.logInfo(ctx, logger.CatLLM, "llm chat done",
			"iter", iter,
			"response_len", acc.content.Len(),
			"reasoning_len", acc.reasoning.Len(),
			"tool_calls", len(toolCalls),
			"finish_reason", string(acc.finish),
			"prompt_tokens", acc.usage.PromptTokens,
			"completion_tokens", acc.usage.CompletionTokens,
			"total_tokens", acc.usage.TotalTokens,
			"duration_ms", durMs,
		)

		ttftMs, genMs := acc.ttftMs, acc.genMs
		if ttftMs == 0 && genMs == 0 && !acc.firstToken.IsZero() {
			ttftMs = acc.firstToken.Sub(start).Milliseconds()
			genMs = time.Since(acc.firstToken).Milliseconds()
		}
		if !a.emit(ctx, out, IterationDoneEvent{
			Iter:         iter,
			FinishReason: acc.finish,
			Usage:        acc.usage,
			TTFTMs:       ttftMs,
			GenMs:        genMs,
		}) {
			return
		}

		// Guard: if finish_reason is "length", the output was truncated.
		// Any partially-accumulated tool_calls are incomplete (JSON will be
		// malformed), so discard them and treat as a content-only response
		// with an error hint for the LLM to retry with shorter output.
		if acc.finish == llm.FinishLength && len(toolCalls) > 0 {
			a.logError(ctx, logger.CatLLM, "tool_calls truncated due to max_tokens",
				fmt.Errorf("finish_reason=length with %d partial tool_calls; discarding", len(toolCalls)),
				"iter", iter,
				"completion_tokens", acc.usage.CompletionTokens,
			)
			// Replace truncated tool_calls with an error message so the LLM
			// knows it hit the limit and should produce shorter output.
			toolCalls = nil
			// CRITICAL: also clear acc.tcSlots to prevent incomplete tool_calls
			// from leaking into the next iteration (e.g., via postIteration).
			acc.tcSlots = make(map[int]*llm.ToolCall)
			if acc.content.Len() == 0 {
				acc.content.WriteString("[error] Output truncated (max_tokens reached). " +
					"Your tool_call arguments were incomplete. " +
					"Please retry with shorter content or split into multiple writes.")
			}
			// Emit ErrorEvent so consumers (cron scheduler, UI) know the
			// turn ended abnormally and can retry. Without this, downstream
			// treats the error-in-content DoneEvent as success.
			truncErr := fmt.Errorf("output truncated (max_tokens reached): tool_call arguments incomplete")
			a.logError(ctx, logger.CatLLM, "emitting ErrorEvent for truncated tool_calls", truncErr)
			a.emit(ctx, out, ErrorEvent{Err: truncErr})
			return false
		}

		// Exit: LLM produced no tool calls → return final content
		if len(toolCalls) == 0 {
			a.logInfo(ctx, logger.CatLLM, "agent turn done",
				"total_iters", iter+1,
				"content_len", acc.content.Len(),
				"reasoning_len", acc.reasoning.Len(),
			)

			a.ResetConsecutiveFailures()
			ok := a.emit(ctx, out, DoneEvent{
				Content:          acc.content.String(),
				ReasoningContent: acc.reasoning.String(),
			})
			a.logInfo(ctx, logger.CatLLM, "done event emitted",
				"ok", ok,
				"content_len", acc.content.Len(),
			)
			return
		}

		execution := strat.execTools(a, ctx, iter, toolCalls, out)
		// A tool may ignore cancellation and return late. Do not let that stale
		// generation cross the next conversation/timeline mutation boundary.
		if err := ctx.Err(); err != nil {
			a.emit(ctx, out, ErrorEvent{Err: context.Cause(ctx)})
			return false
		}
		if strat.postIteration(a, ctx, iter, acc, toolCalls, execution, out) {
			return true // async delegation started, loop yields — out stays open
		}

		// TurnTerminator: a tool signaled that this turn
		// is complete. Emit DoneEvent and exit the tool loop.
		if a.turnTerminated.Load() {
			a.turnTerminated.Store(false)
			ok := a.emit(ctx, out, DoneEvent{
				Content:          acc.content.String(),
				ReasoningContent: acc.reasoning.String(),
			})
			_ = ok
			return false
		}
	}

	// Max iterations exceeded
	a.logInfo(ctx, logger.CatLLM, "agent turn done (max iterations)",
		"total_iters", maxIter,
	)
	a.logError(ctx, logger.CatLLM, "max tool iterations exceeded", ErrMaxIterations,
		"max_iter", maxIter,
	)
	a.IncrementConsecutiveFailures()
	a.RecordError(ErrMaxIterations)
	a.emit(ctx, out, ErrorEvent{Err: ErrMaxIterations})
	return false
}

// --- simpleStrategy: in-memory message accumulation (runOnceStream) ---

const (
	simpleBufferTokens = 4000 // reserve for system prompt + overhead
	simpleTruncRatio   = 0.05 // keep 5% head + 5% tail when truncating
)

type simpleStrategy struct {
	systemPrompt string
	prompt       string
	msgs         []LLMMessage // accumulated across iterations
	maxTokens    int          // context window budget
	tok          *ctxwin.Tokenizer
	totalTokens  int // running BPE token count across all messages
}

// msgTokens counts BPE tokens in a single message.
func msgTokens(tok *ctxwin.Tokenizer, msg LLMMessage) int {
	n := tok.Count(msg.Content)
	n += tok.Count(msg.ReasoningContent)
	for _, tc := range msg.ToolCalls {
		n += tok.Count(tc.Function.Name)
		n += tok.Count(tc.Function.Arguments)
	}
	return n
}

func (s *simpleStrategy) buildMessages(_ context.Context, a *Agent, iter int) ([]LLMMessage, []string, error) {
	if iter == 0 {
		s.msgs = buildMessages(s.systemPrompt, s.prompt)
		if a.Def.ProjectInstructions != "" {
			// Each history-free Ask starts a new conversation, including worker tasks.
			task := s.msgs[len(s.msgs)-1]
			s.msgs = append(s.msgs[:len(s.msgs)-1], LLMMessage{Role: "user", Content: a.Def.ProjectInstructions}, task)
		}
		s.totalTokens = 0
		for _, msg := range s.msgs {
			s.totalTokens += msgTokens(s.tok, msg)
		}
	}
	if s.totalTokens > s.maxTokens-simpleBufferTokens {
		s.truncateLargeResults()
	}
	return s.msgs, nil, nil
}

func (s *simpleStrategy) execTools(a *Agent, ctx context.Context, iter int, calls []llm.ToolCall, out chan<- AgentEvent) toolExecutionResult {
	return toolExecutionResult{results: a.execTools(ctx, iter, calls, out)}
}

func (s *simpleStrategy) postIteration(a *Agent, ctx context.Context, iter int, acc *streamAccumulator, calls []llm.ToolCall, execution toolExecutionResult, out chan<- AgentEvent) bool {
	asstMsg := LLMMessage{
		Role:             "assistant",
		Content:          acc.content.String(),
		ReasoningContent: acc.reasoning.String(),
		ToolCalls:        calls,
	}
	s.msgs = append(s.msgs, asstMsg)
	s.totalTokens += msgTokens(s.tok, asstMsg)

	results := execution.results
	for i, tc := range calls {
		if i >= len(results) {
			continue
		}
		toolMsg := LLMMessage{
			Role:       "tool",
			ToolCallID: tc.ID,
			Name:       tc.Function.Name,
			Content:    results[i],
		}
		s.msgs = append(s.msgs, toolMsg)
		s.totalTokens += msgTokens(s.tok, toolMsg)
	}

	if s.totalTokens > s.maxTokens-simpleBufferTokens {
		s.truncateLargeResults()
	}
	return false
}

// truncateLargeResults reduces oversized tool-result messages to stay within
// the token budget. Iterates from largest tool result downward, applying
// head+tail character truncation (keep simpleTruncRatio at each end).
// This is the simpleStrategy counterpart of ContextWindow compaction.
func (s *simpleStrategy) truncateLargeResults() {
	target := s.maxTokens - simpleBufferTokens
	if target <= 0 {
		target = s.maxTokens / 2
	}

	// Repeatedly truncate the largest remaining tool-result until under budget
	for s.totalTokens > target {
		largestIdx := -1
		largestTokens := 0
		for i := len(s.msgs) - 1; i >= 0; i-- {
			if s.msgs[i].Role != "tool" {
				continue
			}
			t := msgTokens(s.tok, s.msgs[i])
			if t > largestTokens {
				largestTokens = t
				largestIdx = i
			}
		}
		if largestIdx < 0 || largestTokens < 100 {
			break
		}

		original := s.msgs[largestIdx].Content
		s.msgs[largestIdx].Content = truncateHeadTail(original, simpleTruncRatio, simpleTruncRatio)
		delta := largestTokens - msgTokens(s.tok, s.msgs[largestIdx])
		if delta <= 0 {
			// Truncation didn't help — clear the content to make progress
			s.msgs[largestIdx].Content = "[content truncated due to context limit]"
			delta = largestTokens - msgTokens(s.tok, s.msgs[largestIdx])
			if delta <= 0 {
				break
			}
		}
		s.totalTokens -= delta
	}
}

// truncateHeadTail keeps headRatio at the start and tailRatio at the end,
// replacing the middle with an omission marker.
func truncateHeadTail(s string, headRatio, tailRatio float64) string {
	runes := []rune(s)
	n := len(runes)
	headLen := int(float64(n) * headRatio)
	tailLen := int(float64(n) * tailRatio)
	if headLen+tailLen >= n || (headLen == 0 && tailLen == 0) {
		return s
	}
	head := string(runes[:headLen])
	tail := string(runes[n-tailLen:])
	omitted := n - headLen - tailLen
	return head + fmt.Sprintf("\n[...omitted %d characters...]\n", omitted) + tail
}

func (s *simpleStrategy) promptLen() int { return len(s.prompt) }

// --- historyStrategy: ContextWindow-based (runOnceStreamWithHistory) ---

type historyStrategy struct {
	cw           *ctxwin.ContextWindow
	prompt       string
	pendingInput ctxwin.Message
}

func (s *historyStrategy) buildMessages(ctx context.Context, a *Agent, iter int) ([]LLMMessage, []string, error) {
	// Drain pending user messages from the session queue before building
	// the LLM payload. This injects queued messages at the next natural
	// break point in the tool loop.
	pendingRequestIDs := s.cw.DrainPending()
	if len(pendingRequestIDs) > 0 {
		// Capture the injected user turn before overflow compaction can replace
		// it, so channel observers can display the same input at this boundary.
		s.pendingInput, _ = s.cw.MessageAt(s.cw.Len() - 1)
	}

	// Overflow hard-limit check: prevent API 400
	if s.cw.Overflow() {
		// Attempt synchronous compaction as a last resort before failing.
		// This is a safety net when the async compactor hasn't finished yet.
		_, err := s.cw.CompactAndReplace(ctx)
		if err != nil {
			a.logError(ctx, logger.CatLLM, "compact on overflow failed", err)
		}
		// If CompactAndReplace was skipped (no compactor, or only system prompt),
		// or if it still overflows, return the overflow error.
		if s.cw.Overflow() {
			current, max, _ := s.cw.TokenUsage()
			return nil, pendingRequestIDs, fmt.Errorf("context overflow: current %d tokens exceed effective limit %d, please start a new session", current, max)
		}
	}
	payload := s.cw.BuildPayload()
	if tracker := jobTrackerFromContext(ctx); tracker != nil && tracker.systemPrompt != nil && len(payload) > 0 && payload[0].Role == string(ctxwin.RoleSystem) {
		payload[0].Content = *tracker.systemPrompt
	}
	return payloadToLLMMessages(payload), pendingRequestIDs, nil
}

func (s *historyStrategy) execTools(a *Agent, ctx context.Context, iter int, calls []llm.ToolCall, out chan<- AgentEvent) toolExecutionResult {
	return a.execToolsWithAsyncState(ctx, iter, calls, out, s.cw)
}

func (s *historyStrategy) postIteration(a *Agent, ctx context.Context, iter int, acc *streamAccumulator, calls []llm.ToolCall, execution toolExecutionResult, out chan<- AgentEvent) bool {
	results := execution.results
	// Strict ordering: calibrate first (align to API exact value), then push
	if acc.usage.PromptTokens > 0 {
		s.cw.Calibrate(acc.usage.PromptTokens)
	}

	// Push assistant(tool_calls) to ContextWindow
	assistantOpts := requestPushOptions(ctx)
	assistantOpts = append(assistantOpts,
		ctxwin.WithReasoningContent(acc.reasoning.String()),
		ctxwin.WithToolCalls(calls),
		ctxwin.WithIter(iter),
	)
	s.cw.Push(ctxwin.RoleAssistant, acc.content.String(), assistantOpts...)

	// Check only the async state returned by this exact tool batch. Looking up
	// by iter is incorrect because every concurrent request starts at iter=0.
	if turn := execution.async; turn != nil {
		// Async path:
		// - assistant(tool_calls) already pushed to cw
		// - Push immediate tool results for delegated calls to complete the pair.
		//   This prevents user messages from interleaving between assistant(tool_calls)
		//   and tool(result), which would violate LLM API message ordering.
		// - out NOT closed (streamLoop returns yielded=true, resumeTurn → streamLoop will close on final exit)
		// - emit DelegationStartedEvent
		numTasks := int(turn.pending.Load())

		// Push immediate tool results for ALL tools (sync results + delegated calls)
		for i, tc := range calls {
			results[i] = dedupeSkillResult(s.cw, tc, results[i])
			toolOpts := requestPushOptions(ctx)
			toolOpts = append(toolOpts,
				ctxwin.WithToolCallID(tc.ID),
				ctxwin.WithToolName(tc.Function.Name),
				ctxwin.WithEphemeral(true),
			)
			s.cw.Push(ctxwin.RoleTool, results[i], toolOpts...)
		}

		a.logInfo(ctx, logger.CatLLM, "async delegation started",
			"iter", iter,
			"num_tasks", numTasks,
		)
		a.emit(ctx, out, DelegationStartedEvent{
			Iter:     iter,
			NumTasks: numTasks,
		})
		return true // yield — release run goroutine for new messages
	}

	// Sync path: push tool results to ContextWindow
	for i, tc := range calls {
		results[i] = dedupeSkillResult(s.cw, tc, results[i])
		toolOpts := requestPushOptions(ctx)
		toolOpts = append(toolOpts,
			ctxwin.WithToolCallID(tc.ID),
			ctxwin.WithToolName(tc.Function.Name),
			ctxwin.WithEphemeral(true),
		)
		s.cw.Push(ctxwin.RoleTool, results[i], toolOpts...)
	}
	return false
}

func (s *historyStrategy) promptLen() int { return len(s.prompt) }

// --- Public entry points (thin wrappers) ---

// runOnceStream is the execution body of AskStream (runs in the agent
// goroutine). Uses in-memory message accumulation without ContextWindow.
func (a *Agent) runOnceStream(ctx context.Context, prompt string, out chan<- AgentEvent) {
	a.setWorkStart(prompt)
	defer a.clearWork()

	// Scheduled runs stay on the native engine throughout.
	if a.harnessTask != nil && !iface.IsCronExecution(ctx) {
		a.runHarnessTask(ctx, prompt, out)
		return
	}
	a.streamLoop(ctx, out, a.newSimpleStrategy(ctx, prompt), 0)
}

func (a *Agent) newSimpleStrategy(ctx context.Context, prompt string) *simpleStrategy {
	maxTokens := a.Def.ContextWindow
	if override := modelOverrideForContext(ctx, a); override != nil && override.ContextWindow > 0 {
		maxTokens = override.ContextWindow
	}
	if maxTokens <= 0 {
		maxTokens = DefaultContextWindow
	}
	return &simpleStrategy{
		systemPrompt: a.systemPrompt(),
		prompt:       prompt,
		maxTokens:    maxTokens,
		tok:          ctxwin.NewTokenizer(),
	}
}

// runOnceStreamWithHistory is the execution body of AskStreamWithHistory.
// Uses ContextWindow for full conversation history, calibration, and
// async delegation support.
//
// Returns true if the stream loop yielded (async delegation started);
// the caller must keep the context alive until resumeTurn completes.
func (a *Agent) runOnceStreamWithHistory(ctx context.Context, cw *ctxwin.ContextWindow, prompt string, out chan<- AgentEvent) bool {
	cw.BindLifecycleContext(a.ctx)
	if updated, ok := cw.ApplyQueuedPrimarySystem(); ok {
		a.SetSystemPrompt(updated)
	}
	tracker := jobTrackerFromContext(ctx)
	if tracker != nil {
		a.beginTrackedJob(tracker)
	}
	a.setWorkStart(prompt)
	yielded := false
	if tracker != nil {
		defer func() {
			a.endTrackedJob(tracker)
			if !yielded {
				tracker.finish()
			}
		}()
	}
	if primary, ok := cw.MessageAt(0); ok && primary.Role == ctxwin.RoleSystem {
		if tracker != nil {
			tracker.systemPrompt = &primary.Content
		}
	}
	if a.harness != nil {
		a.runHarnessTurn(ctx, cw, prompt, out)
	} else {
		yielded = a.streamLoop(ctx, out, &historyStrategy{cw: cw, prompt: prompt}, 0)
	}
	if !yielded {
		a.clearWork()
	}
	return yielded
}

func modelOverrideForContext(ctx context.Context, a *Agent) *ModelParams {
	if override := iface.ModelOverrideFromContext(ctx); override != nil {
		return &ModelParams{
			ProviderID: override.ProviderID, ModelID: override.ModelID,
			ThinkingEnabled: override.ThinkingEnabled, ReasoningEffort: override.ReasoningEffort,
			ThinkingType: override.ThinkingType, TaskType: override.TaskType,
			ContextWindow: override.ContextWindow, Vision: override.Vision,
		}
	}
	if a == nil {
		return nil
	}
	return a.modelOverride.Load()
}

// runOnceStreamWithHistoryFromIter resumes the tool loop from a given
// iteration. Called by resumeTurn after async delegation completes.
// Returns true if the stream loop yielded (another async delegation started).
func (a *Agent) runOnceStreamWithHistoryFromIter(
	ctx context.Context,
	cw *ctxwin.ContextWindow,
	out chan<- AgentEvent,
	startIter int,
) bool {
	tracker := jobTrackerFromContext(ctx)
	yielded := false
	if tracker != nil {
		a.beginTrackedJob(tracker)
		defer func() {
			a.endTrackedJob(tracker)
			if !yielded {
				tracker.finish()
			}
		}()
	}
	yielded = a.streamLoop(ctx, out, &historyStrategy{cw: cw}, startIter)
	if !yielded {
		a.clearWork()
	}
	return yielded
}

// emit sends an AgentEvent to out; if ctx is cancelled, it aborts the send and returns false.
//
// Key semantics (see plan R10: prevent goroutine leak in AskStream):
//   - If buffer has space, send immediately (non-blocking, no ctx check)
//   - If buffer is full, select { ch <- ev; <-ctx.Done() } — exit when either is ready
//   - Returning false means ctx is cancelled; the caller should return immediately (usually paired with defer close(out))
func (a *Agent) emit(ctx context.Context, out chan<- AgentEvent, ev AgentEvent) bool {
	ev = attachRequestID(ctx, ev)
	ev = attachDispatchID(ctx, ev)
	// Publish at the moment of production: the transcript order of a session
	// is the order in which its leader agent emits.
	if sink := iface.TranscriptSinkFromContext(ctx); sink != nil {
		sink.PublishAgentEvent(a.InstanceID, ev)
	}
	a.observeTool(ctx, ev)
	// Fan-out to watchers (non-blocking, drop if slow).
	a.emitToWatchers(ev)

	// Non-blocking fast path (no ctx check, prioritize sending the event)
	select {
	case out <- ev:
		return true
	default:
	}
	// Blocking path: prioritize sending the event, ctx cancellation as a fallback
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		// ctx already cancelled, but still attempt one final non-blocking send
		select {
		case out <- ev:
			return true
		default:
			return false
		}
	}
}

// attachRequestID stamps the request metadata onto events before they are
// fanned out to the runtime watcher. The watcher receives events without a
// context, so this is the only reliable way to keep concurrent L1 streams
// distinguishable in the live projection.
func attachRequestID(ctx context.Context, ev AgentEvent) AgentEvent {
	if ctx == nil {
		return ev
	}
	requestID := telemetryctx.FromContext(ctx).RequestID
	if requestID == "" || RequestIDOfEvent(ev) != "" {
		return ev
	}
	switch e := ev.(type) {
	case ContentDeltaEvent:
		e.RequestID = requestID
		return e
	case ReasoningDeltaEvent:
		e.RequestID = requestID
		return e
	case ToolCallDeltaEvent:
		e.RequestID = requestID
		return e
	case ToolExecStartEvent:
		e.RequestID = requestID
		return e
	case ToolExecDoneEvent:
		e.RequestID = requestID
		return e
	case IterationDoneEvent:
		e.RequestID = requestID
		return e
	case DoneEvent:
		e.RequestID = requestID
		return e
	case ErrorEvent:
		e.RequestID = requestID
		return e
	case DelegationStartedEvent:
		e.RequestID = requestID
		return e
	case DelegationCompletedEvent:
		e.RequestID = requestID
		return e
	case PendingInputStartedEvent:
		e.RequestID = requestID
		return e
	default:
		return ev
	}
}

// attachDispatchID stamps the dispatch that owns the emitting turn onto events.
// The live runtime projection keys streams by (instance, request, dispatch), so
// two delegations served by one agent instance stay distinguishable.
func attachDispatchID(ctx context.Context, ev AgentEvent) AgentEvent {
	if ctx == nil {
		return ev
	}
	dispatchID := telemetryctx.FromContext(ctx).DispatchID
	if dispatchID == "" || DispatchIDOfEvent(ev) != "" {
		return ev
	}
	switch e := ev.(type) {
	case ContentDeltaEvent:
		e.DispatchID = dispatchID
		return e
	case ReasoningDeltaEvent:
		e.DispatchID = dispatchID
		return e
	case ToolCallDeltaEvent:
		e.DispatchID = dispatchID
		return e
	case ToolExecStartEvent:
		e.TurnDispatchID = dispatchID
		return e
	case ToolExecDoneEvent:
		e.DispatchID = dispatchID
		return e
	case IterationDoneEvent:
		e.DispatchID = dispatchID
		return e
	case DoneEvent:
		e.DispatchID = dispatchID
		return e
	case ErrorEvent:
		e.DispatchID = dispatchID
		return e
	case PendingInputStartedEvent:
		e.DispatchID = dispatchID
		return e
	default:
		return ev
	}
}

// accumulateToolCall groups streaming ToolCallDelta by Index into slots
//
// Rules (consistent with llm.ToolCallDelta documentation):
//   - First occurrence of an Index initializes the slot; carries ID/Name
//   - Subsequent occurrences only append Arguments fragments to slot.Function.Arguments
func accumulateToolCall(slots map[int]*llm.ToolCall, d *llm.ToolCallDelta) {
	tc, ok := slots[d.Index]
	if !ok {
		tc = &llm.ToolCall{Type: "function"}
		slots[d.Index] = tc
	}
	if d.ID != "" {
		tc.ID = d.ID
	}
	if d.Name != "" {
		tc.Function.Name = d.Name
	}
	if d.Arguments != "" {
		tc.Function.Arguments += d.Arguments
	}
}

// sortedToolCalls returns the complete ToolCall list from slots sorted by Index in ascending order
//
// Guarantee: result order exactly matches the LLM's original tool_calls order (even if slot map is unordered)
func sortedToolCalls(slots map[int]*llm.ToolCall) []llm.ToolCall {
	if len(slots) == 0 {
		return nil
	}
	maxIdx := -1
	for i := range slots {
		if i > maxIdx {
			maxIdx = i
		}
	}
	out := make([]llm.ToolCall, 0, len(slots))
	for i := 0; i <= maxIdx; i++ {
		if tc, ok := slots[i]; ok {
			out = append(out, *tc)
		}
	}
	return out
}

// execTools runs tool calls sequentially (single call or parallel=false) or concurrently (errgroup).
// Errors are formatted as "error: ..." strings and fed back to LLM; errgroup never short-circuits.
func (a *Agent) execTools(
	ctx context.Context,
	iter int,
	calls []llm.ToolCall,
	out chan<- AgentEvent,
) []string {
	results := make([]string, len(calls))
	if len(calls) > 1 && a.tools != nil {
		terminalName := ""
		for _, tc := range calls {
			tool, ok := a.tools.SafeGet(tc.Function.Name)
			if !ok {
				continue
			}
			if _, ok := tool.(tools.TurnTerminator); ok {
				terminalName = tc.Function.Name
				break
			}
		}
		if terminalName != "" {
			message := fmt.Sprintf("error: terminal tool %s must be the only tool call in this response", terminalName)
			for i := range results {
				results[i] = message
			}
			return results
		}
	}

	// Serial path: single tool, or parallel not enabled
	if len(calls) <= 1 || !a.parallelTools {
		for i, tc := range calls {
			if err := ctx.Err(); err != nil {
				results[i] = "error: " + err.Error()
				continue
			}
			results[i] = a.execToolStream(ctx, iter, tc, out)
		}
		return results
	}

	// Parallel path: errgroup, **never returns a non-nil error**
	// Reason as above: tool errors are "business-level states for the LLM to handle", not system-level states for the agent to terminate.
	g, gctx := errgroup.WithContext(ctx)
	for i, tc := range calls {
		i, tc := i, tc // capture loop vars
		g.Go(func() error {
			results[i] = a.execToolStream(gctx, iter, tc, out)
			return nil
		})
	}
	_ = g.Wait() // will never return non-nil
	return results
}

// execToolStream executes one tool_call and emits start/done events.
// Tool errors are returned as "error: ..." strings for LLM self-correction.
func (a *Agent) execToolStream(ctx context.Context, iter int, tc llm.ToolCall, out chan<- AgentEvent) string {
	name := tc.Function.Name
	args := tc.Function.Arguments
	defer a.clearWorkTool()

	a.emit(ctx, out, ToolExecStartEvent{
		Iter: iter, CallID: tc.ID, Name: name, Args: args,
	})

	var tool tools.Tool
	var ok bool
	if a.tools != nil {
		tool, ok = a.tools.SafeGet(name)
	}
	if !ok {
		err := fmt.Errorf("%w: %s", tools.ErrToolNotFound, name)
		a.logError(ctx, logger.CatTool, "tool not found", err,
			"tool_name", name,
			"tool_call_id", tc.ID,
		)
		result := "error: " + err.Error()
		a.emit(ctx, out, ToolExecDoneEvent{
			Iter: iter, CallID: tc.ID, Name: name, Result: result, Err: err,
		})
		return result
	}

	a.logInfo(ctx, logger.CatTool, "tool exec start",
		"tool_name", name,
		"tool_call_id", tc.ID,
		"arg_len", len(args),
	)
	a.setWorkTool(name, args)

	// Apply per-tool timeout in priority order:
	//   1. Explicit WithToolTimeout config
	//   2. A concrete tool's own PreferredTimeout()
	//   3. Global DefaultToolTimeout (5 min)
	// Progress-supervised tools such as Delegate intentionally have no total cap.
	// Parent ctx cancellation still takes priority (WithTimeout adds a deadline).
	execCtx := ctx
	var timeoutDur time.Duration
	if d, ok := a.toolTimeouts[name]; ok && d > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
		timeoutDur = d
	} else if tp, ok := tool.(interface{ PreferredTimeout() time.Duration }); ok {
		if d := tp.PreferredTimeout(); d > 0 {
			var cancel context.CancelFunc
			execCtx, cancel = context.WithTimeout(ctx, d)
			defer cancel()
			timeoutDur = d
		}
	} else if supervised, ok := tool.(tools.ProgressSupervised); !ok || !supervised.ProgressSupervised() {
		// Global fallback timeout — prevents indefinite blocking
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, DefaultToolTimeout)
		defer cancel()
		timeoutDur = DefaultToolTimeout
	}
	var toolWatch *runwatch.Handle
	if timeoutDur > 0 {
		if parent := runwatch.HandleFromContext(ctx); parent != nil {
			operationID := fmt.Sprintf("tool:%s:%d:%s", a.InstanceID, iter, tc.ID)
			var watchErr error
			execCtx, toolWatch, watchErr = parent.BeginLocalOperation(execCtx, runwatch.KindTool, operationID, runwatch.Policy{OrphanIdle: timeoutDur})
			if watchErr != nil {
				return "error: " + watchErr.Error()
			}
			defer toolWatch.Complete()
			execCtx = runwatch.ContextWithHandle(execCtx, toolWatch)
		}
	}

	start := time.Now()

	// Build tool execution context and inject a typed event relay for child agents.
	relayCh := make(chan iface.AgentEvent, 16)
	toolCtx := tools.WithToolEventChannel(execCtx, relayCh)
	toolCtx = telemetryctx.WithMetadata(toolCtx, telemetryctx.Metadata{ToolCallID: tc.ID})

	// Propagate working directory to child agents via context (for L2→L3 passthrough).
	if a.WorkDir != "" {
		toolCtx = iface.ContextWithWorkDir(toolCtx, a.WorkDir)
	}

	// Propagate agent name to tools via context (e.g. for defaulting creator/author).
	if a.Def.Name != "" {
		toolCtx = iface.ContextWithAgentName(toolCtx, a.Def.Name)
	}

	// Propagate model override to child agents via context (for delegation chain).
	// When this tool is a DelegateTool, it reads this from ctx and sets it on the target agent.
	if override := modelOverrideForContext(ctx, a); override != nil {
		toolCtx = iface.ContextWithModelOverride(toolCtx, override.ToIFaceOverride())
	}

	relayDone := a.startRelayGoroutine(execCtx, relayCh, out)
	var result string
	var err error
	func() {
		defer func() {
			close(relayCh)
			<-relayDone
		}()
		result, err = tool.Execute(toolCtx, args)
	}()

	// Deadline/cancellation wins over a result returned after the context ended.
	if execCtx.Err() != nil {
		result, err = "", context.Cause(execCtx)
	} else if tt, ok := tool.(tools.TurnTerminator); ok && tt.TerminatesTurn(result, err) {
		a.turnTerminated.Store(true)
	}

	dur := time.Since(start)

	if err != nil {
		// Timeout detection:
		//   - Only if **parent ctx is not canceled** and execCtx has exceeded DeadlineExceeded, attribute it as tool timeout
		//   - Parent ctx cancellation (Stop / caller cancel) follows the normal error path, preserving the original error text
		isToolTimeout := timeoutDur > 0 &&
			ctx.Err() == nil &&
			(execCtx.Err() == context.DeadlineExceeded || runwatch.CodeOf(context.Cause(execCtx)) == runwatch.CodeToolStalled)
		a.logError(ctx, logger.CatTool, "tool exec failed", err,
			"tool_name", name,
			"tool_call_id", tc.ID,
			"arg_len", len(args),
			"duration_ms", dur.Milliseconds(),
			"timeout", isToolTimeout,
		)
		var errResult string
		var exitErr *tools.ShellExitError
		if isToolTimeout {
			cause := &runwatch.Cause{Code: runwatch.CodeToolStalled, OperationID: tc.ID}
			err = cause
			errResult = fmt.Sprintf("error: tool timeout after %s (%s)", timeoutDur, cause.Error())
		} else if result != "" && errors.As(err, &exitErr) {
			// Preserve the command output for the model and report failure via the event.
			errResult = result
		} else {
			errResult = "error: " + err.Error()
		}
		a.emit(ctx, out, ToolExecDoneEvent{
			Iter: iter, CallID: tc.ID, Name: name,
			Result: errResult, Err: err, Duration: dur,
		})
		return errResult
	}

	a.logInfo(ctx, logger.CatTool, "tool exec done",
		"tool_name", name,
		"tool_call_id", tc.ID,
		"arg_len", len(args),
		"result_len", len(result),
		"duration_ms", dur.Milliseconds(),
	)
	a.emit(ctx, out, ToolExecDoneEvent{
		Iter: iter, CallID: tc.ID, Name: name,
		Result: result, Duration: dur,
	})
	return result
}
