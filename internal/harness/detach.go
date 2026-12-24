package harness

import (
	"context"
	"sync"
	"time"
)

// cancelReturn bounds how long a stopped turn holds the agent. A session
// replaces an agent that does not return within half a second.
const cancelReturn = 300 * time.Millisecond

// RunDetached runs one turn so that it returns soon after ctx ends, while run
// finishes its cleanup behind it. sink is not called after the return.
func RunDetached(ctx context.Context, sink func(Event), run func(sink func(Event)) (Result, error)) (Result, error) {
	gate := &sinkGate{sink: sink}
	defer gate.close()
	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := run(gate.emit)
		done <- outcome{res, err}
	}()
	select {
	case o := <-done:
		return o.res, o.err
	case <-ctx.Done():
	}
	select {
	case o := <-done:
		return o.res, o.err
	case <-time.After(cancelReturn):
		return Result{}, context.Cause(ctx)
	}
}

// sinkGate stops events of a turn whose caller already returned.
type sinkGate struct {
	mu     sync.Mutex
	sink   func(Event)
	closed bool
}

func (g *sinkGate) emit(ev Event) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.closed {
		g.sink(ev)
	}
}

func (g *sinkGate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
}
