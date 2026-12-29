package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/dispatch"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	sqlitedb "github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/slashcmd"
)

// harnessEnv is one work directory whose "dev" team runs on the fake CLI
// of a harness. restart simulates a new SoloQueue process on the same directory.
type harnessEnv struct {
	t       *testing.T
	id      string
	fake    *harnesstest.Fake
	native  *agenttest.FakeLLM
	builder *Builder
	project string
	errands *errand.Store
}

// eachHarness runs test on every harness.
func eachHarness(t *testing.T, test func(t *testing.T, e *harnessEnv)) {
	for _, id := range harnesstest.IDs {
		t.Run(id, func(t *testing.T) { test(t, newHarnessEnvOn(t, id)) })
	}
}

func newHarnessEnv(t *testing.T) *harnessEnv { return newHarnessEnvOn(t, harness.Claude) }

func newHarnessEnvOn(t *testing.T, id string) *harnessEnv {
	t.Helper()
	workDir, cfg, rt := newBuilderRegistryTestHarness(t)
	e := &harnessEnv{t: t, id: id, fake: harnesstest.New(t, id), native: &agenttest.FakeLLM{Responses: []string{"native reply"}}, project: t.TempDir()}
	if err := os.WriteFile(filepath.Join(e.project, "AGENTS.md"), []byte("PROJECT RULES"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.Set(func(s *config.Settings) {
		s.Harnesses = map[string]config.HarnessConfig{id: {Path: e.fake.Path}}
	}); err != nil {
		t.Fatal(err)
	}
	sdb, err := sqlitedb.Open(filepath.Join(workDir, "errands.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sdb.Close() })
	e.errands = errand.NewStore(sdb)
	toolsCfg := tools.Config{ErrandStore: e.errands}
	rt.SetToolsCfg(toolsCfg)
	rt.AgentFactory = agent.NewDefaultFactory(rt.AgentRegistry, e.native, toolsCfg, nil, agent.WithWorkDir(workDir), agent.WithTeamStore(rt.TeamStore))
	rt.Compactor = &countingSessionCompactor{}
	e.builder = NewBuilder(rt, workDir, cfg, false)
	e.selectHarness(&harness.Ref{ID: id, Model: "opus"})
	e.restart()
	t.Cleanup(func() {
		rt.Harnesses.Close()
		rt.HarnessTools.Close()
	})
	return e
}

func (e *harnessEnv) selectHarness(ref *harness.Ref) {
	templates := []agent.AgentTemplate{{ID: "leader", Name: "Lead", Group: "dev", IsLeader: true, SystemPrompt: "TEAM RULES", Harness: ref}}
	e.builder.RT.AllTemplates = templates
	e.builder.RT.AgentFactory.ReplaceTeamCatalog(templates, nil)
}

func (e *harnessEnv) restart() {
	rt := e.builder.RT
	rt.Harnesses.Close()
	rt.HarnessTools.Close()
	rt.Harnesses = harness.NewPool(harness.NewProcesses(filepath.Join(e.builder.WorkDir, "harness")))
	rt.HarnessTools = mcpbridge.New(e.fake.Path) // the fake also serves as the relay
	rt.AgentFactory.ApplyOption(agent.WithHarnessTasks(agent.HarnessTasks{Pool: rt.Harnesses, Bridge: rt.HarnessTools,
		Program: func(string) harness.Program { return harness.Program{Path: e.fake.Path} }}))
}

func (e *harnessEnv) build(id string) *Session {
	e.t.Helper()
	s, err := e.builder.BuildL2(context.Background(), id, "dev", e.project)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { s.DisposeGeneration(time.Second) })
	return s
}

type turnOutcome struct {
	text  string
	done  string
	tools []string
	steps []agent.IterationDoneEvent
	err   error
}

func consume[E iface.AgentEvent](events <-chan E) (o turnOutcome) {
	for ev := range events {
		switch e := any(ev).(type) {
		case agent.ContentDeltaEvent:
			o.text += e.Delta
		case agent.ToolExecDoneEvent:
			o.tools = append(o.tools, e.Name+": "+e.Result)
		case agent.IterationDoneEvent:
			o.steps = append(o.steps, e)
		case agent.DoneEvent:
			o.done = e.Content
		case agent.ErrorEvent:
			o.err = e.Err
		}
	}
	return o
}

func askCtx(id string) context.Context {
	return telemetry.WithTelemetryMetadata(context.Background(), telemetry.Metadata{RequestID: id})
}

func ask(t *testing.T, s *Session, text string) turnOutcome {
	t.Helper()
	events, err := s.AskStream(askCtx("req-"+text), text)
	if err != nil {
		t.Fatalf("ask %q: %v", text, err)
	}
	return consume(events)
}

func (e *harnessEnv) meta(id string) *SessionHarness {
	e.t.Helper()
	m, err := LoadMeta(e.builder.WorkDir, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return m.Harness
}

func acpHarness(id string) bool {
	return id == harness.OpenCode || id == harness.Agy || id == harness.CodeBuddy
}

func roles(s *Session) string {
	var out []string
	for _, m := range s.cw.BuildPayload() {
		out = append(out, m.Role)
	}
	return strings.Join(out, " ")
}

func TestHarnessConversationContinuesAfterRestart(t *testing.T) {
	eachHarness(t, harnessConversationContinuesAfterRestart)
}

func harnessConversationContinuesAfterRestart(t *testing.T, e *harnessEnv) {
	s := e.build("chat")
	if got := ask(t, s, "one"); got.err != nil || got.done != "told: one" {
		t.Fatalf("first turn: %+v", got)
	}
	if got := ask(t, s, "two"); got.done != "told: one | two" {
		t.Fatalf("second turn: %+v", got)
	}
	if n := len(e.fake.Starts()); n != 1 {
		t.Fatalf("CLI starts = %d, want one process for both turns", n)
	}
	first := e.meta("chat")
	if first == nil || first.ExternalSessionID == "" || first.Model != "opus" || first.ContextWindow != 1_000_000 {
		t.Fatalf("meta = %+v", first)
	}
	s.DisposeGeneration(time.Second)
	e.restart()

	s = e.build("chat")
	if got := ask(t, s, "three"); got.err != nil || got.done != "told: one | two | three" {
		t.Fatalf("turn after restart: %+v", got)
	}
	starts := e.fake.Starts()
	if len(starts) != 2 || !strings.Contains(starts[1], first.ExternalSessionID) {
		t.Fatalf("starts = %q", starts)
	}
	prompt := starts[0]
	if e.id == harness.Codex {
		// Codex records JSON-RPC parameters, including escaped Windows paths.
		_, params, ok := strings.Cut(prompt, "thread/start ")
		var start struct{ DeveloperInstructions string }
		if !ok || json.Unmarshal([]byte(params), &start) != nil {
			t.Fatalf("invalid Codex thread start: %q", prompt)
		}
		prompt = start.DeveloperInstructions
	}
	if !strings.Contains(prompt, "TEAM RULES") || strings.Contains(prompt, "Your working directory is") || strings.Contains(starts[0], "PROJECT RULES") || strings.Contains(starts[0], "delegate") {
		t.Fatalf("system prompt: %q", starts[0])
	}
	if got := roles(s); got != "system user assistant user assistant user assistant" {
		t.Fatalf("history = %q", got)
	}
	if e.native.CallCount() != 0 {
		t.Fatalf("native model was called %d times", e.native.CallCount())
	}
}

func TestHarnessToolStepsAreKeptInHistory(t *testing.T) {
	eachHarness(t, harnessToolStepsAreKeptInHistory)
}

func harnessToolStepsAreKeptInHistory(t *testing.T, e *harnessEnv) {
	s := e.build("chat")
	got := ask(t, s, "TOOL")
	if got.err != nil || got.text != "let me look tool finished" || got.done != "tool finished" || len(got.tools) != 1 || !strings.HasPrefix(got.tools[0], "Bash: permission ") {
		t.Fatalf("turn: %+v", got)
	}
	check := func(s *Session) {
		t.Helper()
		if got := roles(s); got != "system user assistant tool assistant" {
			t.Fatalf("history = %q", got)
		}
		call, _ := s.cw.MessageAt(2)
		if call.Content != "let me look " || len(call.ToolCalls) != 1 || call.ToolCalls[0].Function.Name != "Bash" {
			t.Fatalf("assistant step = %+v", call)
		}
	}
	check(s)
	usage := s.UsageSnapshot().Lifetime
	if acpHarness(e.id) { // ACP reports once per turn, without the cached share of a step
		if usage.InputTokens != 155 || usage.OutputTokens != 25 {
			t.Fatalf("usage = %+v", usage)
		}
	} else if usage.InputTokens != 310 || usage.CacheHitTokens != 100 || usage.OutputTokens != 50 {
		t.Fatalf("usage = %+v", usage)
	}
	s.DisposeGeneration(time.Second)
	check(e.build("chat")) // replayed from the timeline
}

func TestHarnessReportsOnlyWhatItCanMeasure(t *testing.T) {
	e := newHarnessEnv(t)
	s := e.build("chat")
	if _, limit, _ := s.cw.TokenUsage(); limit != defaultHarnessWindow {
		t.Fatalf("window before the first turn = %d", limit)
	}
	got := ask(t, s, "SUBAGENT")
	if got.err != nil || len(got.steps) != 2 {
		t.Fatalf("turn: %+v", got)
	}
	for i, step := range got.steps {
		if step.Usage.CompletionTokens == 0 || step.GenMs != 0 {
			t.Fatalf("step %d: want tokens and no generation time: %+v", i, step)
		}
	}
	if _, limit, _ := s.cw.TokenUsage(); limit != 1_000_000 {
		t.Fatalf("window after the first turn = %d", limit)
	}
}

func TestHarnessStopEndsTheCommandAndTheNextTurnWorks(t *testing.T) {
	for _, run := range [][2]string{{harness.Claude, "HANG"}, {harness.Codex, "HANG"}, {harness.Pi, "HANG"}, {harness.OpenCode, "HANG"}, {harness.Claude, "STUBBORN"}} {
		kind := run[1]
		t.Run(run[0]+"/"+kind, func(t *testing.T) {
			e := newHarnessEnvOn(t, run[0])
			s := e.build("chat")
			owner := s.CurrentAgent()
			events, err := s.AskStream(askCtx("stop"), kind)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan turnOutcome, 1)
			go func() { done <- consume(events) }()
			child := e.fake.ChildPID(t)
			time.Sleep(400 * time.Millisecond)
			if err := s.CancelCurrent("stop"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("the turn did not end promptly")
			}
			if got := ask(t, s, "next"); got.err != nil || !strings.HasSuffix(got.done, "next") {
				t.Fatalf("turn after stop: %+v", got)
			}
			harnesstest.WaitGone(t, child, time.Second)
			if s.CurrentAgent() != owner {
				t.Fatal("stopping replaced the agent")
			}
		})
	}
}

func TestHarnessCrashFailsWithoutRunningAgain(t *testing.T) {
	e := newHarnessEnv(t)
	s := e.build("chat")
	got := ask(t, s, "CRASH")
	if got.err == nil || !strings.Contains(got.err.Error(), "ended unexpectedly") {
		t.Fatalf("turn: %+v", got)
	}
	harnesstest.WaitGone(t, e.fake.ChildPID(t), 5*time.Second)
	if n := len(e.fake.Starts()); n != 1 {
		t.Fatalf("CLI starts = %d, want no automatic second run", n)
	}
	if got := roles(s); got != "system user assistant tool" {
		t.Fatalf("history = %q", got)
	}
	if got := ask(t, s, "after"); got.err != nil || got.done != "told: CRASH | after" {
		t.Fatalf("turn after crash: %+v", got)
	}
}

func TestHarnessLostSessionContinuesWithVisibleHistory(t *testing.T) {
	eachHarness(t, harnessLostSessionContinuesWithVisibleHistory)
}

func harnessLostSessionContinuesWithVisibleHistory(t *testing.T, e *harnessEnv) {
	s := e.build("chat")
	ask(t, s, "one")
	old := e.meta("chat").ExternalSessionID
	s.DisposeGeneration(time.Second)
	e.fake.Forget(t)
	s = e.build("chat")
	got := ask(t, s, "two")
	if got.err != nil || !strings.Contains(got.text, "no longer has this conversation") {
		t.Fatalf("turn: %+v", got)
	}
	if !strings.Contains(got.done, "User: one") || !strings.Contains(got.done, "Assistant: told: one") || strings.Count(got.done, "two") != 1 {
		t.Fatalf("the new session was told %q", got.done)
	}
	if now := e.meta("chat").ExternalSessionID; now == "" || now == old {
		t.Fatalf("external session = %q, was %q", now, old)
	}
}

func TestHarnessFollowsClearAndRewind(t *testing.T) {
	e := newHarnessEnv(t)
	s := e.build("chat")
	ask(t, s, "one")
	ask(t, s, "two")
	second, _ := s.cw.MessageAt(3)
	if err := s.Rewind(second.Timestamp); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, s, "three").done; !strings.Contains(got, "User: one") || strings.Contains(got, "two") || !strings.HasSuffix(got, "three") {
		t.Fatalf("after rewind the harness knows %q", got)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, s, "four").done; got != "told: four" {
		t.Fatalf("after clear the harness knows %q", got)
	}
	if got := roles(s); got != "system user assistant" {
		t.Fatalf("history = %q", got)
	}
}

func TestHarnessOwnsModelAndCompaction(t *testing.T) {
	e := newHarnessEnv(t)
	s := e.build("chat")
	if err := s.SetModelSelection(ModelSelection{ProviderID: "p", ModelID: "m"}); !errors.Is(err, ErrHarnessSession) {
		t.Errorf("model selection: %v", err)
	}
	if got := s.ModelCommand("p:m"); !strings.Contains(got, "Claude Code, model opus") {
		t.Errorf("/model: %q", got)
	}
	if _, err := s.AskStream(WithControl(askCtx("compact"), slashcmd.ControlCompact), "/compact"); !errors.Is(err, ErrHarnessSession) {
		t.Errorf("/compact: %v", err)
	}
	for i := 0; i < 40; i++ {
		s.cw.Push(ctxwin.RoleUser, strings.Repeat("filler words ", 2000))
		s.cw.Push(ctxwin.RoleAssistant, "ok")
	}
	if got := ask(t, s, "still fine"); got.err != nil || !strings.HasSuffix(got.done, "still fine") {
		t.Errorf("long conversation: %v", got.err)
	}
	if calls := e.builder.RT.Compactor.(*countingSessionCompactor).calls.Load(); calls != 0 {
		t.Errorf("compactor ran %d times", calls)
	}
}

func TestHarnessQueuedMessageBecomesTheNextTurn(t *testing.T) {
	e := newHarnessEnv(t)
	s := e.build("chat")
	events, err := s.AskStream(askCtx("bg"), "BG")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AskStream(askCtx("queued"), "queued"); !errors.Is(err, ErrQueued) {
		t.Fatalf("second message: %v", err)
	}
	got := consume(events)
	if got.err != nil || got.done != "told: BG | queued" {
		t.Fatalf("turn: %+v", got)
	}
	if got := roles(s); got != "system user assistant tool assistant assistant user assistant" {
		t.Fatalf("history = %q", got)
	}
}

// The engine is chosen when the session is created and never changes.
func TestHarnessChoiceIsPinnedToTheSession(t *testing.T) {
	e := newHarnessEnv(t)
	e.selectHarness(nil)
	native := e.build("old")
	if got := ask(t, native, "hello"); got.done != "native reply" {
		t.Fatalf("native team: %+v", got)
	}
	native.DisposeGeneration(time.Second)

	e.selectHarness(&harness.Ref{ID: "claude"})
	if got := ask(t, e.build("old"), "hello again"); got.done != "native reply" {
		t.Fatalf("existing session switched: %+v", got)
	}
	// Choosing a name or model before the first message does not make it old.
	if err := MergeAndSave(e.builder.WorkDir, "new", func(m *SessionMeta) { m.Group = "dev" }); err != nil {
		t.Fatal(err)
	}
	created := e.build("new")
	if got := ask(t, created, "hi"); got.done != "told: hi" {
		t.Fatalf("new session: %+v", got)
	}
	created.DisposeGeneration(time.Second)
	e.selectHarness(nil)
	if got := ask(t, e.build("new"), "again"); got.done != "told: hi | again" {
		t.Fatalf("harness session switched: %+v", got)
	}

	e.selectHarness(&harness.Ref{ID: "other"})
	if _, err := e.builder.BuildL2(context.Background(), "unsupported", "dev", e.project); err == nil || !strings.Contains(err.Error(), `harness "other" is not supported`) {
		t.Fatalf("unsupported harness: %v", err)
	}
}

// delegate runs task the way L1 does: on an idle agent, or on a new one made
// from a copy of the leader template that is not marked as a leader.
func (e *harnessEnv) delegate(ctx context.Context, a *agent.Agent, task string) turnOutcome {
	e.t.Helper()
	if a == nil {
		tmpl := e.builder.RT.AllTemplates[0]
		tmpl.IsLeader = false
		var err error
		if a, _, err = e.builder.RT.AgentFactory.Create(ctx, tmpl, e.project); err != nil {
			e.t.Fatal(err)
		}
		defer func() {
			_ = a.Stop(time.Second)
			e.builder.RT.AgentRegistry.Unregister(a.InstanceID)
		}()
	}
	events, err := a.AskStream(ctx, task)
	if err != nil {
		e.t.Fatal(err)
	}
	return consume(events)
}

func TestDelegatedTasksUseSessionsOfTheirOwn(t *testing.T) {
	eachHarness(t, delegatedTasksUseSessionsOfTheirOwn)
}

func delegatedTasksUseSessionsOfTheirOwn(t *testing.T, e *harnessEnv) {
	ctx := context.Background()
	s := e.build("chat")
	ask(t, s, "private")

	// L1 may hand a task to the idle agent of a chat.
	for _, a := range []*agent.Agent{s.CurrentAgent(), nil} {
		for _, task := range []string{"first task", "second task"} {
			if got := e.delegate(ctx, a, task); got.err != nil || got.done != "told: "+task {
				t.Fatalf("%s: %+v", task, got)
			}
		}
	}
	if got := ask(t, s, "more").done; got != "told: private | more" {
		t.Fatalf("chat after delegation: %q", got)
	}
	if got := roles(s); got != "system user assistant user assistant" {
		t.Fatalf("history = %q", got)
	}
	ephemeral := map[string]string{harness.Claude: "--no-session-persistence", harness.Codex: `"ephemeral":true`, harness.Pi: "--no-session"}[e.id]
	if acpHarness(e.id) {
		if e.id == harness.OpenCode { // deletes the session of a task instead
			if files, _ := filepath.Glob(filepath.Join(e.fake.State, "*.session")); len(files) != 1 {
				t.Fatalf("external sessions = %v, want only that of the chat", files)
			}
		}
		ephemeral = "delegated one task to you"
	}
	starts := e.fake.Starts()
	if len(starts) != 5 {
		t.Fatalf("CLI starts = %d, want one for the chat and one per task", len(starts))
	}
	for i, start := range starts {
		task := i > 0
		if strings.Contains(start, ephemeral) != task || strings.Contains(start, "delegated one task to you") != task || !strings.Contains(start, "TEAM RULES") {
			t.Fatalf("start %d = %q", i, start)
		}
	}
	if got := e.delegate(ctx, nil, "TOOL"); got.done != "tool finished" || len(got.tools) != 1 {
		t.Fatalf("task with a tool: %+v", got)
	}
	if got := e.delegate(ctx, nil, "AUTH"); got.err == nil || !strings.Contains(got.err.Error(), "is not logged in") {
		t.Fatalf("task without a login: %+v", got)
	}
	if e.native.CallCount() != 0 {
		t.Fatalf("native model was called %d times", e.native.CallCount())
	}
	// A scheduled run stays native, also through a delegation.
	if got := e.delegate(iface.ContextWithCronExecution(ctx), nil, "scheduled"); got.done != "native reply" {
		t.Fatalf("scheduled: %+v", got)
	}
}

func TestStoppingADelegatedTaskEndsItsCommand(t *testing.T) {
	eachHarness(t, stoppingADelegatedTaskEndsItsCommand)
}

func stoppingADelegatedTaskEndsItsCommand(t *testing.T, e *harnessEnv) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan turnOutcome, 1)
	go func() { done <- e.delegate(ctx, nil, "HANG") }()
	pid := e.fake.ChildPID(t)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the task did not stop")
	}
	harnesstest.WaitGone(t, pid, 10*time.Second)
}

func TestErrandIsDoneByTheHarness(t *testing.T) { eachHarness(t, errandIsDoneByTheHarness) }

func errandIsDoneByTheHarness(t *testing.T, e *harnessEnv) {
	ctx := context.Background()
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git(e.project, "init", "-q")
	git(e.project, "add", ".")
	git(e.project, "commit", "-qm", "base")

	store := NewL2SessionStore(e.builder, e.builder.WorkDir, nil)
	t.Cleanup(store.Shutdown)
	worktrees := errand.NewWorktrees(filepath.Join(e.builder.WorkDir, "worktrees"))
	worktrees.SetBeforeRemove(e.builder.RT.Harnesses.StopUnder)
	runner := errand.NewRunner(errand.RunnerOptions{
		Store: e.errands, Host: NewErrandHost(store), Worktrees: worktrees, Tick: 50 * time.Millisecond,
		Repo: func(context.Context, string) (errand.ProjectInfo, error) {
			return errand.ProjectInfo{Path: e.project}, nil
		},
		Settings: func() errand.RunnerSettings {
			return errand.RunnerSettings{Enabled: true, MaxParallel: 2, StallRounds: 2}
		},
	})
	runner.Start()
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		runner.Stop(stop)
	})
	start := func(title, notes string) string {
		t.Helper()
		created, err := e.errands.Create(ctx, errand.CreateInput{Title: title, Notes: notes, ProjectID: "p", TargetTeam: "dev"})
		if err != nil {
			t.Fatal(err)
		}
		if created.Status != errand.StatusTodo {
			if _, err := e.errands.Transition(ctx, created.ID, errand.StatusTodo, errand.ActorUser, ""); err != nil {
				t.Fatal(err)
			}
		}
		return created.ID
	}
	wait := func(id string, want errand.Status) *errand.Errand {
		t.Helper()
		var got *errand.Errand
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			got, _ = e.errands.Get(ctx, id)
			if got != nil && got.Status == want {
				return got
			}
		}
		events, _ := e.errands.ListEvents(ctx, id, 0)
		t.Fatalf("errand is %+v, want %s\n%+v", got, want, events)
		return nil
	}
	body := func(id string) string {
		events, _ := e.errands.ListEvents(ctx, id, 0)
		var out strings.Builder
		for _, ev := range events {
			out.WriteString(string(ev.Kind) + ": " + ev.Body + "\n")
		}
		return out.String()
	}

	// The second report claims to be done; another errand asks a question.
	made := start("Make a file", "COMMIT\nCALL report_errand {\"action\":\"progress\",\"summary\":\"half way\"}\nCALL report_errand {\"action\":\"done\",\"summary\":\"file made\"}")
	asked := start("Unclear", "CALL report_errand {\"action\":\"done\",\"summary\":\"nothing committed\"}\nCALL report_errand {\"action\":\"blocked\",\"summary\":\"which colour?\"}")

	done := wait(made, errand.StatusDone)
	if log := git(e.project, "log", "--format=%s", done.Branch); log != "work\nbase" {
		t.Fatalf("errand branch: %q", log)
	}
	if got := body(made); !strings.Contains(got, "half way") || !strings.Contains(got, "file made") || strings.Contains(got, "colour") {
		t.Fatalf("events:\n%s", got)
	}
	wait(asked, errand.StatusBlocked)
	if got := body(asked); !strings.Contains(got, "which colour?") || !strings.Contains(got, "not accepted") && !strings.Contains(got, errand.DoneRejectedPrefix) || strings.Contains(got, "half way") {
		t.Fatalf("events:\n%s", got)
	}
	if e.native.CallCount() != 0 {
		t.Fatalf("native model was called %d times", e.native.CallCount())
	}
	meta := e.meta(done.SessionID)
	if meta == nil || meta.ID != e.id || meta.ExternalSessionID == "" {
		t.Fatalf("meta = %+v", meta)
	}
	for _, start := range e.fake.Starts() {
		if !strings.Contains(start, "<errand_workspace>") || strings.Contains(start, "- report_errand:") {
			t.Fatalf("errand prompt: %q", start)
		}
		if token := regexp.MustCompile(`[0-9a-f]{64}`).FindString(start); token != "" {
			t.Fatalf("the token is on the command line: %q", start)
		}
	}
	// The next turn after the answer continues the same external session.
	if _, err := e.errands.Transition(ctx, asked, errand.StatusDoing, errand.ActorUser, "answered"); err != nil {
		t.Fatal(err)
	}
	wait(asked, errand.StatusBlocked) // two silent turns
	if got := body(asked); !strings.Contains(got, "no progress reported in 2 consecutive turns") {
		t.Fatalf("events:\n%s", got)
	}
}

func TestErrandToolsAreNotOfferedElsewhere(t *testing.T) {
	e := newHarnessEnv(t)
	s := e.build("chat")
	if got := ask(t, s, `CALL report_errand {"action":"done","summary":"x"}`); !strings.HasPrefix(got.done, "[delegate,inspect_delegation] ") {
		t.Fatalf("a chat was offered tools: %+v", got)
	}
}

// The page asks for the engine while the first message still builds the
// session. A timeline without a recorded harness would mean the native engine.
func TestHarnessIsKnownWhileTheSessionIsBuilt(t *testing.T) {
	e := newHarnessEnv(t)
	selected := &harness.Ref{ID: harness.Claude}
	done, wrong := make(chan struct{}), make(chan string, 1)
	go func() {
		defer close(wrong)
		for {
			select {
			case <-done:
				return
			default:
			}
			if h, err := ResolveHarness(e.builder.WorkDir, "building", selected); err != nil || h == nil {
				wrong <- fmt.Sprintf("harness = %v, %v", h, err)
				return
			}
		}
	}()
	e.build("building")
	close(done)
	if problem, ok := <-wrong; ok {
		t.Fatal(problem)
	}
}

// addTeam adds a team "ops" whose leader runs on ref, or natively.
func (e *harnessEnv) addTeam(ref *harness.Ref) {
	rt := e.builder.RT
	templates := append(slices.Clone(rt.AllTemplates[:1]), agent.AgentTemplate{ID: "ops-lead", Name: "Ops", Group: "ops",
		Description: "runs the servers", IsLeader: true, SystemPrompt: "OPS", Harness: ref},
		agent.AgentTemplate{ID: "member", Name: "Member", Group: "dev"})
	rt.AllTemplates = templates
	rt.AgentFactory.ReplaceTeamCatalog(templates, nil)
}

const askOps = `CALL delegate {"target":"ops-lead","task_name":"check","task":"check it"}`

func TestHarnessAsksAnotherTeam(t *testing.T) { eachHarness(t, harnessAsksAnotherTeam) }

func harnessAsksAnotherTeam(t *testing.T, e *harnessEnv) {
	var models []string
	e.native.Hook = func(req agent.LLMRequest) { models = append(models, req.Model) }
	e.addTeam(nil)
	s := e.build("chat")
	events, err := s.AskStream(askCtx("req"), askOps)
	if err != nil {
		t.Fatal(err)
	}
	var callID, answer string
	for ev := range events {
		switch ev := ev.(type) {
		case agent.ToolExecDoneEvent:
			callID, answer = ev.CallID, ev.Name+": "+ev.Result
		case agent.ErrorEvent:
			t.Fatal(ev.Err)
		}
	}
	if answer != "delegate: [delegate,inspect_delegation] native reply" { // the fake lists the tools first
		t.Fatalf("answer = %q", answer)
	}
	if len(models) != 1 || models[0] == "opus" {
		t.Fatalf("the native team ran on %q", models)
	}
	records := s.dispatchManager.List()
	if len(records) != 1 || records[0].ToolCallID != callID || records[0].Status != dispatch.StatusCompleted || records[0].Kind != dispatch.KindPeerHelp {
		t.Fatalf("records = %+v, call %q", records, callID)
	}
	// A dynamic worker cannot shadow a member.
	if got := ask(t, s, `CALL delegate {"target":"member","task_name":"x","task":"y","dynamic_worker":true}`).done; !strings.Contains(got, "conflicts") {
		t.Fatalf("member: %q", got)
	}
}

func TestTeamsOnHarnessesAskEachOther(t *testing.T) {
	e := newHarnessEnv(t)
	e.addTeam(&harness.Ref{ID: e.id})
	s := e.build("chat")
	if got := ask(t, s, askOps); got.done != "[delegate,inspect_delegation] told: check it" {
		t.Fatalf("answer = %+v", got)
	}
	// Asking back would be a loop.
	back := `CALL delegate {"target":"ops-lead","task_name":"loop","task":"CALL delegate {\"target\":\"leader\",\"task_name\":\"back\",\"task\":\"x\"}"}`
	if got := ask(t, s, back).done; !strings.Contains(got, "cycle") {
		t.Fatalf("loop: %q", got)
	}
	if e.native.CallCount() != 0 {
		t.Fatal("a native model was used")
	}
}

func TestStoppingAHarnessStopsTheTeamItAsked(t *testing.T) {
	e := newHarnessEnv(t)
	e.addTeam(&harness.Ref{ID: e.id})
	s := e.build("chat")
	events, err := s.AskStream(askCtx("req"), `CALL delegate {"target":"ops-lead","task_name":"hang","task":"HANG"}`)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan turnOutcome, 1)
	go func() { done <- consume(events) }()
	pid := e.fake.ChildPID(t)
	if err := s.CancelCurrent("stop"); err != nil {
		t.Fatal(err)
	}
	harnesstest.WaitGone(t, pid, 5*time.Second)
	<-done
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		records := s.dispatchManager.List()
		if len(records) == 1 && records[0].Status != dispatch.StatusRunning {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("records = %+v", records)
		}
	}
}

// setCrossTeam changes the switch of a team while its sessions stay open.
func (e *harnessEnv) setCrossTeam(leader string, on bool) {
	rt := e.builder.RT
	templates := slices.Clone(rt.AllTemplates)
	i := slices.IndexFunc(templates, func(t agent.AgentTemplate) bool { return t.ID == leader })
	ref := templates[i].Harness.Clone()
	ref.WorksWithTeams = &on
	templates[i].Harness = ref
	rt.AllTemplates = templates
	rt.AgentFactory.ReplaceTeamCatalog(templates, nil)
}

func TestCrossTeamSwitchHidesOtherTeamsFromTheHarness(t *testing.T) {
	eachHarness(t, func(t *testing.T, e *harnessEnv) {
		e.addTeam(nil)
		e.setCrossTeam("leader", false)
		s := e.build("chat")
		if got := ask(t, s, askOps).done; !strings.Contains(got, "not a visible target") || strings.Contains(got, "native reply") {
			t.Fatalf("off: %q", got)
		}
		if got := ask(t, s, `CALL delegate {"target":"member","task_name":"member task","task":"review"}`).done; !strings.Contains(got, "native reply") {
			t.Fatalf("member: %q", got)
		}
		external := e.meta("chat").ExternalSessionID
		// The open session follows the switch and keeps its conversation.
		e.setCrossTeam("leader", true)
		if got := ask(t, s, askOps+" ").done; got != "[delegate,inspect_delegation] native reply" {
			t.Fatalf("on: %q", got)
		}
		e.setCrossTeam("leader", false)
		if got := ask(t, s, askOps+"  ").done; !strings.Contains(got, "not a visible target") || strings.Contains(got, "native reply") {
			t.Fatalf("off again: %q", got)
		}
		if got := e.meta("chat").ExternalSessionID; external == "" || got != external {
			t.Fatalf("external session %q became %q", external, got)
		}
	})
}

func TestCrossTeamSwitchHidesTheHarnessFromNativeTeams(t *testing.T) {
	e := newHarnessEnv(t)
	e.selectHarness(nil) // "dev" is native, "ops" runs on the harness
	e.addTeam(&harness.Ref{ID: e.id})
	call := func(args string) []llm.ToolCallDelta {
		return []llm.ToolCallDelta{{Index: 0, ID: "call", Name: "delegate", Arguments: args}}
	}
	const plain = `{"target":"ops-lead","task_name":"check","task":"check it"}`
	const dynamic = `{"target":"ops-lead","task_name":"check","task":"check it","dynamic_worker":true}`
	e.native.ToolCallDeltasByTurn = [][]llm.ToolCallDelta{call(plain), nil, call(plain), nil, call(dynamic), nil, call(plain), nil}
	e.native.StreamDeltas = [][]string{nil, {"ok"}, nil, {"ok"}, nil, {"ok"}, nil, {"ok"}}
	stop, tool := llm.FinishStop, llm.FinishToolCalls
	e.native.FinishByTurn = []llm.FinishReason{tool, stop, tool, stop, tool, stop, tool, stop}
	s := e.build("chat")
	for i, on := range []bool{true, false, false, true} {
		e.setCrossTeam("ops-lead", on)
		got := ask(t, s, fmt.Sprint("turn ", i))
		if got.err != nil || len(got.tools) != 1 {
			t.Fatalf("turn %d: %+v", i, got)
		}
		if asked := strings.Contains(got.tools[0], "told: check it"); asked != on {
			t.Fatalf("turn %d, switch %v: %q", i, on, got.tools)
		}
	}
	if n := len(e.fake.Starts()); n != 2 {
		t.Fatalf("the hidden team was started: %d starts", n)
	}
}

func TestAssistantReachesATeamThatIsHiddenFromOthers(t *testing.T) {
	e := newHarnessEnv(t)
	e.setCrossTeam("leader", false)
	if got := e.delegate(context.Background(), nil, "go").done; !strings.Contains(got, "told: go") {
		t.Fatalf("answer = %q", got)
	}
}

func TestInstructionsForOneTaskReachTheHarness(t *testing.T) {
	e := newHarnessEnv(t)
	tmpl := e.builder.RT.AllTemplates[0]
	tmpl.IsLeader, tmpl.TaskPrompt = false, "ONLY FOR THIS TASK"
	a, _, err := e.builder.RT.AgentFactory.Create(context.Background(), tmpl, e.project)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop(time.Second) })
	e.delegate(context.Background(), a, "go")
	if start := e.fake.Starts()[0]; !strings.Contains(start, "ONLY FOR THIS TASK") || !strings.Contains(start, "TEAM RULES") {
		t.Fatalf("start = %q", start)
	}
}

func TestHarnessSwitchKeepsHistory(t *testing.T) {
	eachHarness(t, func(t *testing.T, e *harnessEnv) {
		s := e.build("switch")
		if got := ask(t, s, "one"); got.err != nil {
			t.Fatal(got.err)
		}
		before := e.meta("switch")
		if err := s.ChangeHarnessModel(harness.Ref{ID: e.id, Model: "big", Effort: "high"}); err != nil {
			t.Fatal(err)
		}
		after := e.meta("switch")
		if after.Model != "big" || after.Effort != "high" || after.ExternalSessionID != before.ExternalSessionID || after.ContextWindow != 0 {
			t.Fatal(after)
		}
		if got := ask(t, s, "two"); got.err != nil || got.done != "told: one | two" {
			t.Fatalf("%+v", got)
		}
		if len(e.fake.Starts()) != 2 || e.meta("switch").PendingSwitch {
			t.Fatal("did not resume with new spec")
		}
	})
}

func TestHarnessSelectionBeforeFirstMessage(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(t, dir)
	info, err := store.Create(t.Context(), "fresh", "dev", "project", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ref := harness.Ref{ID: "codex", Model: "big", Effort: "high"}
	if err := store.ChangeHarnessModel(info.ID, ref); err != nil {
		t.Fatal(err)
	}
	meta, err := LoadMeta(dir, info.ID)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Group != info.Group || meta.ProjectID != info.ProjectID || meta.WorkDir != store.GetEntry(info.ID).WorkDir || meta.CreatedAt.IsZero() {
		t.Fatalf("missing session metadata: %+v", meta)
	}
	if err := newTestStore(t, dir).restoreFromDisk(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveHarness(dir, info.ID, nil)
	if err != nil || got == nil || got.Ref() != ref {
		t.Fatalf("restored choice: %+v, %v", got, err)
	}
}

func TestHarnessRoleRulesAndProjectMember(t *testing.T) {
	e := newHarnessEnv(t)
	e.addTeam(nil)
	e.setCrossTeam("leader", false)
	global := filepath.Join(e.builder.WorkDir, "persona", "global")
	project := filepath.Join(e.project, ".claude", "agents")
	for _, dir := range []string{global, project} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for file, body := range map[string]string{
		filepath.Join(global, "custom.md"):    "GLOBAL POLICY",
		filepath.Join(global, "user.md"):      "PRIVATE PROFILE",
		filepath.Join(global, "learned.md"):   "- ALWAYS VERIFY <!-- id:r1 src:user 2026-10-01 -->",
		filepath.Join(project, "reviewer.md"): "---\nname: reviewer\ndescription: Review changes\n---\nPRIVATE WORKER ROLE",
	} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s := e.build("chat")
	call := `CALL delegate {"target":"reviewer","task_name":"check","task":"review changes"}`
	if got := ask(t, s, call).done; !strings.Contains(got, "native reply") {
		t.Fatal(got)
	}
	start := e.fake.Starts()[0]
	for _, want := range []string{"TEAM RULES", "GLOBAL POLICY", "ALWAYS VERIFY", "Review changes"} {
		if strings.Count(start, want) != 1 {
			t.Errorf("missing or repeated %s", want)
		}
	}
	for _, bad := range []string{"PRIVATE PROFILE", "PRIVATE WORKER ROLE", "src:user", "ops-lead", "Your working directory is"} {
		if strings.Contains(start, bad) {
			t.Errorf("unexpected %s", bad)
		}
	}
	if err := os.Remove(filepath.Join(project, "reviewer.md")); err != nil {
		t.Fatal(err)
	}
	if got := ask(t, s, call+" ").done; !strings.Contains(got, "not a visible target") {
		t.Fatal(got)
	}
}

func TestHarnessDynamicWorkerAndInspection(t *testing.T) {
	e := newHarnessEnv(t)
	s := e.build("chat")
	if got := ask(t, s, `CALL delegate {"target":"review","task_name":"review","task":"review","dynamic_worker":true,"parallel_tasks":["a","b"],"efficiency_reason":"independent"}`).done; !strings.Contains(got, "native reply") {
		t.Fatal(got)
	}
	if got := ask(t, s, `CALL inspect_delegation {"action":"list"}`).done; !strings.Contains(got, "dispatches") {
		t.Fatal(got)
	}
	if got := ask(t, s, `CALL delegate {"target":"review","task_name":"review","task":"review","work_dir":"/"}`).done; !strings.Contains(got, "unknown field") {
		t.Fatal(got)
	}
}

func TestHarnessLeaderCopyDelegatesToMember(t *testing.T) {
	e := newHarnessEnv(t)
	e.addTeam(nil)
	got := e.delegate(context.Background(), nil, `CALL delegate {"target":"member","task_name":"review","task":"review"}`)
	if !strings.Contains(got.done, "native reply") {
		t.Fatalf("%+v", got)
	}
}
