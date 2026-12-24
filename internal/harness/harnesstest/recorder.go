package harnesstest

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

// Recorder collects the events of a turn.
type Recorder struct {
	mu     sync.Mutex
	events []harness.Event
	once   sync.Once
	// Tool is closed when the first tool call starts.
	Tool chan struct{}
}

// NewRecorder returns an empty recorder.
func NewRecorder() *Recorder { return &Recorder{Tool: make(chan struct{})} }

// Sink records ev.
func (r *Recorder) Sink(ev harness.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	if ev.Kind == harness.EventToolStart {
		r.once.Do(func() { close(r.Tool) })
	}
}

// Of returns the events of one kind.
func (r *Recorder) Of(kind harness.EventKind) []harness.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []harness.Event
	for _, ev := range r.events {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

// Text joins the text of kind, with "|" between steps.
func (r *Recorder) Text(kind harness.EventKind) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var steps []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			steps = append(steps, cur.String())
		}
		cur.Reset()
	}
	for _, ev := range r.events {
		if ev.Kind == harness.EventStep {
			flush()
		}
		if ev.Kind == kind {
			cur.WriteString(ev.Text)
		}
	}
	flush()
	return strings.Join(steps, "|")
}

// Open opens a conversation on the fake CLI.
func (f *Fake) Open(t testing.TB, driver harness.Driver, spec harness.SessionSpec) harness.Conversation {
	t.Helper()
	spec.Path = f.Path
	if spec.WorkDir == "" {
		spec.WorkDir = t.TempDir()
	}
	conv, err := driver.Open(context.Background(), spec, harness.NewProcesses(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conv.Close)
	return conv
}

// Prompt runs one turn that has to succeed.
func Prompt(t testing.TB, conv harness.Conversation, text string) *Recorder {
	t.Helper()
	r := NewRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := conv.Prompt(ctx, harness.Input{Text: text}, r.Sink); err != nil {
		t.Fatalf("prompt %.40q: %v", text, err)
	}
	return r
}
