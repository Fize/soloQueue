package agent

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
)

// An L2 leader running as a session's primary agent (AskStreamWithHistory)
// that returns several dynamic-worker delegate calls in one response must run
// them together, as it already does when reached through AskStream. L2
// delegation is synchronous (no WithAlwaysAsyncDelegation), so before the fix
// the history path ran each call inline and call N+1 only started after
// worker N had finished.
func TestHistoryTurn_L2ParallelDelegatesRunConcurrently(t *testing.T) {
	for _, tc := range []struct {
		name     string
		parallel bool
		want     int32 // workers running at the same time
	}{
		{name: "parallel tools", parallel: true, want: 3},
		{name: "serial tools", parallel: false, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const workers = 3
			var running, peak, started atomic.Int32
			allStarted := make(chan struct{})
			var closeOnce sync.Once
			resolver := func(_ context.Context, target, _, _, _, _, _ string) (iface.Locatable, bool, error) {
				return &mockLocatable{askFunc: func(ctx context.Context, _ string) (string, error) {
					now := running.Add(1)
					defer running.Add(-1)
					for {
						old := peak.Load()
						if now <= old || peak.CompareAndSwap(old, now) {
							break
						}
					}
					if started.Add(1) == workers {
						closeOnce.Do(func() { close(allStarted) })
					}
					// Wait for siblings: a serial executor never gets here
					// for the other workers, so give up after a short while.
					select {
					case <-allStarted:
					case <-time.After(300 * time.Millisecond):
					case <-ctx.Done():
						return "", ctx.Err()
					}
					return "done by " + target, nil
				}}, true, nil
			}
			delegate := tools.NewDelegateTool("leader", time.Minute, resolver, nil, nil,
				tools.WorkDirExplicitOrInherited, tools.WithDynamicWorkers())

			workDir := strconv.Quote(t.TempDir())
			var deltas []llm.ToolCallDelta
			for i := 0; i < workers; i++ {
				deltas = append(deltas, llm.ToolCallDelta{
					Index: i,
					ID:    fmt.Sprintf("call_%d", i+1),
					Name:  "delegate",
					Arguments: fmt.Sprintf(`{"target":"worker_w%d","task_name":"part %d","task":"do part %d",`+
						`"dynamic_worker":true,"parallel_tasks":["a","b"],"efficiency_reason":"independent",`+
						`"work_dir":%s}`, i+1, i+1, i+1, workDir),
				})
			}
			fake := &agenttest.FakeLLM{
				ToolCallDeltasByTurn: [][]llm.ToolCallDelta{deltas},
				StreamDeltas:         [][]string{nil, {"all parts done"}},
			}
			leader := NewAgent(Definition{ID: "leader"}, fake, newTestLogger(t),
				WithTools(delegate),
				WithParallelTools(tc.parallel),
				WithPriorityMailbox(),
			)
			if err := leader.Start(context.Background()); err != nil {
				t.Fatalf("Start: %v", err)
			}
			t.Cleanup(func() { _ = leader.Stop(time.Second) })

			cw := ctxwin.NewContextWindow(128000, 2000, 0, ctxwin.NewTokenizer())
			cw.Push(ctxwin.RoleSystem, "you lead a team")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ch, err := leader.AskStreamWithHistory(ctx, cw, "split the work")
			if err != nil {
				t.Fatalf("AskStreamWithHistory: %v", err)
			}
			var done []string
			for ev := range ch {
				switch e := ev.(type) {
				case ToolExecDoneEvent:
					done = append(done, e.CallID)
				case ErrorEvent:
					t.Fatalf("turn error: %v", e.Err)
				}
			}

			if got := started.Load(); got != workers {
				t.Fatalf("workers started = %d, want %d (calls dropped)", got, workers)
			}
			if len(done) != workers {
				t.Fatalf("tool results = %v, want %d", done, workers)
			}
			if got := peak.Load(); got != tc.want {
				t.Fatalf("peak concurrent workers = %d, want %d", got, tc.want)
			}
		})
	}
}
