package telemetry_test

import (
	"context"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/llm"
)

type delayedLLM struct{}

func (delayedLLM) Chat(context.Context, agent.LLMRequest) (*agent.LLMResponse, error) {
	return nil, nil
}

func (delayedLLM) ChatStream(context.Context, agent.LLMRequest) (<-chan llm.Event, error) {
	ch := make(chan llm.Event)
	go func() {
		defer close(ch)
		time.Sleep(60 * time.Millisecond)
		ch <- llm.Event{Type: llm.EventDelta, ContentDelta: "hi"}
		time.Sleep(40 * time.Millisecond)
		ch <- llm.Event{Type: llm.EventDone, Usage: &llm.Usage{CompletionTokens: 2}}
	}()
	return ch, nil
}

// The Done event handed to the agent carries the same timing the trace stores.
func TestChatStreamDoneCarriesTiming(t *testing.T) {
	tc := telemetry.NewTelemetryClient(delayedLLM{}, nil)
	ch, err := tc.ChatStream(context.Background(), agent.LLMRequest{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	var done llm.Event
	for ev := range ch {
		if ev.Type == llm.EventDone {
			done = ev
		}
	}
	if done.TTFTMs < 50 || done.GenMs < 30 {
		t.Fatalf("timing not carried: ttft=%d gen=%d", done.TTFTMs, done.GenMs)
	}
}
