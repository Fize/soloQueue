package telemetry

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/observability"
)

type observationFake struct{}

func (observationFake) Chat(ctx context.Context, r agent.LLMRequest) (*agent.LLMResponse, error) {
	llm.ReportAttempt(ctx)
	llm.ReportAttempt(ctx)
	llm.ReportInstructions(ctx, "provider-transformed")
	return &agent.LLMResponse{Content: "answer", Usage: llm.Usage{TotalTokens: 12}}, nil
}
func (observationFake) ChatStream(ctx context.Context, r agent.LLMRequest) (<-chan llm.Event, error) {
	llm.ReportAttempt(ctx)
	ch := make(chan llm.Event, 3)
	ch <- llm.Event{Type: llm.EventDelta, ContentDelta: "intermediate"}
	ch <- llm.Event{Type: llm.EventDone, Usage: &llm.Usage{TotalTokens: 5}}
	close(ch)
	return ch, nil
}
func TestCallObservationStableIdentityAndProviderAttempts(t *testing.T) {
	s := observability.ForWorkDir(t.TempDir())
	c := NewTelemetryClient(observationFake{}, nil, s)
	ctx := WithTelemetryMetadata(context.Background(), Metadata{SessionID: "l1", RequestID: "r", AgentID: "instance", UsageType: UsageMemory})
	_, e := c.Chat(ctx, agent.LLMRequest{Model: "m", Messages: []agent.LLMMessage{{Role: "system", Content: "template"}}})
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Request("l1", "r")
	if e != nil || len(r.Calls) != 1 {
		t.Fatalf("%#v %v", r, e)
	}
	call := r.Calls[0]
	if call.AttemptCount != 2 || call.RetryCount != 1 || !call.AttemptsReported || call.TotalTokens != 12 || call.Content != "answer" {
		t.Fatalf("%#v", call)
	}
	p, e := s.CallPrompt("l1", "r", call.CallID)
	if e != nil || p.Instructions != "provider-transformed" {
		t.Fatalf("%#v %v", p, e)
	}
}
func TestStreamingObservationPersistsCompleteChunk(t *testing.T) {
	s := observability.ForWorkDir(t.TempDir())
	c := NewTelemetryClient(observationFake{}, nil, s)
	ctx := WithTelemetryMetadata(context.Background(), Metadata{SessionID: "l1", RequestID: "r"})
	ch, e := c.ChatStream(ctx, agent.LLMRequest{Model: "m"})
	if e != nil {
		t.Fatal(e)
	}
	for range ch {
	}
	deadline := time.Now().Add(time.Second)
	for {
		r, e := s.Request("l1", "r")
		if e != nil {
			t.Fatal(e)
		}
		if len(r.Calls) == 1 && r.Calls[0].Status == StatusSuccess {
			if r.Calls[0].Content != "intermediate" {
				t.Fatal(r)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("call never completed")
		}
	}
}

type terminalGateFake struct{ gate <-chan struct{} }

func (f terminalGateFake) Chat(context.Context, agent.LLMRequest) (*agent.LLMResponse, error) {
	return nil, nil
}
func (f terminalGateFake) ChatStream(ctx context.Context, _ agent.LLMRequest) (<-chan llm.Event, error) {
	ch := make(chan llm.Event)
	go func() {
		defer close(ch)
		select {
		case ch <- llm.Event{Type: llm.EventDelta, ContentDelta: "done"}:
		case <-ctx.Done():
			return
		}
		select {
		case <-f.gate:
		case <-ctx.Done():
			return
		}
		select {
		case ch <- llm.Event{Type: llm.EventDone}:
		case <-ctx.Done():
		}
	}()
	return ch, nil
}
func TestTerminalObservationPrecedesTerminalDelivery(t *testing.T) {
	store := observability.ForWorkDir(t.TempDir())
	gate := make(chan struct{})
	ctx, cancel := context.WithCancel(WithTelemetryMetadata(context.Background(), Metadata{SessionID: "l1", RequestID: "r"}))
	defer cancel()
	client := NewTelemetryClient(terminalGateFake{gate}, nil, store)
	stream, e := client.ChatStream(ctx, agent.LLMRequest{Model: "m"})
	if e != nil {
		t.Fatal(e)
	}
	<-stream
	locked := make(chan struct{})
	release := make(chan struct{})
	guardDone := make(chan struct{})
	go func() {
		defer close(guardDone)
		_ = store.GuardOptional("l1", "r", 0, func(_ observability.Limits, _ bool) error { close(locked); <-release; return nil })
	}()
	<-locked
	close(gate)
	select {
	case event := <-stream:
		t.Errorf("terminal event %v escaped before final observation could be written", event.Type)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	for range stream {
	}
	<-guardDone
	r, e := store.Request("l1", "r")
	if e != nil || len(r.Calls) != 1 || r.Calls[0].Status != "success" {
		t.Fatalf("final observation not ready %#v %v", r, e)
	}
}

type wireObservationFake struct{}

func (wireObservationFake) Chat(ctx context.Context, r agent.LLMRequest) (*agent.LLMResponse, error) {
	llm.ReportRequestBody(ctx, []byte(`{"input":"first"}`))
	llm.ReportRequestBody(ctx, []byte(`{"input":"first"}`))
	llm.ReportRequestBody(ctx, []byte(`{"input":"second"}`))
	llm.ReportInstructions(ctx, "actual system")
	return &agent.LLMResponse{}, nil
}
func (wireObservationFake) ChatStream(context.Context, agent.LLMRequest) (<-chan llm.Event, error) {
	return nil, nil
}
func TestObservationKeepsLogicalRequestAndDistinctWireBodies(t *testing.T) {
	s := observability.ForWorkDir(t.TempDir())
	c := NewTelemetryClient(wireObservationFake{}, nil, s)
	ctx := WithTelemetryMetadata(context.Background(), Metadata{SessionID: "l1", RequestID: "request"})
	_, err := c.Chat(ctx, agent.LLMRequest{Model: "m", Messages: []agent.LLMMessage{{Role: "user", Content: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Request("l1", "request")
	if err != nil || len(r.Calls) != 1 {
		t.Fatalf("request: %+v %v", r, err)
	}
	p, err := s.CallPrompt("l1", "request", r.Calls[0].CallID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(p.LogicalRequest), "hello") || len(p.WireRequests) != 2 || p.Instructions != "actual system" {
		t.Fatalf("prompt: %+v", p)
	}
}

func TestOversizedLogicalRequestMarkedPartial(t *testing.T) {
	store := observability.ForWorkDir(t.TempDir())
	client := NewTelemetryClient(observationFake{}, nil, store)
	ctx := WithTelemetryMetadata(context.Background(), Metadata{SessionID: "l1", RequestID: "large"})
	_, err := client.Chat(ctx, agent.LLMRequest{Model: "m", Messages: []agent.LLMMessage{{Role: "user", Content: strings.Repeat("x", (8<<20)+1)}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := store.Request("l1", "large")
	if err != nil || len(r.Calls) != 1 {
		t.Fatalf("request=%+v err=%v", r, err)
	}
	p, err := store.CallPrompt("l1", "large", r.Calls[0].CallID)
	if err != nil || p.RecordingStatus != "partial" || len(p.LogicalRequest) != 0 {
		t.Fatalf("prompt status=%s logical=%d err=%v", p.RecordingStatus, len(p.LogicalRequest), err)
	}
}

type transformationsFake struct{ raw string }

func (f transformationsFake) Chat(ctx context.Context, _ agent.LLMRequest) (*agent.LLMResponse, error) {
	if f.raw != "" {
		llm.ReportInputTransformations(ctx, []byte(f.raw))
	}
	return &agent.LLMResponse{Content: "answer", Usage: llm.Usage{TotalTokens: 9, ReasoningTokens: 7, ReasoningDetailsReported: true}}, nil
}
func (f transformationsFake) ChatStream(context.Context, agent.LLMRequest) (<-chan llm.Event, error) {
	return nil, nil
}

func TestObservationRecordsReasoningTokensAndInputTransformations(t *testing.T) {
	for name, tc := range map[string]struct{ raw, want string }{
		"reported":  {raw: `[{"reason":"prefix_mismatch"}]`, want: `[{"reason":"prefix_mismatch"}]`},
		"oversized": {raw: `["` + strings.Repeat("x", 70<<10) + `"]`, want: `{"truncated":true}`},
		"absent":    {},
	} {
		t.Run(name, func(t *testing.T) {
			s := observability.ForWorkDir(t.TempDir())
			c := NewTelemetryClient(transformationsFake{raw: tc.raw}, nil, s)
			ctx := WithTelemetryMetadata(context.Background(), Metadata{SessionID: "l1", RequestID: "r"})
			if _, err := c.Chat(ctx, agent.LLMRequest{Model: "m"}); err != nil {
				t.Fatal(err)
			}
			r, err := s.Request("l1", "r")
			if err != nil || len(r.Calls) != 1 {
				t.Fatalf("%#v %v", r, err)
			}
			call := r.Calls[0]
			if call.ReasoningTokens != 7 || string(call.InputTransformations) != tc.want {
				t.Fatalf("reasoning_tokens=%d input_transformations=%s", call.ReasoningTokens, call.InputTransformations)
			}
		})
	}
}
