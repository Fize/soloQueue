package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/llm"
)

// ─── Test helpers ────────────────────────────────────────────────────────────

// startedAgentWithTools starts an agent with tools, automatically stopping it.
func startedAgentWithTools(t *testing.T, fake *agenttest.FakeLLM, ts ...tools.Tool) *Agent {
	t.Helper()
	a := NewAgent(Definition{ID: "a1"}, fake, nil, WithTools(ts...))
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = a.Stop(time.Second) })
	return a
}

// ─── No tools: exit on first iteration (backward compatibility) ──────────────

func TestAgent_Ask_NoTools_SingleChat(t *testing.T) {
	// No WithTools; FakeLLM returns a single Response; Ask behaves exactly like the old version
	fake := &agenttest.FakeLLM{Responses: []string{"final"}}
	a := startedAgent(t, fake)

	reply, err := a.Ask(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if reply != "final" {
		t.Errorf("reply = %q, want final", reply)
	}
	if fake.CallCount() != 1 {
		t.Errorf("LLM called %d times, want 1", fake.CallCount())
	}
}

func TestAgent_ToolSpecs_NilSafe(t *testing.T) {
	a := NewAgent(Definition{ID: "a1"}, &agenttest.FakeLLM{}, nil)
	if specs := a.ToolSpecs(); specs != nil {
		t.Errorf("ToolSpecs without WithTools should be nil, got %v", specs)
	}
}

func TestAgent_ToolSpecsMatchesRegistry(t *testing.T) {
	zeta := newFakeTool("zeta")
	alpha := newFakeTool("alpha")
	a := NewAgent(Definition{ID: "a1"}, &agenttest.FakeLLM{}, nil, WithTools(zeta, alpha))

	specs := a.ToolSpecs()
	if len(specs) != 2 {
		t.Fatalf("ToolSpecs returned %d tools, want 2", len(specs))
	}
	if specs[0].Function.Name != "alpha" || specs[1].Function.Name != "zeta" {
		t.Errorf("ToolSpecs order = [%s, %s], want [alpha, zeta]",
			specs[0].Function.Name, specs[1].Function.Name)
	}
}

// ─── Single tool_call → Final reply ───────────────────────────────────────────

func TestAgent_Ask_SingleToolCall_ThenFinal(t *testing.T) {
	echo := newFakeTool("echo")
	echo.result = `{"ok":true}`

	fake := &agenttest.FakeLLM{
		ToolCallsByTurn: [][]llm.ToolCall{{{
			ID: "call_1", Type: "function",
			Function: llm.FunctionCall{Name: "echo", Arguments: `{"msg":"hello"}`},
		}}},
		Responses: []string{"final answer"},
	}
	a := startedAgentWithTools(t, fake, echo)

	reply, err := a.Ask(context.Background(), "please echo")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if reply != "final answer" {
		t.Errorf("reply = %q, want 'final answer'", reply)
	}
	if echo.CallCount() != 1 {
		t.Errorf("tool called %d times, want 1", echo.CallCount())
	}
	// LLM called 2 times (once for tool, once for final reply)
	if total := fake.CallCount() + fake.ToolCallCount(); total != 2 {
		t.Errorf("LLM total calls = %d, want 2", total)
	}
}

// ─── Multiple tool_calls in one turn: sequential execution ──────────────────

func TestAgent_Ask_MultipleToolCalls_PerTurn(t *testing.T) {
	a1 := newFakeTool("t1")
	a1.result = "r1"
	a2 := newFakeTool("t2")
	a2.result = "r2"

	var capturedMsgs []LLMMessage
	fake := &agenttest.FakeLLM{
		ToolCallsByTurn: [][]llm.ToolCall{{
			{ID: "c1", Function: llm.FunctionCall{Name: "t1", Arguments: `{}`}},
			{ID: "c2", Function: llm.FunctionCall{Name: "t2", Arguments: `{}`}},
		}},
		Responses: []string{"done"},
		Hook: func(req LLMRequest) {
			// The last Chat's msgs should contain 2 role=tool messages
			capturedMsgs = req.Messages
		},
	}
	a := startedAgentWithTools(t, fake, a1, a2)

	reply, _ := a.Ask(context.Background(), "go")
	if reply != "done" {
		t.Errorf("reply = %q", reply)
	}
	if a1.CallCount() != 1 || a2.CallCount() != 1 {
		t.Errorf("tool calls: t1=%d t2=%d, want 1,1", a1.CallCount(), a2.CallCount())
	}

	// Verify the second Chat's msgs: the last 3 should be assistant(tool_calls) + tool(c1) + tool(c2)
	if len(capturedMsgs) < 4 {
		t.Fatalf("captured msgs = %d, want >= 4", len(capturedMsgs))
	}
	asst := capturedMsgs[len(capturedMsgs)-3]
	if asst.Role != "assistant" || len(asst.ToolCalls) != 2 {
		t.Errorf("assistant msg wrong: %+v", asst)
	}
	tool1 := capturedMsgs[len(capturedMsgs)-2]
	tool2 := capturedMsgs[len(capturedMsgs)-1]
	if tool1.Role != "tool" || tool1.ToolCallID != "c1" || tool1.Content != "r1" {
		t.Errorf("tool msg 1 wrong: %+v", tool1)
	}
	if tool2.Role != "tool" || tool2.ToolCallID != "c2" || tool2.Content != "r2" {
		t.Errorf("tool msg 2 wrong: %+v", tool2)
	}
}

// ─── Tool not found: feedback "error: ..." to LLM, do not interrupt loop ──

func TestAgent_Ask_ToolNotFound_FedBackAsError(t *testing.T) {
	var capturedContent string
	fake := &agenttest.FakeLLM{
		ToolCallsByTurn: [][]llm.ToolCall{{{
			ID:       "call_1",
			Function: llm.FunctionCall{Name: "ghost", Arguments: `{}`},
		}}},
		Responses: []string{"ok"},
		Hook: func(req LLMRequest) {
			// The last message of the 2nd Chat should be a tool role with "error: ..."
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "tool" {
				capturedContent = req.Messages[n-1].Content
			}
		},
	}
	a := startedAgentWithTools(t, fake) // No tools registered

	reply, err := a.Ask(context.Background(), "call ghost")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if reply != "ok" {
		t.Errorf("reply = %q", reply)
	}
	if !strings.HasPrefix(capturedContent, "error: ") {
		t.Errorf("tool result not prefixed with 'error: ': %q", capturedContent)
	}
	if !strings.Contains(capturedContent, "tool not found") {
		t.Errorf("tool result missing 'tool not found': %q", capturedContent)
	}
}

// ─── Tool Execute error: feedback to LLM, do not interrupt loop ─────────

func TestAgent_Ask_ToolExecError_FedBack(t *testing.T) {
	boom := newFakeTool("boom")
	boom.err = errors.New("kaboom")

	var capturedContent string
	fake := &agenttest.FakeLLM{
		ToolCallsByTurn: [][]llm.ToolCall{{{
			ID: "c1", Function: llm.FunctionCall{Name: "boom", Arguments: `{}`},
		}}},
		Responses: []string{"recovered"},
		Hook: func(req LLMRequest) {
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "tool" {
				capturedContent = req.Messages[n-1].Content
			}
		},
	}
	a := startedAgentWithTools(t, fake, boom)

	reply, err := a.Ask(context.Background(), "")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if reply != "recovered" {
		t.Errorf("reply = %q", reply)
	}
	if capturedContent != "error: kaboom" {
		t.Errorf("tool result = %q, want 'error: kaboom'", capturedContent)
	}
	if boom.CallCount() != 1 {
		t.Errorf("boom called %d times, want 1", boom.CallCount())
	}
}

// ─── MaxIterations fallback ────────────────────────────────────────────────

func TestAgent_Ask_MaxIterations(t *testing.T) {
	// LLM infinitely requests tool_calls; MaxIterations=3 should throw ErrMaxIterations after 3 turns
	tool := newFakeTool("loop")
	turns := make([][]llm.ToolCall, 10)
	for i := range turns {
		turns[i] = []llm.ToolCall{{
			ID:       fmt.Sprintf("c%d", i),
			Function: llm.FunctionCall{Name: "loop", Arguments: `{}`},
		}}
	}
	fake := &agenttest.FakeLLM{ToolCallsByTurn: turns}

	a := NewAgent(Definition{ID: "a1", MaxIterations: 3}, fake, nil, WithTools(tool))
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = a.Stop(time.Second) })

	reply, err := a.Ask(context.Background(), "")
	if !errors.Is(err, ErrMaxIterations) {
		t.Errorf("err = %v, want ErrMaxIterations", err)
	}
	if reply != "" {
		t.Errorf("reply should be empty on max iter, got %q", reply)
	}
	if fake.ToolCallCount() != 3 {
		t.Errorf("LLM called %d times, want 3", fake.ToolCallCount())
	}
	if tool.CallCount() != 3 {
		t.Errorf("tool called %d times, want 3", tool.CallCount())
	}
}

func TestAgent_Ask_DefaultMaxIterations(t *testing.T) {
	tool := newFakeTool("loop")
	n := 10
	turns := make([][]llm.ToolCall, n+1)
	for i := range turns {
		turns[i] = []llm.ToolCall{{
			ID:       fmt.Sprintf("c%d", i),
			Function: llm.FunctionCall{Name: "loop", Arguments: `{}`},
		}}
	}
	fake := &agenttest.FakeLLM{ToolCallsByTurn: turns}

	a := NewAgent(Definition{
		ID:            "maxiter-agent",
		ModelID:       "fake",
		MaxIterations: n,
	}, fake, nil, WithTools(tool))
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = a.Stop(time.Second) })

	_, err := a.Ask(context.Background(), "")
	if !errors.Is(err, ErrMaxIterations) {
		t.Fatalf("err = %v, want ErrMaxIterations", err)
	}
	if fake.ToolCallCount() != n {
		t.Errorf("LLM called %d times, want %d", fake.ToolCallCount(), n)
	}
}

// ─── ctx cancel interrupts the loop ──────────────────────────────────────

func TestAgent_Ask_CtxCancel_BeforeTool(t *testing.T) {
	// Use a blocking tool and cancel ctx in the middle
	blockedTool := newBlockingTool()
	defer close(blockedTool.ch)

	fake := &agenttest.FakeLLM{
		ToolCallsByTurn: [][]llm.ToolCall{{{
			ID:       "c1",
			Function: llm.FunctionCall{Name: "block", Arguments: `{}`},
		}}},
		Responses: []string{"unreached"},
	}
	a := startedAgentWithTools(t, fake, blockedTool)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Go routine: cancel after the tool starts executing
	go func() {
		// Wait for the tool to enter Execute
		<-blockedTool.started
		cancel()
	}()

	_, err := a.Ask(ctx, "")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// ─── LLM error propagation ───────────────────────────────────────────────────

func TestAgent_Ask_LLMError_Propagates(t *testing.T) {
	want := errors.New("llm down")
	fake := &agenttest.FakeLLM{Err: want}
	a := startedAgent(t, fake)

	_, err := a.Ask(context.Background(), "")
	if !errors.Is(err, want) {
		t.Errorf("err = %v, want %v", err, want)
	}
}

// ─── WithTools panic scenarios ─────────────────────────────────────────────

func TestAgent_WithTools_DuplicatePanic(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("WithTools with duplicate names should panic")
		}
	}()
	t1 := newFakeTool("same")
	t2 := newFakeTool("same")
	_ = NewAgent(Definition{ID: "a1"}, &agenttest.FakeLLM{}, nil, WithTools(t1, t2))
}

func TestAgent_WithTools_EmptyIsNoop(t *testing.T) {
	// WithTools() with no arguments should not allocate registry
	a := NewAgent(Definition{ID: "a1"}, &agenttest.FakeLLM{}, nil, WithTools())
	if a.tools != nil {
		t.Error("empty WithTools should not allocate registry")
	}
}

// ─── End-to-end: full correlation of trace_id / actor_id / tool_name in logs ────────

func TestAgent_Ask_ToolLog_HasTraceAndActorID(t *testing.T) {
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("logger: %v", err)
	}
	t.Cleanup(func() { _ = log.Close() })

	echo := newFakeTool("echo")
	echo.result = "ok"
	fake := &agenttest.FakeLLM{
		ToolCallsByTurn: [][]llm.ToolCall{{{
			ID:       "call_1",
			Function: llm.FunctionCall{Name: "echo", Arguments: `{"m":"hi"}`},
		}}},
		Responses: []string{"final"},
	}

	a := NewAgent(
		Definition{ID: "demo-agent", ModelID: "fake-model"},
		fake,
		log,
		WithTools(echo),
	)
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = a.Stop(time.Second) })

	// Inject known trace_id to verify propagation
	ctx := logger.WithTraceID(context.Background(), "trace-xyz")
	reply, err := a.Ask(ctx, "echo hi")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if reply != "final" {
		t.Errorf("reply = %q", reply)
	}

	_ = log.Close() // flush

	base := filepath.Join(dir, "logs", "system")

	// tool.jsonl: should contain tool_name / tool_call_id / trace_id / actor_id
	toolData, err := os.ReadFile(filepath.Join(base, "tool-"+today()+".jsonl"))
	if err != nil {
		t.Fatalf("read tool.jsonl: %v", err)
	}
	for _, need := range [][]byte{
		[]byte(`"tool_name":"echo"`),
		[]byte(`"tool_call_id":"call_1"`),
		[]byte(`"trace_id":"trace-xyz"`),
		[]byte(`"actor_id":"` + a.InstanceID + `"`),
	} {
		if !bytes.Contains(toolData, need) {
			t.Errorf("tool.jsonl missing %s\ncontent:\n%s", need, toolData)
		}
	}

	// llm.jsonl: should have 2 "llm chat done" entries (iter=0 contains tool_calls=1, iter=1 tool_calls=0)
	llmData, err := os.ReadFile(filepath.Join(base, "llm-"+today()+".jsonl"))
	if err != nil {
		t.Fatalf("read llm.jsonl: %v", err)
	}
	if n := bytes.Count(llmData, []byte(`"msg":"llm chat done"`)); n != 2 {
		t.Errorf("llm.jsonl has %d 'chat done' lines, want 2\ncontent:\n%s", n, llmData)
	}
}

// ─── blockingTool ────────────────────────────────────────────────────────────

// blockingTool blocks in Execute until ctx is canceled or ch is closed
type blockingTool struct {
	started chan struct{}
	once    sync.Once
	ch      chan struct{}
}

func (b *blockingTool) Name() string                { return "block" }
func (b *blockingTool) Description() string         { return "blocks forever" }
func (b *blockingTool) Parameters() json.RawMessage { return nil }
func (b *blockingTool) Execute(ctx context.Context, _ string) (string, error) {
	b.once.Do(func() {
		if b.started != nil {
			close(b.started)
		}
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-b.ch:
		return "unblocked", nil
	}
}

func newBlockingTool() *blockingTool {
	return &blockingTool{
		started: make(chan struct{}),
		ch:      make(chan struct{}),
	}
}

func TestAgent_BashExitPreservesOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell redirection")
	}
	var content string
	fake := &agenttest.FakeLLM{
		ToolCallsByTurn: [][]llm.ToolCall{{{
			ID: "c1", Function: llm.FunctionCall{Name: "Bash", Arguments: `{"command":"echo out; echo err >&2; exit 7"}`},
		}}},
		Responses: []string{"recovered"},
		Hook: func(req LLMRequest) {
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "tool" {
				content = req.Messages[n-1].Content
			}
		},
	}
	a := startedAgentWithTools(t, fake, tools.BuildBase(tools.DefaultConfig())...)
	events, err := a.AskStream(context.Background(), "run")
	if err != nil {
		t.Fatal(err)
	}
	var done ToolExecDoneEvent
	var reply string
	for event := range events {
		switch e := event.(type) {
		case ToolExecDoneEvent:
			done = e
		case DoneEvent:
			reply = e.Content
		}
	}
	var exitErr *tools.ShellExitError
	if !errors.As(done.Err, &exitErr) || exitErr.ExitCode != 7 || done.Result != content {
		t.Fatalf("completion=%+v model content=%q", done, content)
	}
	if reply != "recovered" || content != `{"exit_code":7,"stdout":"out\n","stderr":"err\n","truncated":false}` {
		t.Fatalf("reply=%q content=%q", reply, content)
	}
}
