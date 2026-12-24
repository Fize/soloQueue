package drivers

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
)

// Every harness has to pass the same tests, against a fake CLI that speaks its
// protocol. What differs is listed here.
var traits = map[string]struct {
	permission    string // the answer to the request during TOOL
	login         string // the command named by a missing login
	update        string // the hint for a version that is too old
	stopEndsIt    bool   // stopping a turn has to end the program
	args          []string
	forbiddenArgs []string
}{
	harness.Claude: {permission: "allow", login: "claude auth login", update: "claude update",
		args:          []string{"--model opus", "--effort high", "--append-system-prompt RULES", "--permission-mode manual", "--disallowedTools AskUserQuestion"},
		forbiddenArgs: []string{"bypassPermissions", "dangerously"}},
	harness.Codex: {permission: "allow", login: "codex login", update: "0.178.0", stopEndsIt: true,
		args:          []string{`"model":"opus"`, `"developerInstructions":"RULES"`, `"approvalPolicy":"on-request"`, `"sandbox":"workspace-write"`, `"network_access":true`},
		forbiddenArgs: []string{"danger-full-access", "never"}},
	harness.Pi: {permission: "cancelled", login: "pi auth login", update: "pi update self",
		args:          []string{"--mode rpc", "--model opus", "--thinking high", "--append-system-prompt RULES"},
		forbiddenArgs: []string{"--approve", "--no-session"}},
	harness.OpenCode: {permission: "allow", login: "opencode auth login", update: "opencode upgrade",
		args: []string{"acp session/new model=opus effort=high instructions=RULES"}},
	harness.Agy: {permission: "allow", login: "agy acp --login", update: "agy update",
		args: []string{"acp session/new model=opus thought_level=high instructions=RULES"}},
	harness.CodeBuddy: {permission: "allow", login: "codebuddy", update: "codebuddy update",
		args: []string{"--acp session/new model=opus thought_level=high instructions=RULES"}},
}

// each runs test for every harness with a CLI that has no sessions yet.
func each(t *testing.T, test func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake)) {
	for _, id := range harnesstest.IDs {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			d, err := Lookup(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			test(t, id, d, harnesstest.New(t, id))
		})
	}
}

func sessionID(t *testing.T, r *harnesstest.Recorder) string {
	t.Helper()
	ids := r.Of(harness.EventSession)
	if len(ids) == 0 || ids[0].Text == "" {
		t.Fatal("the turn reported no session id")
	}
	return ids[0].Text
}

func TestTurnsShareOneProcessAndASessionCanBeResumed(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		spec := harness.SessionSpec{Model: "opus", Effort: "high", SystemPrompt: "RULES", WorkDir: t.TempDir()}
		conv := f.Open(t, d, spec)
		first := harnesstest.Prompt(t, conv, "one")
		if got := first.Text(harness.EventText); got != "told: one" {
			t.Fatalf("first reply = %q", got)
		}
		if got := harnesstest.Prompt(t, conv, "two").Text(harness.EventText); got != "told: one | two" {
			t.Fatalf("second reply = %q", got)
		}
		starts := f.Starts()
		if len(starts) != 1 {
			t.Fatalf("starts = %d, want 1", len(starts))
		}
		for _, want := range traits[id].args {
			if !strings.Contains(starts[0], want) {
				t.Errorf("start %q lacks %q", starts[0], want)
			}
		}
		for _, bad := range traits[id].forbiddenArgs {
			if strings.Contains(starts[0], bad) {
				t.Errorf("start %q has %q", starts[0], bad)
			}
		}
		conv.Close()
		if conv.Alive() {
			t.Fatal("a closed conversation is alive")
		}
		spec.ResumeID = sessionID(t, first)
		resumed := harnesstest.Prompt(t, f.Open(t, d, spec), "three")
		if got := resumed.Text(harness.EventText); got != "told: one | two | three" {
			t.Fatalf("reply after resuming = %q", got)
		}
		if got := sessionID(t, resumed); got != spec.ResumeID {
			t.Fatalf("resumed session is %q, want %q", got, spec.ResumeID)
		}
	})
}

func TestToolCallIsReported(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		conv := f.Open(t, d, harness.SessionSpec{})
		r := harnesstest.NewRecorder()
		res, err := conv.Prompt(context.Background(), harness.Input{Text: "TOOL"}, r.Sink)
		if err != nil || res.ContextWindow != 1_000_000 {
			t.Fatalf("result = %+v, %v", res, err)
		}
		if got := r.Text(harness.EventText); got != "let me look |tool finished" {
			t.Fatalf("text = %q", got)
		}
		start, end := r.Of(harness.EventToolStart), r.Of(harness.EventToolEnd)
		if len(start) != 1 || start[0].Name != "Bash" || start[0].Args != `{"command":"ls"}` {
			t.Fatalf("tool start = %+v", start)
		}
		if len(end) != 1 || end[0].CallID != start[0].CallID || end[0].Failed || end[0].Text != "permission "+traits[id].permission {
			t.Fatalf("tool end = %+v", end)
		}
		usage := r.Of(harness.EventUsage)
		if Experimental(id) { // ACP reports once per turn
			if len(usage) != 1 || usage[0].Usage != (harness.Usage{InputTokens: 155, OutputTokens: 25, CacheUnknown: true}) {
				t.Fatalf("usage = %+v", usage)
			}
			return
		}
		if len(usage) != 2 {
			t.Fatalf("usage reports = %d, want one per step", len(usage))
		}
		for _, ev := range usage {
			if ev.Usage != (harness.Usage{InputTokens: 155, CachedTokens: 50, OutputTokens: 25}) {
				t.Fatalf("usage = %+v", ev.Usage)
			}
		}
	})
}

func TestImagesAndLargeMessages(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		conv := f.Open(t, d, harness.SessionSpec{})
		r := harnesstest.NewRecorder()
		in := harness.Input{Text: "look", Images: []harness.Image{{Data: "AAAA", MimeType: "image/png"}}}
		if _, err := conv.Prompt(context.Background(), in, r.Sink); err != nil || r.Text(harness.EventText) != "told: look (+1 image)" {
			t.Fatalf("reply = %q, %v", r.Text(harness.EventText), err)
		}
		if got := len(harnesstest.Prompt(t, conv, "LONG").Text(harness.EventToolEnd)); got != 300_000 {
			t.Fatalf("tool result length = %d", got)
		}
		long := strings.Repeat("y", 400_000)
		if got := harnesstest.Prompt(t, conv, long).Text(harness.EventText); !strings.HasSuffix(got, long) {
			t.Fatalf("long prompt was cut: %d bytes", len(got))
		}
	})
}

func TestStopEndsTheCommandAndKeepsTheSession(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		spec := harness.SessionSpec{WorkDir: t.TempDir()}
		conv := f.Open(t, d, spec)
		ctx, cancel := context.WithCancel(context.Background())
		r := harnesstest.NewRecorder()
		go func() { <-r.Tool; f.ChildPID(t); time.Sleep(400 * time.Millisecond); cancel() }()
		if _, err := conv.Prompt(ctx, harness.Input{Text: "HANG"}, r.Sink); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		harnesstest.WaitGone(t, f.ChildPID(t), 2*time.Second)
		if conv.Alive() == traits[id].stopEndsIt {
			t.Fatalf("alive after a stop = %t", conv.Alive())
		}
		if !conv.Alive() {
			spec.ResumeID = sessionID(t, r)
			conv = f.Open(t, d, spec)
		}
		if got := harnesstest.Prompt(t, conv, "again").Text(harness.EventText); got != "told: HANG | again" {
			t.Fatalf("reply after the stop = %q", got)
		}
	})
}

// The CLI ignores the interrupt and SIGTERM; its command has its own group.
func TestStubbornProcessLeavesNothingBehind(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		conv := f.Open(t, d, harness.SessionSpec{})
		ctx, cancel := context.WithCancel(context.Background())
		r := harnesstest.NewRecorder()
		go func() { <-r.Tool; f.ChildPID(t); time.Sleep(400 * time.Millisecond); cancel() }()
		start := time.Now()
		_, _ = conv.Prompt(ctx, harness.Input{Text: "STUBBORN"}, r.Sink)
		harnesstest.WaitGone(t, f.ChildPID(t), 2*time.Second)
		if took := time.Since(start); took > 15*time.Second {
			t.Fatalf("stopping took %s", took)
		}
		if conv.Alive() {
			t.Fatal("conversation should be closed")
		}
	})
}

func TestCrashIsAnErrorAndCleansUp(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		_, err := f.Open(t, d, harness.SessionSpec{}).Prompt(context.Background(), harness.Input{Text: "CRASH"}, harnesstest.NewRecorder().Sink)
		if err == nil || !strings.Contains(err.Error(), harness.DisplayName(id)+" ended unexpectedly") {
			t.Fatalf("err = %v", err)
		}
		harnesstest.WaitGone(t, f.ChildPID(t), 5*time.Second)
	})
}

func TestFailuresNameTheirReason(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		open := func(spec harness.SessionSpec) error {
			spec.WorkDir = t.TempDir()
			if spec.Path == "" {
				spec.Path = f.Path
			}
			conv, err := d.Open(context.Background(), spec, harness.NewProcesses(""))
			if err == nil {
				conv.Close()
			}
			return err
		}
		if err := open(harness.SessionSpec{ResumeID: "missing"}); !errors.Is(err, harness.ErrResumeRejected) {
			t.Errorf("unknown session: %v", err)
		}
		var missing *harness.NotInstalledError
		if err := open(harness.SessionSpec{Path: f.Path + "-none"}); !errors.As(err, &missing) || !strings.Contains(err.Error(), "Settings > Local Engines") {
			t.Errorf("missing CLI: %v", err)
		}
		_, err := f.Open(t, d, harness.SessionSpec{}).Prompt(context.Background(), harness.Input{Text: "AUTH"}, harnesstest.NewRecorder().Sink)
		var login *harness.NotLoggedInError
		if !errors.As(err, &login) || !strings.Contains(err.Error(), traits[id].login) {
			t.Errorf("expired login: %v", err)
		}
		f.Pretend(t, "old")
		if err := open(harness.SessionSpec{}); err == nil || !strings.Contains(err.Error(), traits[id].update) {
			t.Errorf("old CLI: %v", err)
		}
	})
}

type echoTool struct{}

func (echoTool) Name() string                { return "Echo" }
func (echoTool) Description() string         { return "echo" }
func (echoTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (echoTool) Execute(_ context.Context, args string) (string, error) {
	return "echo " + args, nil
}

func TestSoloQueueToolsAreOffered(t *testing.T) {
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		bridge := mcpbridge.New(f.Path) // the fake CLI also serves as the relay
		defer bridge.Close()
		grant, err := bridge.Grant([]mcpbridge.Tool{echoTool{}})
		if err != nil {
			t.Fatal(err)
		}
		defer grant.Begin(context.Background())()
		conv := f.Open(t, d, harness.SessionSpec{Tools: grant.Server()})
		r := harnesstest.Prompt(t, conv, `CALL Echo {"a":1}`)
		if got := r.Text(harness.EventText); got != `[Echo] echo {"a":1}` {
			t.Fatalf("reply = %q", got)
		}
		if start := r.Of(harness.EventToolStart); start[0].Name != "Echo" {
			t.Fatalf("tool name = %q", start[0].Name)
		}
		for _, start := range f.Starts() {
			if strings.Contains(start, grant.Server().EnvValue) {
				t.Fatal("the secret is visible in the start parameters")
			}
		}
	})
}

func TestEphemeralSessionsAreNotKept(t *testing.T) {
	flags := map[string]string{harness.Claude: "--no-session-persistence", harness.Codex: `"ephemeral":true`, harness.Pi: "--no-session"}
	each(t, func(t *testing.T, id string, d harness.Driver, f *harnesstest.Fake) {
		conv := f.Open(t, d, harness.SessionSpec{Ephemeral: true})
		if id == harness.OpenCode { // it has no such sessions, so they are deleted
			harnesstest.Prompt(t, conv, "one")
			conv.Close()
			if files, _ := filepath.Glob(filepath.Join(f.State, "*.session")); len(files) != 0 {
				t.Fatalf("sessions left: %v", files)
			}
			return
		}
		if id == harness.Agy || id == harness.CodeBuddy { // can open, but cannot delete a temporary session
			harnesstest.Prompt(t, conv, "one")
			conv.Close()
			return
		}
		if start := f.Starts()[0]; !strings.Contains(start, flags[id]) {
			t.Fatalf("start = %q", start)
		}
	})
}

func TestSubagentOutputIsOnlyActivity(t *testing.T) {
	for _, id := range []string{harness.Claude, harness.Codex, harness.OpenCode} {
		t.Run(id, func(t *testing.T) {
			d, _ := Lookup(id, nil)
			r := harnesstest.Prompt(t, harnesstest.New(t, id).Open(t, d, harness.SessionSpec{}), "SUBAGENT")
			if got := r.Text(harness.EventText); got != "done" && got != "started|done" {
				t.Fatalf("text = %q", got)
			}
		})
	}
}

func TestLostModelConnectionDoesNotEndTheTurn(t *testing.T) {
	for _, id := range []string{harness.Codex, harness.Pi} {
		t.Run(id, func(t *testing.T) {
			d, _ := Lookup(id, nil)
			r := harnesstest.Prompt(t, harnesstest.New(t, id).Open(t, d, harness.SessionSpec{}), "RETRY")
			if got := r.Text(harness.EventText); got != "recovered" {
				t.Fatalf("text = %q", got)
			}
		})
	}
}
