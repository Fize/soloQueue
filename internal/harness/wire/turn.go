package wire

import (
	"sync"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

// Turn is the outcome and event sink of one prompt.
type Turn struct {
	mu       sync.Mutex
	sink     func(harness.Event) // nil once detached
	finished bool
	err      error
	res      harness.Result
	done     chan struct{}
}

// NewTurn returns a running turn reporting to sink.
func NewTurn(sink func(harness.Event)) *Turn {
	return &Turn{sink: sink, done: make(chan struct{})}
}

// Emit reports ev unless the turn is over.
func (t *Turn) Emit(ev harness.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sink != nil && !t.finished {
		t.sink(ev)
	}
}

// Finish ends the turn; only the first call counts.
func (t *Turn) Finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.finished {
		t.finished, t.err = true, err
		close(t.done)
	}
}

// Finished reports whether the turn is over.
func (t *Turn) Finished() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.finished
}

// SetWindow records the context window reported by the harness.
func (t *Turn) SetWindow(tokens int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.res.ContextWindow = max(t.res.ContextWindow, tokens)
}

func (t *Turn) detach() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sink = nil
}

func (t *Turn) outcome() (harness.Result, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.res, t.err
}
