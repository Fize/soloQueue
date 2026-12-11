package deepseek

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/runwatch"
)

// ─── Test server helpers ─────────────────────────────────────────────────────

// script controls the response for a single HTTP request.
type script struct {
	Status    int
	Headers   map[string]string
	Body      string        // Full body (non-SSE)
	SSE       []string      // If non-empty, output in SSE format
	DelayBody time.Duration // Delay before starting to write the body
}

func TestReadStream_RunWatchOwnsTransportIdleWhenHandlePresent(t *testing.T) {
	manager := runwatch.NewManager(runwatch.Policy{
		ScanInterval:  time.Millisecond,
		TransportIdle: 30 * time.Millisecond,
	})
	t.Cleanup(manager.Close)
	rootCtx, root, err := manager.Start(context.Background(), runwatch.Metadata{RunID: "deepseek-runwatch"})
	if err != nil {
		t.Fatal(err)
	}
	model, err := root.BeginOperation(runwatch.KindModel, "deepseek-model", runwatch.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := runwatch.ContextWithHandle(rootCtx, model)
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	resp := &http.Response{Body: reader}
	started := time.Now()
	_, err = (&Client{streamIdleTimeout: 5 * time.Millisecond}).readStream(ctx, resp, make(chan llm.Event, 1))
	if got := runwatch.CodeOf(err); got != runwatch.CodeModelTransportStalled {
		t.Fatalf("readStream error = %v, code = %q", err, got)
	}
	if elapsed := time.Since(started); elapsed < 20*time.Millisecond {
		t.Fatalf("provider fallback won the race after %s", elapsed)
	}
}

func TestReadStream_StandaloneClientKeepsProviderIdleFallback(t *testing.T) {
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	resp := &http.Response{Body: reader}
	_, err := (&Client{streamIdleTimeout: 5 * time.Millisecond}).readStream(context.Background(), resp, make(chan llm.Event, 1))
	if got := runwatch.CodeOf(err); got != runwatch.CodeModelTransportStalled {
		t.Fatalf("readStream error = %v, code = %q", err, got)
	}
}

func TestReadStream_RootHandleDoesNotDisableProviderFallback(t *testing.T) {
	manager := runwatch.NewManager(runwatch.Policy{RootIdle: time.Minute})
	t.Cleanup(manager.Close)
	ctx, _, err := manager.Start(context.Background(), runwatch.Metadata{RunID: "root-only"})
	if err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	t.Cleanup(func() { _ = writer.Close() })
	resp := &http.Response{Body: reader}
	started := time.Now()
	_, err = (&Client{streamIdleTimeout: 5 * time.Millisecond}).readStream(ctx, resp, make(chan llm.Event, 1))
	if got := runwatch.CodeOf(err); got != runwatch.CodeModelTransportStalled {
		t.Fatalf("readStream error = %v, code = %q", err, got)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("root-only handle disabled provider fallback; elapsed=%s", elapsed)
	}
}

// recorder records requests received by the server.
type recorder struct {
	mu       sync.Mutex
	requests []recordedReq
}

type recordedReq struct {
	Method  string
	Path    string
	Headers http.Header
	Body    []byte
}

func (r *recorder) add(req recordedReq) {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
}

func (r *recorder) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.requests)
}

func (r *recorder) Get(i int) recordedReq {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.requests[i]
}

// newFakeDeepSeek returns responses from scripts in order; the i-th request uses scripts[i].
// If the number of requests exceeds the length of scripts, returns 500.
func newFakeDeepSeek(t *testing.T, scripts ...script) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	var idx atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.add(recordedReq{
			Method: r.Method, Path: r.URL.Path,
			Headers: r.Header.Clone(), Body: body,
		})

		i := int(idx.Add(1)) - 1
		if i >= len(scripts) {
			http.Error(w, "out of scripts", http.StatusInternalServerError)
			return
		}
		s := scripts[i]
		if s.DelayBody > 0 {
			select {
			case <-time.After(s.DelayBody):
			case <-r.Context().Done():
				return
			}
		}
		for k, v := range s.Headers {
			w.Header().Set(k, v)
		}
		status := s.Status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)

		if len(s.SSE) > 0 {
			flusher, _ := w.(http.Flusher)
			for _, line := range s.SSE {
				if _, err := fmt.Fprint(w, line); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
			return
		}
		if s.Body != "" {
			_, _ = io.WriteString(w, s.Body)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

// newClient is a test construction helper.
func newClient(t *testing.T, srv *httptest.Server, opts ...func(*Config)) *Client {
	t.Helper()
	cfg := Config{
		BaseURL:    srv.URL,
		APIKey:     "test-key",
		HTTPClient: srv.Client(),
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

// sseChunk constructs a single SSE payload line.
func sseChunk(v any) string {
	data, _ := json.Marshal(v)
	return "data: " + string(data) + "\n\n"
}

// ─── NewClient ───────────────────────────────────────────────────────────────

func TestNewClient_DefaultBaseURL(t *testing.T) {
	c, err := NewClient(Config{APIKey: "k"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if c.baseURL != "https://api.deepseek.com" {
		t.Errorf("baseURL = %q", c.baseURL)
	}
}

func TestNewClient_BaseURLTrimmed(t *testing.T) {
	c, _ := NewClient(Config{APIKey: "k", BaseURL: "https://api.deepseek.com/"})
	if c.baseURL != "https://api.deepseek.com" {
		t.Errorf("baseURL should trim trailing /, got %q", c.baseURL)
	}
}

// ─── ChatStream: happy path ─────────────────────────────────────────────────

func TestChatStream_Happy_ContentDeltas(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"role": "assistant"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "Hello "}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "world"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	ch, err := c.ChatStream(context.Background(), agent.LLMRequest{
		Model: "deepseek-chat",
		Messages: []agent.LLMMessage{
			{Role: "user", Content: "hi"},
		},
	})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}

	var events []llm.Event
	for ev := range ch {
		events = append(events, ev)
	}

	if len(events) != 3 {
		t.Fatalf("events = %d (%+v)", len(events), events)
	}
	if events[0].ContentDelta != "Hello " {
		t.Errorf("[0].ContentDelta = %q", events[0].ContentDelta)
	}
	if events[1].ContentDelta != "world" {
		t.Errorf("[1].ContentDelta = %q", events[1].ContentDelta)
	}
	if events[2].Type != llm.EventDone || events[2].FinishReason != llm.FinishStop {
		t.Errorf("[2] = %+v", events[2])
	}
}

func TestChatStream_Happy_WithUsage(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "ok"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 10, "total_tokens": 15},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	ch, _ := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m", IncludeUsage: true})
	var done llm.Event
	for ev := range ch {
		if ev.Type == llm.EventDone {
			done = ev
		}
	}
	if done.Usage == nil || done.Usage.TotalTokens != 15 {
		t.Errorf("Usage = %+v", done.Usage)
	}
}

func TestChatStream_KeepAlivesSkipped(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			": keep-alive\n\n",
			"\n\n",
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "x"}}},
			}),
			": ping\n\n",
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	ch, _ := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	count := 0
	var content string
	for ev := range ch {
		count++
		if ev.Type == llm.EventDelta {
			content += ev.ContentDelta
		}
	}
	if content != "x" {
		t.Errorf("content = %q", content)
	}
	if count != 2 { // 1 delta + 1 done
		t.Errorf("event count = %d, want 2", count)
	}
}

func TestChatStream_MalformedChunk_ProducesErrorEvent(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			"data: not-json\n\n",
		},
	})
	c := newClient(t, srv)

	ch, _ := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	var events []llm.Event
	for ev := range ch {
		events = append(events, ev)
	}
	if len(events) != 1 || events[0].Type != llm.EventError {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Err == nil {
		t.Error("Err nil")
	}
}

func TestChatStream_CtxCancel_DuringStream(t *testing.T) {
	// Constructs a stream that sleeps between chunks, with the caller canceling midway.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		w.WriteHeader(http.StatusOK)
		for i := 0; i < 100; i++ {
			if r.Context().Err() != nil {
				return
			}
			_, _ = fmt.Fprint(w, sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "x"}}},
			}))
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}))
	t.Cleanup(srv.Close)
	c := newClient(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	ch, _ := c.ChatStream(ctx, agent.LLMRequest{Model: "m"})
	sawErr := false
	count := 0
	for ev := range ch {
		count++
		if ev.Type == llm.EventError {
			sawErr = true
		}
	}
	if !sawErr {
		t.Error("expected EventError after ctx cancel")
	}
	if count == 0 {
		t.Error("should have received some events before cancel")
	}
}

// ─── APIError paths ─────────────────────────────────────────────────────────

func TestChatStream_APIError_401_NotRetried(t *testing.T) {
	srv, rec := newFakeDeepSeek(t, script{
		Status: 401,
		Body:   `{"error":{"message":"Invalid API key","type":"authentication_error","code":"invalid_api_key"}}`,
	})
	c := newClient(t, srv, func(cfg *Config) {
		cfg.Retry = llm.RetryPolicy{MaxRetries: 3, InitialDelay: 10 * time.Millisecond}
	})

	_, err := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	if err == nil {
		t.Fatal("expected error")
	}
	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err is not *APIError: %v", err)
	}
	if apiErr.StatusCode != 401 || apiErr.Code != "invalid_api_key" {
		t.Errorf("apiErr = %+v", apiErr)
	}
	// No retry: only one request.
	if rec.Len() != 1 {
		t.Errorf("HTTP calls = %d, want 1 (no retry)", rec.Len())
	}
}

func TestChatStream_APIError_429_Retried(t *testing.T) {
	// First 2 times 429, 3rd time successful.
	srv, rec := newFakeDeepSeek(t,
		script{Status: 429, Body: `{"error":{"message":"rate limit","type":"rate_limit_reached"}}`},
		script{Status: 429, Body: `{"error":{"message":"rate limit","type":"rate_limit_reached"}}`},
		script{SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "ok"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			}),
			"data: [DONE]\n\n",
		}},
	)
	c := newClient(t, srv, func(cfg *Config) {
		cfg.Retry = llm.RetryPolicy{MaxRetries: 3, InitialDelay: 5 * time.Millisecond, Multiplier: 2}
	})

	ch, err := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	for range ch {
	} // drain
	if rec.Len() != 3 {
		t.Errorf("HTTP calls = %d, want 3", rec.Len())
	}
}

func TestChatStream_APIError_500_RetriedThenGivesUp(t *testing.T) {
	srv, rec := newFakeDeepSeek(t,
		script{Status: 500, Body: `{"error":{"message":"server"}}`},
		script{Status: 500, Body: `{"error":{"message":"server"}}`},
		script{Status: 500, Body: `{"error":{"message":"server"}}`},
	)
	c := newClient(t, srv, func(cfg *Config) {
		cfg.Retry = llm.RetryPolicy{MaxRetries: 2, InitialDelay: 1 * time.Millisecond}
	})

	_, err := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	if err == nil {
		t.Fatal("expected error")
	}
	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 500 {
		t.Errorf("err = %v", err)
	}
	if rec.Len() != 3 { // 1 original + 2 retries
		t.Errorf("HTTP calls = %d, want 3", rec.Len())
	}
}

func TestChatStream_RawErrorBody_NonEnvelope(t *testing.T) {
	// Non-standard envelope, Message should contain raw text.
	srv, _ := newFakeDeepSeek(t, script{
		Status: 502,
		Body:   "Bad Gateway",
	})
	c := newClient(t, srv)
	_, err := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	var apiErr *llm.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(apiErr.Message, "Bad Gateway") {
		t.Errorf("Message = %q", apiErr.Message)
	}
}

// ─── Chat (synchronous wrapper) ─────────────────────────────────────────────

func TestChat_AccumulatesContent(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "Hello "}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "world"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage":   map[string]any{"prompt_tokens": 2, "completion_tokens": 3, "total_tokens": 5},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	resp, err := c.Chat(context.Background(), agent.LLMRequest{
		Model:    "deepseek-chat",
		Messages: []agent.LLMMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Content != "Hello world" {
		t.Errorf("Content = %q", resp.Content)
	}
	if resp.FinishReason != llm.FinishStop {
		t.Errorf("FinishReason = %q", resp.FinishReason)
	}
	if resp.Usage.TotalTokens != 5 {
		t.Errorf("Usage = %+v", resp.Usage)
	}
}

func TestChat_AccumulatesReasoningContent(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"reasoning_content": "thinking "}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"reasoning_content": "hard"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "answer"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	resp, err := c.Chat(context.Background(), agent.LLMRequest{Model: "deepseek-reasoner"})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.ReasoningContent != "thinking hard" {
		t.Errorf("ReasoningContent = %q", resp.ReasoningContent)
	}
	if resp.Content != "answer" {
		t.Errorf("Content = %q", resp.Content)
	}
}

func TestChat_AccumulatesToolCalls(t *testing.T) {
	// Concatenates tool_call arguments across 3 chunks.
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{
					"tool_calls": []any{map[string]any{
						"index": 0, "id": "call_123", "type": "function",
						"function": map[string]any{"name": "get_weather", "arguments": ""},
					}},
				}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{
					"tool_calls": []any{map[string]any{
						"index": 0, "function": map[string]any{"arguments": `{"loc":`},
					}},
				}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{
					"tool_calls": []any{map[string]any{
						"index": 0, "function": map[string]any{"arguments": `"SF"}`},
					}},
				}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	resp, err := c.Chat(context.Background(), agent.LLMRequest{Model: "m"})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.FinishReason != llm.FinishToolCalls {
		t.Errorf("FinishReason = %q", resp.FinishReason)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("ToolCalls len = %d", len(resp.ToolCalls))
	}
	tc := resp.ToolCalls[0]
	if tc.ID != "call_123" {
		t.Errorf("ID = %q", tc.ID)
	}
	if tc.Function.Name != "get_weather" {
		t.Errorf("Name = %q", tc.Function.Name)
	}
	if tc.Function.Arguments != `{"loc":"SF"}` {
		t.Errorf("Arguments = %q", tc.Function.Arguments)
	}
}

func TestChat_StreamEndedWithoutDone(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "incomplete"}}},
			}),
			// No finish_reason and no [DONE].
		},
	})
	c := newClient(t, srv)
	_, err := c.Chat(context.Background(), agent.LLMRequest{Model: "m"})
	if err == nil {
		t.Fatal("expected error when stream ends without Done")
	}
	if !strings.Contains(err.Error(), "before completion") {
		t.Errorf("err = %v", err)
	}
}

// ─── Request body assertions ────────────────────────────────────────────────

func TestChatStream_RequestBody_StreamAlwaysTrue(t *testing.T) {
	srv, rec := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	ch, _ := c.ChatStream(context.Background(), agent.LLMRequest{
		Model: "deepseek-chat",
		Messages: []agent.LLMMessage{
			{Role: "system", Content: "s"},
			{Role: "user", Content: "u"},
		},
		MaxTokens:    1024,
		IncludeUsage: true,
	})
	for range ch {
	}

	if rec.Len() != 1 {
		t.Fatalf("calls = %d", rec.Len())
	}
	req := rec.Get(0)
	if req.Method != "POST" {
		t.Errorf("method = %s", req.Method)
	}
	if req.Path != "/chat/completions" {
		t.Errorf("path = %s", req.Path)
	}
	if got := req.Headers.Get("Authorization"); got != "Bearer test-key" {
		t.Errorf("Authorization = %q", got)
	}
	if got := req.Headers.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}

	// Assert that the body contains stream=true + stream_options.include_usage=true.
	var body map[string]any
	if err := json.Unmarshal(req.Body, &body); err != nil {
		t.Fatalf("body unmarshal: %v (raw: %s)", err, req.Body)
	}
	if body["stream"] != true {
		t.Errorf("stream = %v", body["stream"])
	}
	so, ok := body["stream_options"].(map[string]any)
	if !ok || so["include_usage"] != true {
		t.Errorf("stream_options = %+v", body["stream_options"])
	}
	if body["model"] != "deepseek-chat" {
		t.Errorf("model = %v", body["model"])
	}
	if body["max_tokens"] != float64(1024) {
		t.Errorf("max_tokens = %v", body["max_tokens"])
	}
}

func TestChatStream_CustomHeaders(t *testing.T) {
	srv, rec := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv, func(cfg *Config) {
		cfg.Headers = map[string]string{"X-Custom": "value"}
	})

	ch, _ := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	for range ch {
	}

	if got := rec.Get(0).Headers.Get("X-Custom"); got != "value" {
		t.Errorf("X-Custom = %q", got)
	}
}

// ─── Implements agent.LLMClient ──────────────────────────────────────────────

func TestClient_ImplementsLLMClient(t *testing.T) {
	srv, _ := newFakeDeepSeek(t, script{
		SSE: []string{
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"content": "hi"}}},
			}),
			sseChunk(map[string]any{
				"choices": []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
			}),
			"data: [DONE]\n\n",
		},
	})
	c := newClient(t, srv)

	// Call via agent.LLMClient interface.
	var client agent.LLMClient = c
	resp, err := client.Chat(context.Background(), agent.LLMRequest{
		Model:    "m",
		Messages: []agent.LLMMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("Chat via interface: %v", err)
	}
	if resp.Content != "hi" {
		t.Errorf("Content = %q", resp.Content)
	}
}

// ─── Coverage fill-in ────────────────────────────────────────────────────────

func TestParseAPIError_ReadBodyFail(t *testing.T) {
	// Response Body read failed: construct a reader that will error during read.
	// Difficult to simulate with httptest, passing a pre-constructed response directly here.
	r := &http.Response{
		StatusCode: 500,
		Body:       errReader{},
	}
	apiErr := parseAPIError(r)
	if apiErr == nil || apiErr.StatusCode != 500 {
		t.Fatalf("apiErr = %+v", apiErr)
	}
	if !strings.Contains(apiErr.Message, "read body") {
		t.Errorf("Message = %q", apiErr.Message)
	}
}

// errReader returns an error on every Read.
type errReader struct{}

func (errReader) Read(_ []byte) (int, error) { return 0, errors.New("read fail") }
func (errReader) Close() error               { return nil }

func TestTruncate(t *testing.T) {
	long := strings.Repeat("x", 100)
	got := truncate(long, 20)
	if !strings.Contains(got, "truncated") {
		t.Errorf("truncate did not add marker: %q", got)
	}
	if len(got) <= 20 {
		t.Errorf("truncated string length = %d", len(got))
	}

	// short: no truncation.
	short := "hello"
	if got := truncate(short, 20); got != "hello" {
		t.Errorf("short string should not be truncated: %q", got)
	}
}

func TestClient_WithTimeoutMs(t *testing.T) {
	// TimeoutMs is stored as Client.timeout, applied via context in ChatStream.
	c, err := NewClient(Config{APIKey: "k", TimeoutMs: 5000})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if c.timeout != 5*time.Second {
		t.Errorf("timeout = %v", c.timeout)
	}
}

func TestClient_TransportTimeoutIsConfiguredWithoutTotalTimeout(t *testing.T) {
	c, err := NewClient(Config{APIKey: "k", TransportTimeout: 37 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	transport, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T, want *http.Transport", c.http.Transport)
	}
	if transport.ResponseHeaderTimeout != 37*time.Millisecond || transport.TLSHandshakeTimeout != 37*time.Millisecond {
		t.Fatalf("transport timeouts = header %s tls %s", transport.ResponseHeaderTimeout, transport.TLSHandshakeTimeout)
	}
	if c.http.Timeout != 0 {
		t.Fatalf("http client total timeout = %s, want zero", c.http.Timeout)
	}
}

func TestClient_ResponseHeaderTimeoutEndsSilentServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c, err := NewClient(Config{BaseURL: srv.URL, APIKey: "k", TransportTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"}); err == nil {
		t.Fatal("silent response header unexpectedly succeeded")
	} else if time.Since(started) > 5*time.Second {
		t.Fatalf("silent response header took too long: %s", time.Since(started))
	}
}

func TestClient_DefaultDoesNotSetTotalRequestTimeout(t *testing.T) {
	c, err := NewClient(Config{APIKey: "k"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if c.timeout != 0 {
		t.Fatalf("default total timeout = %v, want disabled", c.timeout)
	}
	if c.http.Timeout != 0 {
		t.Fatalf("default HTTP client total timeout = %v, want disabled", c.http.Timeout)
	}
	transport, ok := c.http.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("default transport type = %T, want *http.Transport", c.http.Transport)
	}
	if transport.TLSHandshakeTimeout != 120*time.Second ||
		transport.ResponseHeaderTimeout != 120*time.Second ||
		transport.ExpectContinueTimeout != 120*time.Second {
		t.Fatalf("default transport phase timeouts = tls %s header %s expect %s, want 120s each",
			transport.TLSHandshakeTimeout, transport.ResponseHeaderTimeout, transport.ExpectContinueTimeout)
	}
	if c.streamIdleTimeout != 120*time.Second {
		t.Fatalf("default stream idle timeout = %s, want 120s", c.streamIdleTimeout)
	}
}

func TestChatStream_WithLogger(t *testing.T) {
	// Cover the non-nil logger paths (logStart + logError).
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatalf("new logger: %v", err)
	}
	defer log.Close()

	srv, _ := newFakeDeepSeek(t, script{
		Status: 500,
		Body:   `{"error":{"message":"oops"}}`,
	})

	c := newClient(t, srv, func(cfg *Config) {
		cfg.Log = log
	})

	_, err = c.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	if err == nil {
		t.Error("expected error")
	}
}

// ─── SSE tests ───────────────────────────────────────────────────────────────

func TestSSE_SimpleDataLine(t *testing.T) {
	input := "data: {\"foo\":1}\n\n"
	r := newSSEReader(strings.NewReader(input))

	p, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if p != `{"foo":1}` {
		t.Errorf("payload = %q", p)
	}

	// Subsequent calls should be EOF.
	_, err = r.Next()
	if !errors.Is(err, io.EOF) {
		t.Errorf("want EOF, got %v", err)
	}
}

func TestSSE_MultipleLines(t *testing.T) {
	input := "data: a\n\ndata: b\n\ndata: c\n\n"
	r := newSSEReader(strings.NewReader(input))

	for _, want := range []string{"a", "b", "c"} {
		got, err := r.Next()
		if err != nil {
			t.Fatalf("Next(%s): %v", want, err)
		}
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	_, err := r.Next()
	if !errors.Is(err, io.EOF) {
		t.Errorf("after all lines: want EOF, got %v", err)
	}
}

func TestSSE_CommentLinesSkipped(t *testing.T) {
	input := ": keep-alive\n\n: ping\n\ndata: real\n\n"
	r := newSSEReader(strings.NewReader(input))

	p, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if p != "real" {
		t.Errorf("payload = %q, want real", p)
	}
}

func TestSSEReaderReportsKeepaliveActivity(t *testing.T) {
	var activity int
	r := newSSEReader(strings.NewReader(": keepalive\n\ndata: {\"choices\":[]}\n"), func() { activity++ })
	if _, err := r.Next(); err != nil {
		t.Fatal(err)
	}
	if activity < 3 {
		t.Fatalf("activity callbacks = %d, want callbacks for comment, delimiter, and data", activity)
	}
}

func TestSSE_BlankLinesSkipped(t *testing.T) {
	// Consecutive blank lines (SSE event boundary) should not cause an error.
	input := "\n\n\n\ndata: x\n\n"
	r := newSSEReader(strings.NewReader(input))
	p, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if p != "x" {
		t.Errorf("payload = %q", p)
	}
}

func TestSSE_DoneMarker(t *testing.T) {
	input := "data: first\n\ndata: [DONE]\n\n"
	r := newSSEReader(strings.NewReader(input))

	p, err := r.Next()
	if err != nil {
		t.Fatalf("first Next: %v", err)
	}
	if p != "first" {
		t.Errorf("payload = %q", p)
	}

	_, err = r.Next()
	if !errors.Is(err, errSSEDone) {
		t.Errorf("second Next: want errSSEDone, got %v", err)
	}
}

func TestSSE_DoneMarker_ErrorString(t *testing.T) {
	// Also verify the string representation of the sentinel error.
	got := errSSEDone.Error()
	if !strings.Contains(got, "[DONE]") {
		t.Errorf("errSSEDone.Error = %q", got)
	}
}

func TestSSE_NonDataFieldsIgnored(t *testing.T) {
	// The SSE specification allows event:, id:, retry: fields, which we ignore.
	input := "event: message\nid: 123\nretry: 1000\ndata: real\n\n"
	r := newSSEReader(strings.NewReader(input))
	p, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if p != "real" {
		t.Errorf("payload = %q", p)
	}
}

func TestSSE_DataWithoutSpace(t *testing.T) {
	// "data:xxx" without a space is also valid.
	input := "data:hello\n\n"
	r := newSSEReader(strings.NewReader(input))
	p, err := r.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if p != "hello" {
		t.Errorf("payload = %q", p)
	}
}

func TestSSE_EmptyReader(t *testing.T) {
	r := newSSEReader(strings.NewReader(""))
	_, err := r.Next()
	if !errors.Is(err, io.EOF) {
		t.Errorf("empty reader: want EOF, got %v", err)
	}
}
