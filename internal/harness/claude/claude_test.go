package claude

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/claude/claudetest"
)

type recorder struct {
	mu     sync.Mutex
	events []harness.Event
	tool   chan struct{}
	once   sync.Once
}

func newRecorder() *recorder { return &recorder{tool: make(chan struct{})} }

func (r *recorder) sink(ev harness.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	if ev.Kind == harness.EventToolStart {
		r.once.Do(func() { close(r.tool) })
	}
}

// text joins the text of kind, with "|" between steps.
func (r *recorder) text(kind harness.EventKind) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var steps []string
	var cur strings.Builder
	for _, ev := range r.events {
		if ev.Kind == harness.EventStep {
			if cur.Len() > 0 {
				steps = append(steps, cur.String())
			}
			cur.Reset()
		}
		if ev.Kind == kind {
			cur.WriteString(ev.Text)
		}
	}
	if cur.Len() > 0 {
		steps = append(steps, cur.String())
	}
	return strings.Join(steps, "|")
}

func open(t *testing.T, f *claudetest.Fake, spec harness.SessionSpec) harness.Conversation {
	t.Helper()
	spec.Path, spec.WorkDir = f.Path, t.TempDir()
	conv, err := Driver{}.Open(context.Background(), spec, harness.NewProcesses(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conv.Close)
	return conv
}

func prompt(t *testing.T, conv harness.Conversation, text string) *recorder {
	t.Helper()
	r := newRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := conv.Prompt(ctx, harness.Input{Text: text}, r.sink); err != nil {
		t.Fatalf("prompt %q: %v", text, err)
	}
	return r
}

func TestTurnsShareOneProcessAndSession(t *testing.T) {
	f := claudetest.New(t)
	t.Setenv("CLAUDECODE", "1") // must not reach the CLI
	conv := open(t, f, harness.SessionSpec{Model: "opus", Effort: "high", SystemPrompt: "RULES"})
	if got := prompt(t, conv, "one").text(harness.EventText); got != "told: one" {
		t.Fatalf("first reply = %q", got)
	}
	if got := prompt(t, conv, "two").text(harness.EventText); got != "told: one | two" {
		t.Fatalf("second reply = %q", got)
	}
	starts := f.Starts()
	if len(starts) != 1 {
		t.Fatalf("starts = %d, want 1", len(starts))
	}
	for _, want := range []string{"--model opus", "--effort high", "--append-system-prompt RULES", "--permission-mode manual", "--disallowedTools AskUserQuestion"} {
		if !strings.Contains(starts[0], want) {
			t.Errorf("arguments %q lack %q", starts[0], want)
		}
	}
	if strings.Contains(starts[0], "bypassPermissions") || strings.Contains(starts[0], "dangerously") {
		t.Errorf("permissions are bypassed: %q", starts[0])
	}
}

func TestToolCallIsAllowedOnceAndReported(t *testing.T) {
	r := prompt(t, open(t, claudetest.New(t), harness.SessionSpec{}), "TOOL")
	if got := r.text(harness.EventText); got != "let me look |tool finished" {
		t.Fatalf("text = %q", got)
	}
	if got := r.text(harness.EventToolEnd); got != "permission allow" {
		t.Fatalf("tool result = %q", got)
	}
	for _, ev := range r.events {
		if ev.Kind == harness.EventUsage && ev.Usage != (harness.Usage{InputTokens: 155, CachedTokens: 50, OutputTokens: 25}) {
			t.Fatalf("usage = %+v", ev.Usage)
		}
	}
}

func TestBackgroundTaskEndsWithTheLaterAnswer(t *testing.T) {
	r := prompt(t, open(t, claudetest.New(t), harness.SessionSpec{}), "BG")
	if got := r.text(harness.EventText); got != "started|background finished" {
		t.Fatalf("text = %q", got)
	}
}

func TestSubagentOutputIsOnlyActivity(t *testing.T) {
	r := prompt(t, open(t, claudetest.New(t), harness.SessionSpec{}), "SUBAGENT")
	if got := r.text(harness.EventText); got != "done" {
		t.Fatalf("text = %q", got)
	}
}

func TestLargeMessages(t *testing.T) {
	conv := open(t, claudetest.New(t), harness.SessionSpec{})
	if got := len(prompt(t, conv, "LONG").text(harness.EventToolEnd)); got != 300_000 {
		t.Fatalf("tool result length = %d", got)
	}
	long := strings.Repeat("y", 400_000)
	if got := prompt(t, conv, long).text(harness.EventText); !strings.HasSuffix(got, long) {
		t.Fatalf("long prompt was cut: %d bytes", len(got))
	}
}

func TestInterruptStopsTheCommandAndKeepsTheSession(t *testing.T) {
	f := claudetest.New(t)
	conv := open(t, f, harness.SessionSpec{})
	ctx, cancel := context.WithCancel(context.Background())
	r := newRecorder()
	go func() { <-r.tool; f.ChildPID(t); cancel() }()
	if _, err := conv.Prompt(ctx, harness.Input{Text: "HANG"}, r.sink); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	claudetest.WaitGone(t, f.ChildPID(t), 2*time.Second)
	if !conv.Alive() {
		t.Fatal("an interrupted conversation should stay usable")
	}
	if got := prompt(t, conv, "again").text(harness.EventText); got != "told: HANG | again" {
		t.Fatalf("reply after interrupt = %q", got)
	}
}

func TestStoppingAnEndlessBackgroundTaskEndsIt(t *testing.T) {
	f := claudetest.New(t)
	conv := open(t, f, harness.SessionSpec{})
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	if _, err := conv.Prompt(ctx, harness.Input{Text: "BGFOREVER"}, newRecorder().sink); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	claudetest.WaitGone(t, f.ChildPID(t), 2*time.Second)
}

// The CLI ignores the interrupt and SIGTERM; its command has its own group.
func TestStubbornProcessLeavesNothingBehind(t *testing.T) {
	f := claudetest.New(t)
	conv := open(t, f, harness.SessionSpec{})
	ctx, cancel := context.WithCancel(context.Background())
	r := newRecorder()
	go func() { <-r.tool; f.ChildPID(t); time.Sleep(400 * time.Millisecond); cancel() }()
	start := time.Now()
	_, _ = conv.Prompt(ctx, harness.Input{Text: "STUBBORN"}, r.sink)
	claudetest.WaitGone(t, f.ChildPID(t), 2*time.Second)
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("stopping took %s", took)
	}
	if conv.Alive() {
		t.Fatal("conversation should be closed")
	}
}

func TestCrashIsAnErrorAndCleansUp(t *testing.T) {
	f := claudetest.New(t)
	conv := open(t, f, harness.SessionSpec{})
	_, err := conv.Prompt(context.Background(), harness.Input{Text: "CRASH"}, newRecorder().sink)
	if err == nil || !strings.Contains(err.Error(), "ended unexpectedly") {
		t.Fatalf("err = %v", err)
	}
	claudetest.WaitGone(t, f.ChildPID(t), 5*time.Second)
}

func TestFailuresNameTheirReason(t *testing.T) {
	f := claudetest.New(t)
	procs := harness.NewProcesses("")
	_, err := Driver{}.Open(context.Background(), harness.SessionSpec{Path: f.Path, WorkDir: t.TempDir(), ResumeID: "missing"}, procs)
	if !errors.Is(err, harness.ErrResumeRejected) {
		t.Errorf("unknown session: %v", err)
	}
	_, err = Driver{}.Open(context.Background(), harness.SessionSpec{Path: f.Path + "-none", WorkDir: t.TempDir()}, procs)
	var missing *harness.NotInstalledError
	if !errors.As(err, &missing) || !strings.Contains(err.Error(), "harnesses.claude.path") {
		t.Errorf("missing CLI: %v", err)
	}
	_, err = open(t, f, harness.SessionSpec{}).Prompt(context.Background(), harness.Input{Text: "AUTH"}, newRecorder().sink)
	var login *harness.NotLoggedInError
	if !errors.As(err, &login) || !strings.Contains(err.Error(), "claude auth login") {
		t.Errorf("expired login: %v", err)
	}
	t.Setenv("FAKE_CLAUDE_OLD", "1")
	_, err = Driver{}.Open(context.Background(), harness.SessionSpec{Path: f.Path, WorkDir: t.TempDir()}, procs)
	if err == nil || !strings.Contains(err.Error(), "claude update") {
		t.Errorf("old CLI: %v", err)
	}
	_ = os.Unsetenv("FAKE_CLAUDE_OLD")
}
