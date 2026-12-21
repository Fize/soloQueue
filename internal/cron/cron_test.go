package cron

import "github.com/xiaobaitu/soloqueue/internal/testfixtures"
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/runwatch"
)

// mockSession implements the Session interface for testing.
type mockSession struct {
	idle             bool
	idleFn           func() bool
	queued           []string
	askStreamFn      func(ctx context.Context, prompt string) (<-chan iface.AgentEvent, error)
	askIsolatedFn    func(ctx context.Context, prompt string) (<-chan iface.AgentEvent, error)
	modelParams      *iface.ModelOverrideParams
	hasNotifyChannel bool
	sendViaChannelFn func(ctx context.Context, text string) error
	sendMediaFn      func(ctx context.Context, media []channel.OutboundMedia) error
}

var errMockSessionBusy = errors.New("mock session busy")

func (m *mockSession) IsSessionBusyError(err error) bool {
	return errors.Is(err, errMockSessionBusy)
}

func (m *mockSession) Idle() bool {
	if m.idleFn != nil {
		return m.idleFn()
	}
	return m.idle
}
func (m *mockSession) QueueMessage(prompt string) { m.queued = append(m.queued, prompt) }
func (m *mockSession) AskStream(ctx context.Context, prompt string) (<-chan iface.AgentEvent, error) {
	if m.askStreamFn != nil {
		return m.askStreamFn(ctx, prompt)
	}
	ch := make(chan iface.AgentEvent)
	close(ch)
	return ch, nil
}
func (m *mockSession) AskIsolated(ctx context.Context, prompt string) (<-chan iface.AgentEvent, error) {
	if m.askIsolatedFn != nil {
		return m.askIsolatedFn(ctx, prompt)
	}
	return m.AskStream(ctx, prompt)
}
func (m *mockSession) AskIsolatedWithModel(ctx context.Context, prompt string, params *iface.ModelOverrideParams) (<-chan iface.AgentEvent, error) {
	m.modelParams = params
	return m.AskStream(ctx, prompt)
}
func (m *mockSession) AskStreamWithModel(ctx context.Context, prompt string, params *iface.ModelOverrideParams) (<-chan iface.AgentEvent, error) {
	m.modelParams = params
	return m.AskStream(ctx, prompt)
}
func (m *mockSession) SendViaChannel(ctx context.Context, text string) error {
	if m.sendViaChannelFn != nil {
		return m.sendViaChannelFn(ctx, text)
	}
	return nil
}
func (m *mockSession) SendMediaViaChannel(ctx context.Context, media []channel.OutboundMedia) error {
	if m.sendMediaFn != nil {
		return m.sendMediaFn(ctx, media)
	}
	return nil
}
func (m *mockSession) HasNotifyChannel() bool { return m.hasNotifyChannel }

type mockSessionManager struct {
	session    Session
	getSession func(ctx context.Context, teamID, taskID string) (Session, bool, func(), error)
}

func (m *mockSessionManager) Session() Session { return m.session }
func (m *mockSessionManager) GetSession(ctx context.Context, teamID, taskID string) (Session, bool, func(), error) {
	if m.getSession != nil {
		return m.getSession(ctx, teamID, taskID)
	}
	return nil, false, nil, nil
}

func newTestScheduler(t *testing.T) *Scheduler {
	t.Helper()
	log, err := logger.System(t.TempDir(), logger.WithConsole(false), logger.WithFile(false))
	if err != nil {
		t.Fatalf("create logger: %v", err)
	}
	t.Cleanup(func() { log.Close() })
	return NewScheduler(nil, &mockSessionManager{}, log)
}

func TestL1CronRunsUseDistinctTemporarySessionsWhilePermanentSessionBusy(t *testing.T) {
	store := openTestDB(t)
	tasks := make([]*Task, 0, 2)
	for _, instruction := range []string{"first", "second"} {
		task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
			Title:       instruction,
			Expression:  "0 19 * * *",
			Instruction: instruction,
			TargetAgent: "L1",
			NextRunAt:   time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatalf("CreateTask(%s): %v", instruction, err)
		}
		tasks = append(tasks, task)
	}

	permanentAsks := atomic.Int32{}
	permanent := &mockSession{idle: false, askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
		permanentAsks.Add(1)
		return nil, errors.New("permanent L1 must not execute cron")
	}}
	started := make(chan string, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	cleaned := make(chan string, 2)
	var sessionsMu sync.Mutex
	sessions := make(map[string]*mockSession)
	mgr := &mockSessionManager{session: permanent}
	mgr.getSession = func(_ context.Context, teamID, taskID string) (Session, bool, func(), error) {
		if teamID != "L1" {
			t.Errorf("GetSession teamID = %q, want L1", teamID)
		}
		temporary := &mockSession{idle: true, askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
			started <- taskID
			<-release
			return successfulCronEvents(taskID), nil
		}}
		sessionsMu.Lock()
		sessions[taskID] = temporary
		sessionsMu.Unlock()
		return temporary, true, func() { cleaned <- taskID }, nil
	}

	s := NewScheduler(store, mgr, nil)
	s.retryDelay = 0
	s.SetWorkDir(t.TempDir())
	for _, task := range tasks {
		go s.executeTask(*task)
	}

	seen := make(map[string]bool)
	for len(seen) < 2 {
		select {
		case taskID := <-started:
			seen[taskID] = true
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("only %d L1 cron runs started concurrently; permanent session busy must not queue them", len(seen))
		}
	}
	if got := permanentAsks.Load(); got != 0 {
		t.Fatalf("permanent L1 Ask count = %d, want 0", got)
	}
	sessionsMu.Lock()
	if len(sessions) != 2 || sessions[tasks[0].ID] == sessions[tasks[1].ID] {
		sessionsMu.Unlock()
		t.Fatalf("temporary sessions = %#v, want one distinct session per task", sessions)
	}
	sessionsMu.Unlock()
	releaseAll()
	for i := 0; i < 2; i++ {
		select {
		case <-cleaned:
		case <-time.After(time.Second):
			t.Fatal("temporary L1 session was not cleaned after execution")
		}
	}
	timelineDirs := make(map[string]bool)
	for _, task := range tasks {
		records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
		if err != nil || len(records) != 1 || records[0].Status != "success" {
			t.Fatalf("task %s history err=%v records=%+v", task.ID, err, records)
		}
		if !strings.Contains(records[0].TimelineDir, filepath.Join("logs", "cron", task.ID)) {
			t.Fatalf("task %s timeline = %q", task.ID, records[0].TimelineDir)
		}
		timelineDirs[records[0].TimelineDir] = true
	}
	if len(timelineDirs) != 2 {
		t.Fatalf("concurrent runs shared timeline: %+v", timelineDirs)
	}
}

func successfulCronEvents(content string) <-chan iface.AgentEvent {
	ch := make(chan iface.AgentEvent, 3)
	args := fmt.Sprintf(`{"content":%q}`, content)
	ch <- &ToolExecStartEvent{CallID: "submit", Name: "SubmitCronResult", Args: args}
	ch <- &ToolExecDoneEvent{CallID: "submit", Name: "SubmitCronResult", Result: args}
	ch <- &testDoneEvent{content: "private Done content"}
	close(ch)
	return ch
}

func TestL1CronToolRetryUsesStatefulSessionAndOneTimeline(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Stateful retry", Expression: "0 8 * * *",
		Instruction: "retry", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var streamCalls, isolatedCalls int
	temporary := &mockSession{
		askStreamFn: func(ctx context.Context, prompt string) (<-chan iface.AgentEvent, error) {
			if !iface.IsCronExecution(ctx) {
				t.Fatal("L1 cron AskStream context is not marked as a cron execution")
			}
			streamCalls++
			if streamCalls == 1 {
				ch := make(chan iface.AgentEvent, 7)
				ch <- &testContentDelta{delta: "first-attempt-before-tool"}
				ch <- &ReasoningDeltaEvent{Delta: "first-attempt-reasoning-before-tool"}
				ch <- &ToolExecStartEvent{CallID: "write", Name: "Write", Args: `{"path":"notes.txt"}`}
				ch <- &ToolExecDoneEvent{CallID: "write", Name: "Write", Result: "saved"}
				ch <- &testContentDelta{delta: "first-attempt-after-tool"}
				ch <- &ReasoningDeltaEvent{Delta: "first-attempt-reasoning-after-tool"}
				ch <- &ErrorEvent{Err: errors.New("interrupted")}
				close(ch)
				return ch, nil
			}
			if prompt != continuationPrompt {
				t.Fatalf("retry prompt = %q, want stateful continuation prompt", prompt)
			}
			return successfulCronEvents("retry succeeded"), nil
		},
		askIsolatedFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
			isolatedCalls++
			return nil, errors.New("L1 cron must use stateful session execution")
		},
	}
	var cleaned atomic.Int32
	manager := &mockSessionManager{session: &mockSession{}, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return temporary, true, func() { cleaned.Add(1) }, nil
	}}
	s := NewScheduler(store, manager, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.executeL1Task(*task)

	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 || records[0].Status != "success" {
		t.Fatalf("history err=%v records=%+v", err, records)
	}
	if streamCalls != 2 || isolatedCalls != 0 || cleaned.Load() != 1 {
		t.Fatalf("stream/isolated/cleanup calls = %d/%d/%d, want 2/0/1", streamCalls, isolatedCalls, cleaned.Load())
	}
	timelineFiles, err := filepath.Glob(filepath.Join(s.workDir, records[0].TimelineDir, "timeline-*.jsonl"))
	if err != nil || len(timelineFiles) == 0 {
		t.Fatalf("timeline files err=%v files=%v", err, timelineFiles)
	}
	var timelineData strings.Builder
	for _, path := range timelineFiles {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		timelineData.Write(data)
	}
	if !strings.Contains(timelineData.String(), `"name":"Write"`) || !strings.Contains(timelineData.String(), `"name":"SubmitCronResult"`) {
		t.Fatalf("one execution timeline does not contain both attempts: %s", timelineData.String())
	}
	if !strings.Contains(timelineData.String(), "[SYSTEM NOTICE] The previous task attempt failed before completion") {
		t.Fatalf("one execution timeline does not record the actual retry prompt: %s", timelineData.String())
	}
	for _, want := range []string{
		"first-attempt-before-tool",
		"first-attempt-reasoning-before-tool",
		"first-attempt-after-tool",
		"first-attempt-reasoning-after-tool",
	} {
		if count := strings.Count(timelineData.String(), want); count != 1 {
			t.Fatalf("one execution timeline contains first-attempt process %q %d times, want exactly once: %s", want, count, timelineData.String())
		}
	}
	if count := strings.Count(timelineData.String(), `"action":"retry"`); count != 1 {
		t.Fatalf("retry boundaries = %d, want one in one execution timeline", count)
	}
	if _, err := os.Stat(filepath.Join(s.workDir, records[0].TimelineDir, "attempts.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("attempts.json must not be created, err=%v", err)
	}
}

func TestL1CronRetriesWholeTaskUpToThreeTimesWithPriorSessionContext(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Task retry budget", Expression: "0 8 * * *",
		Instruction: "continue the task", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	var prompts []string
	var notifications int
	temporary := &mockSession{askStreamFn: func(ctx context.Context, prompt string) (<-chan iface.AgentEvent, error) {
		if !iface.IsCronExecution(ctx) {
			t.Fatal("cron retry context is not marked as a cron execution")
		}
		calls++
		prompts = append(prompts, prompt)
		if calls <= 3 {
			ch := make(chan iface.AgentEvent, 4)
			ch <- &ToolExecStartEvent{CallID: fmt.Sprintf("write-%d", calls), Name: "Write", Args: `{"path":"state.txt"}`}
			ch <- &ToolExecDoneEvent{CallID: fmt.Sprintf("write-%d", calls), Name: "Write", Result: "saved"}
			ch <- &ErrorEvent{Err: fmt.Errorf("attempt %d interrupted", calls)}
			close(ch)
			return ch, nil
		}
		return successfulCronEvents("completed after retry"), nil
	}}
	permanent := &mockSession{sendViaChannelFn: func(context.Context, string) error {
		notifications++
		return nil
	}}
	manager := &mockSessionManager{session: permanent, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return temporary, true, func() {}, nil
	}}
	s := NewScheduler(store, manager, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.executeL1Task(*task)

	if calls != 4 {
		t.Fatalf("attempt count = %d, want initial attempt plus three retries", calls)
	}
	if notifications != 1 {
		t.Fatalf("notifications = %d, want one success notification after final attempt", notifications)
	}
	if len(prompts) != 4 || !strings.Contains(prompts[0], task.Instruction) {
		t.Fatalf("prompts = %#v, want original task followed by three continuation prompts", prompts)
	}
	for i := 1; i < len(prompts); i++ {
		if prompts[i] != continuationPrompt {
			t.Fatalf("retry prompt %d = %q, want continuation prompt carrying prior session context", i, prompts[i])
		}
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 || records[0].Status != "success" {
		t.Fatalf("history err=%v records=%+v", err, records)
	}
}

func TestL1CronRetriesExecutionStartFailureAsTaskAttempt(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Start retry", Expression: "0 8 * * *",
		Instruction: "recover from start failure", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls, notifications int
	temporary := &mockSession{askStreamFn: func(_ context.Context, prompt string) (<-chan iface.AgentEvent, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("temporary provider unavailable")
		}
		if !strings.Contains(prompt, "[ORIGINAL TASK PROMPT]") || !strings.Contains(prompt, "recover from start failure") || !strings.Contains(prompt, continuationPrompt) {
			t.Fatalf("retry prompt = %q, want original task plus continuation prompt", prompt)
		}
		return successfulCronEvents("recovered"), nil
	}}
	permanent := &mockSession{sendViaChannelFn: func(context.Context, string) error {
		notifications++
		return nil
	}}
	s := NewScheduler(store, &mockSessionManager{session: permanent, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return temporary, true, func() {}, nil
	}}, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.executeL1Task(*task)

	if calls != 2 || notifications != 1 {
		t.Fatalf("start-failure retry calls/notifications = %d/%d, want 2/1", calls, notifications)
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 || records[0].Status != "success" {
		t.Fatalf("history err=%v records=%+v", err, records)
	}
}

func TestL1CronRetriesAttemptContextErrors(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, &runwatch.Cause{Code: runwatch.CodeModelTransportStalled}} {
		t.Run(cause.Error(), func(t *testing.T) {
			store := openTestDB(t)
			task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
				Title: "Terminal context error", Expression: "0 8 * * *",
				Instruction: "stop", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			var calls, notifications int
			session := &mockSession{askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
				calls++
				ch := make(chan iface.AgentEvent, 1)
				ch <- &testErrorEvent{err: cause}
				close(ch)
				return ch, nil
			}, sendViaChannelFn: func(context.Context, string) error {
				notifications++
				return nil
			}}
			s := NewScheduler(store, &mockSessionManager{session: session}, nil)
			s.SetWorkDir(t.TempDir())
			s.retryDelay = 0
			s.runL1Task(context.Background(), *task, session)
			if calls != 4 || notifications != 1 {
				t.Fatalf("calls/notifications = %d/%d, want 4/1", calls, notifications)
			}
		})
	}
}

func TestL1CronRetryModelResolutionFailureKeepsLastResolvedModel(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Model retry failure", Expression: "0 8 * * *",
		Instruction: "retry with model", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var resolveCalls, notifications int
	session := &mockSession{askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
		ch := make(chan iface.AgentEvent, 3)
		ch <- &testErrorEvent{err: errors.New("first attempt failed")}
		close(ch)
		return ch, nil
	}, sendViaChannelFn: func(context.Context, string) error {
		notifications++
		return nil
	}}
	s := NewScheduler(store, &mockSessionManager{session: session}, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.SetModelResolver(func(ModelSelection) (ResolvedModel, error) {
		resolveCalls++
		if resolveCalls == 1 {
			return ResolvedModel{Params: iface.ModelOverrideParams{ModelID: "first-model", ProviderID: "first-provider"}}, nil
		}
		return ResolvedModel{}, errors.New("retry model resolution failed")
	})
	s.runL1Task(context.Background(), *task, session)

	if resolveCalls != 4 || notifications != 1 {
		t.Fatalf("resolve calls/notifications = %d/%d, want 4/1", resolveCalls, notifications)
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("history err=%v records=%+v", err, records)
	}
	if records[0].ModelID != "first-model" || records[0].ProviderID != "first-provider" {
		t.Fatalf("last resolved model was not retained: %+v", records[0])
	}
}

func TestL1CronDropsOriginalPromptAfterRetryStarts(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Start then stream retry", Expression: "0 8 * * *",
		Instruction: "resume task", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls int
	var prompts []string
	temporary := &mockSession{askStreamFn: func(_ context.Context, prompt string) (<-chan iface.AgentEvent, error) {
		calls++
		prompts = append(prompts, prompt)
		if calls == 1 {
			return nil, errors.New("temporary provider unavailable")
		}
		ch := make(chan iface.AgentEvent, 3)
		if calls == 2 {
			ch <- &testErrorEvent{err: errors.New("stream interrupted")}
		} else {
			ch <- &ToolExecStartEvent{CallID: "submit", Name: "SubmitCronResult", Args: `{"content":"done"}`}
			ch <- &ToolExecDoneEvent{CallID: "submit", Name: "SubmitCronResult", Result: `{"content":"done"}`}
			ch <- &testDoneEvent{content: "done"}
		}
		close(ch)
		return ch, nil
	}}
	permanent := &mockSession{sendViaChannelFn: func(context.Context, string) error { return nil }}
	s := NewScheduler(store, &mockSessionManager{session: permanent, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return temporary, true, func() {}, nil
	}}, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.executeL1Task(*task)

	if calls != 3 || len(prompts) != 3 {
		t.Fatalf("calls/prompts = %d/%d, want 3/3", calls, len(prompts))
	}
	if !strings.Contains(prompts[1], "[ORIGINAL TASK PROMPT]") || strings.Contains(prompts[2], "[ORIGINAL TASK PROMPT]") {
		t.Fatalf("original prompt markers = %#v, want only first retry to include it", prompts)
	}
}

func TestL1CronUsesPermanentSessionForNotificationsWithoutChangingStatus(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Notify", Expression: "0 8 * * *",
		Instruction: "notify", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	temporary := &mockSession{
		askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
			ch := make(chan iface.AgentEvent, 5)
			ch <- &ToolExecStartEvent{CallID: "file", Name: "SendFile", Args: `{}`}
			ch <- &ToolExecDoneEvent{CallID: "file", Name: "SendFile", Result: `{"status":"success","file_type":"image","file_name":"test.png","url":"https://example.com/test.png"}`}
			ch <- &ToolExecStartEvent{CallID: "submit", Name: "SubmitCronResult", Args: `{"content":"done"}`}
			ch <- &ToolExecDoneEvent{CallID: "submit", Name: "SubmitCronResult", Result: `{"content":"done"}`}
			ch <- &testDoneEvent{content: "private"}
			close(ch)
			return ch, nil
		},
		sendViaChannelFn: func(context.Context, string) error {
			t.Error("temporary L1 sent text notification")
			return nil
		},
		sendMediaFn: func(context.Context, []channel.OutboundMedia) error {
			t.Error("temporary L1 sent media notification")
			return nil
		},
	}
	var textCalls, mediaCalls int
	permanent := &mockSession{
		sendViaChannelFn: func(context.Context, string) error {
			textCalls++
			return errors.New("text delivery unavailable")
		},
		sendMediaFn: func(_ context.Context, media []channel.OutboundMedia) error {
			mediaCalls++
			if len(media) != 1 || media[0].FileName != "test.png" {
				t.Errorf("permanent media = %+v", media)
			}
			return errors.New("media delivery unavailable")
		},
	}
	manager := &mockSessionManager{session: permanent, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return temporary, true, func() {}, nil
	}}
	s := NewScheduler(store, manager, nil)
	s.retryDelay = 0
	s.SetWorkDir(t.TempDir())
	s.executeL1Task(*task)

	if textCalls != 1 || mediaCalls != 1 {
		t.Fatalf("permanent notification calls text/media = %d/%d, want 1/1", textCalls, mediaCalls)
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 || records[0].Status != "success" {
		t.Fatalf("notification failure changed execution status: err=%v records=%+v", err, records)
	}
}

func TestL1CronSessionBuildFailureIsRecordedAndNotified(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Build failure", Expression: "0 8 * * *",
		Instruction: "run", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var notification string
	permanent := &mockSession{sendViaChannelFn: func(_ context.Context, text string) error {
		notification = text
		return nil
	}}
	manager := &mockSessionManager{session: permanent, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return nil, false, nil, errors.New("private builder failure")
	}}
	s := NewScheduler(store, manager, nil)
	s.retryDelay = 0
	s.SetWorkDir(t.TempDir())
	s.executeL1Task(*task)

	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("build failure history err=%v records=%+v", err, records)
	}
	if records[0].TerminalCode != "execution_start_failed" || !strings.Contains(records[0].ErrorMessage, "private builder failure") {
		t.Fatalf("build failure history = %+v", records[0])
	}
	if !strings.Contains(notification, testfixtures.Chinese("cron_test_001")) || strings.Contains(notification, "private builder failure") {
		t.Fatalf("build failure notification = %q", notification)
	}
}

func TestDeliverL2ResultViaChannel_UsesL2WhenConfigured(t *testing.T) {
	s := newTestScheduler(t)
	var l2Messages, l1Messages []string
	l1 := &mockSession{sendViaChannelFn: func(_ context.Context, text string) error {
		l1Messages = append(l1Messages, text)
		return nil
	}}
	l2 := &mockSession{
		hasNotifyChannel: true,
		sendViaChannelFn: func(_ context.Context, text string) error {
			l2Messages = append(l2Messages, text)
			return nil
		},
	}
	s.sessionMgr = &mockSessionManager{session: l1}

	s.deliverL2ResultViaChannel(context.Background(), Task{Notify: true, ID: "task-l2"}, l2, "completed")

	if len(l2Messages) != 1 || l2Messages[0] != "completed" {
		t.Fatalf("L2 messages = %v, want [completed]", l2Messages)
	}
	if len(l1Messages) != 0 {
		t.Fatalf("L1 messages = %v, want none", l1Messages)
	}
}

func TestDeliverL2ResultViaChannel_FallsBackToL1OnlyWithoutL2Channel(t *testing.T) {
	s := newTestScheduler(t)
	var l2Messages, l1Messages []string
	l1 := &mockSession{sendViaChannelFn: func(_ context.Context, text string) error {
		l1Messages = append(l1Messages, text)
		return nil
	}}
	l2 := &mockSession{sendViaChannelFn: func(_ context.Context, text string) error {
		l2Messages = append(l2Messages, text)
		return nil
	}}
	s.sessionMgr = &mockSessionManager{session: l1}

	s.deliverL2ResultViaChannel(context.Background(), Task{Notify: true, ID: "task-fallback"}, l2, "completed")

	if len(l2Messages) != 0 {
		t.Fatalf("L2 messages = %v, want none", l2Messages)
	}
	if len(l1Messages) != 1 || l1Messages[0] != "completed" {
		t.Fatalf("L1 messages = %v, want [completed]", l1Messages)
	}
}

func TestDeliverL2ResultViaChannel_DoesNotFallbackWhenConfiguredSenderFails(t *testing.T) {
	s := newTestScheduler(t)
	var l1Messages []string
	l1 := &mockSession{sendViaChannelFn: func(_ context.Context, text string) error {
		l1Messages = append(l1Messages, text)
		return nil
	}}
	l2 := &mockSession{
		hasNotifyChannel: true,
		sendViaChannelFn: func(context.Context, string) error {
			return errors.New("channel unavailable")
		},
	}
	s.sessionMgr = &mockSessionManager{session: l1}

	s.deliverL2ResultViaChannel(context.Background(), Task{Notify: true, ID: "task-send-failure"}, l2, "completed")

	if len(l1Messages) != 0 {
		t.Fatalf("L1 messages = %v, want none", l1Messages)
	}
}

func TestNextTrigger(t *testing.T) {
	localZone := time.Local
	now := time.Date(2026, 5, 24, 10, 0, 0, 0, localZone)

	tests := []struct {
		expr     string
		from     time.Time
		want     time.Time
		wantOne  bool
		hasError bool
	}{
		{expr: "2026-05-24 15:30:00", from: now, want: time.Date(2026, 5, 24, 15, 30, 0, 0, localZone), wantOne: true},
		{expr: "2026-05-25", from: now, want: time.Date(2026, 5, 25, 0, 0, 0, 0, localZone), wantOne: true},
		{expr: "daily", from: now, want: time.Date(2026, 5, 25, 0, 0, 0, 0, localZone), wantOne: false},
		{expr: "0 8 * * 1", from: now, want: time.Date(2026, 5, 25, 8, 0, 0, 0, localZone), wantOne: false},
		{expr: "invalid expression", from: now, hasError: true},
	}

	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			got, err := NextTrigger(tt.expr, tt.from)
			if (err != nil) != tt.hasError {
				t.Fatalf("NextTrigger() error = %v, hasError = %v", err, tt.hasError)
			}
			if !tt.hasError {
				if !got.Equal(tt.want) {
					t.Errorf("NextTrigger() got = %v, want = %v", got, tt.want)
				}
				if IsOneTimeExpression(tt.expr) != tt.wantOne {
					t.Errorf("IsOneTimeExpression() mismatch")
				}
			}
		})
	}
}

func TestIsL1Target(t *testing.T) {
	tests := []struct {
		task Task
		want bool
	}{
		{Task{TargetAgent: "L1"}, true},
		{Task{TargetAgent: "l1"}, true},
		{Task{TargetAgent: ""}, true},
		{Task{TargetAgent: "engineering"}, false},
		{Task{TargetAgent: "L2"}, false},
	}
	for _, tt := range tests {
		if got := isL1Target(tt.task); got != tt.want {
			t.Errorf("isL1Target(%q) = %v, want %v", tt.task.TargetAgent, got, tt.want)
		}
	}
}

func TestClaimOneTimeRunDeduplicatesSameSchedule(t *testing.T) {
	s := newTestScheduler(t)
	task := Task{Notify: true,
		ID:         "one-time-task",
		Expression: "2026-07-22 19:21:00",
		NextRunAt:  time.Date(2026, 7, 22, 19, 21, 0, 0, time.Local),
	}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.claimOneTimeRun(task) {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := accepted.Load(); got != 1 {
		t.Fatalf("accepted triggers = %d, want exactly 1", got)
	}

	task.NextRunAt = task.NextRunAt.Add(time.Minute)
	if !s.claimOneTimeRun(task) {
		t.Fatal("updated scheduled instant should be accepted")
	}
}

func TestOneTimeClaimErrorRearmsSameInstantExactlyOnce(t *testing.T) {
	for _, target := range []string{"L1", "engineering"} {
		t.Run(target, func(t *testing.T) {
			store := openTestDB(t)
			runAt := time.Now().Add(-time.Second).Truncate(time.Second)
			task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
				Title: "transient claim", Expression: runAt.Format("2006-01-02 15:04:05"), Instruction: "retry claim",
				TargetAgent: target, NextRunAt: runAt,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.ExecContext(context.Background(), `
				CREATE TRIGGER fail_transient_one_time_claim
				BEFORE UPDATE OF status ON scheduled_tasks
				WHEN NEW.id = '`+task.ID+`' AND NEW.status = 'running'
				BEGIN SELECT RAISE(ABORT, 'transient claim failure'); END;
			`); err != nil {
				t.Fatal(err)
			}

			var asks atomic.Int32
			sess := &mockSession{idle: true, askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
				asks.Add(1)
				return successfulCronEvents("done"), nil
			}}
			mgr := &mockSessionManager{session: sess, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
				return sess, false, nil, nil
			}}
			s := NewScheduler(store, mgr, nil)
			s.retryDelay = 0
			s.SetWorkDir(t.TempDir())
			t.Cleanup(s.Stop)

			s.executeTask(*task)
			if got := asks.Load(); got != 0 {
				t.Fatalf("asks after failed claim = %d, want 0", got)
			}
			if _, err := store.db.ExecContext(context.Background(), `DROP TRIGGER fail_transient_one_time_claim`); err != nil {
				t.Fatal(err)
			}

			deadline := time.Now().Add(2 * time.Second)
			for asks.Load() == 0 && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if got := asks.Load(); got != 1 {
				t.Fatalf("asks after transient claim recovery = %d, want 1", got)
			}
			time.Sleep(100 * time.Millisecond)
			if got := asks.Load(); got != 1 {
				t.Fatalf("same scheduled instant executed %d times, want exactly once", got)
			}
		})
	}
}

func TestStaleOneTimeClaimErrorCannotResurrectAfterScheduleChange(t *testing.T) {
	for _, change := range []string{"update", "delete"} {
		t.Run(change, func(t *testing.T) {
			store := openTestDB(t)
			oldRunAt := time.Now().Add(-time.Second).Truncate(time.Second)
			oldTask, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
				Title: "old generation", Expression: oldRunAt.Format("2006-01-02 15:04:05"), Instruction: "OLD_INSTRUCTION_MUST_NOT_RUN",
				TargetAgent: "L1", NextRunAt: oldRunAt,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.ExecContext(context.Background(), `
				CREATE TRIGGER fail_stale_one_time_claim
				BEFORE UPDATE OF status ON scheduled_tasks
				WHEN NEW.id = '`+oldTask.ID+`' AND NEW.status = 'running'
				BEGIN SELECT RAISE(ABORT, 'stale claim failure'); END;
			`); err != nil {
				t.Fatal(err)
			}

			var promptsMu sync.Mutex
			var prompts []string
			sess := &mockSession{idle: true, askStreamFn: func(_ context.Context, prompt string) (<-chan iface.AgentEvent, error) {
				promptsMu.Lock()
				prompts = append(prompts, prompt)
				promptsMu.Unlock()
				ch := make(chan iface.AgentEvent)
				close(ch)
				return ch, nil
			}}
			s := NewScheduler(store, &mockSessionManager{session: sess}, nil)
			s.retryDelay = 0
			s.SetWorkDir(t.TempDir())
			t.Cleanup(s.Stop)

			// Hold the DB claim boundary until the old callback has consumed its
			// in-memory one-time marker, then mutate the schedule generation.
			store.mu.Lock()
			oldDone := make(chan struct{})
			go func() {
				s.executeTask(*oldTask)
				close(oldDone)
			}()
			key := oldTask.NextRunAt.UTC().Format(time.RFC3339Nano)
			deadline := time.Now().Add(time.Second)
			for {
				s.mu.Lock()
				claimed := s.oneTimeRuns[oldTask.ID] == key
				s.mu.Unlock()
				if claimed {
					break
				}
				if time.Now().After(deadline) {
					store.mu.Unlock()
					t.Fatal("old callback did not reach DB claim boundary")
				}
				time.Sleep(time.Millisecond)
			}

			var updatedTimer *time.Timer
			if change == "update" {
				newTask := *oldTask
				newTask.Instruction = "NEW_INSTRUCTION"
				newTask.NextRunAt = time.Now().Add(time.Hour)
				newTask.Expression = newTask.NextRunAt.Format("2006-01-02 15:04:05")
				s.Schedule(newTask)
				s.mu.Lock()
				updatedTimer = s.timers[oldTask.ID]
				s.mu.Unlock()
				if updatedTimer == nil {
					store.mu.Unlock()
					t.Fatal("updated schedule did not retain its timer")
				}
			} else {
				s.Unschedule(oldTask.ID)
			}
			store.mu.Unlock()
			select {
			case <-oldDone:
			case <-time.After(time.Second):
				t.Fatal("old claim did not return")
			}
			if _, err := store.db.ExecContext(context.Background(), `DROP TRIGGER fail_stale_one_time_claim`); err != nil {
				t.Fatal(err)
			}

			time.Sleep(oneTimeClaimRetryDelay + 100*time.Millisecond)
			promptsMu.Lock()
			gotPrompts := append([]string(nil), prompts...)
			promptsMu.Unlock()
			if len(gotPrompts) != 0 {
				t.Fatalf("stale generation executed after %s: %q", change, gotPrompts)
			}
			s.mu.Lock()
			currentTimer := s.timers[oldTask.ID]
			s.mu.Unlock()
			if change == "update" && currentTimer != updatedTimer {
				t.Fatal("old claim error replaced the updated schedule timer")
			}
			if change == "delete" && currentTimer != nil {
				t.Fatal("old claim error resurrected a deleted schedule")
			}
		})
	}
}

func TestOneTimeClaimRejectedDoesNotRetry(t *testing.T) {
	store := openTestDB(t)
	runAt := time.Now().Add(-time.Second).Truncate(time.Second)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "already owned", Expression: runAt.Format("2006-01-02 15:04:05"), Instruction: "must not retry",
		TargetAgent: "L1", NextRunAt: runAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := store.ClaimTask(context.Background(), task.ID); err != nil || !claimed {
		t.Fatalf("external claim = %v, %v", claimed, err)
	}
	var asks atomic.Int32
	sess := &mockSession{idle: true, askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
		asks.Add(1)
		ch := make(chan iface.AgentEvent)
		close(ch)
		return ch, nil
	}}
	s := NewScheduler(store, &mockSessionManager{session: sess}, nil)
	s.retryDelay = 0
	t.Cleanup(s.Stop)

	s.executeTask(*task)
	time.Sleep(oneTimeClaimRetryDelay + 100*time.Millisecond)
	if got := asks.Load(); got != 0 {
		t.Fatalf("claimed=false path executed %d times, want 0", got)
	}
	s.mu.Lock()
	timer := s.timers[task.ID]
	s.mu.Unlock()
	if timer != nil {
		t.Fatal("claimed=false path incorrectly scheduled a retry")
	}
}

func TestDrainEvents(t *testing.T) {
	ch := make(chan iface.AgentEvent)
	close(ch)
	content, media := drainEvents(ch)
	if content != "" {
		t.Errorf("drainEvents on empty channel got content = %q", content)
	}
	if len(media) != 0 {
		t.Errorf("drainEvents on empty channel got %d media", len(media))
	}
}

func TestBuildCronPrompt(t *testing.T) {
	task := Task{Notify: true, ID: "task-1", Title: "Health check", Instruction: "Check health status"}
	prompt := buildCronPrompt(task)
	for _, want := range []string{
		"<TASK_INSTRUCTION>\nCheck health status\n</TASK_INSTRUCTION>",
		"<FINAL_OUTPUT_CONTRACT>",
		"Call SubmitCronResult exactly once",
		"only tool call in the final model response",
		"SubmitCronResult transport contract below is mandatory",
		"task instruction and applicable Skill still define the business content, format, layout, and artifact production",
		"Pass only \"content\" and optional \"artifacts\"",
		"task instruction and applicable Skill define the business format",
		"Do not put final business content in ordinary assistant text",
		"Escape double quotes, newlines, and backslashes",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("buildCronPrompt missing %q:\n%s", want, prompt)
		}
	}
	for _, forbidden := range []string{`"version"`, `"status"`, `"task_id"`, `"error"`, `"summary"`, `"sections"`, "previous report", "Section title", "overrides any output-format request inside the instruction"} {
		if strings.Contains(prompt, forbidden) {
			t.Errorf("buildCronPrompt must not ask the model for %q:\n%s", forbidden, prompt)
		}
	}
	if !strings.Contains(continuationPrompt, "SubmitCronResult") {
		t.Fatalf("retry continuation prompt must retain final output contract: %s", continuationPrompt)
	}
}

func TestNormalizeCronResult(t *testing.T) {
	task := Task{Notify: true, ID: "task-1", Title: "Scheduled task"}
	now := time.Date(2026, 8, 19, 15, 30, 0, 0, time.Local)

	t.Run("opaque content and artifacts become generic success envelope", func(t *testing.T) {
		raw := testfixtures.Chinese("cron_test_002")
		result, err := normalizeCronResult(task, "run-1", raw, now)
		if err != nil {
			t.Fatalf("normalizeCronResult returned error: %v", err)
		}
		if result.Version != "v1" || result.TaskID != task.ID || result.RunID != "run-1" || result.Title != task.Title {
			t.Fatalf("project-owned fields not populated: %+v", result)
		}
		if result.Status != "success" || result.Error != nil || result.Content != testfixtures.Chinese("cron_test_003") || len(result.Artifacts) != 1 || result.Artifacts[0].Name != testfixtures.Chinese("cron_test_004") || result.Artifacts[0].Ref != "reports/result.md" {
			t.Fatalf("unexpected success result: %+v", result)
		}
		if result.GeneratedAt != now.Format(time.RFC3339) {
			t.Fatalf("GeneratedAt = %q, want %q", result.GeneratedAt, now.Format(time.RFC3339))
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"version", "task_id", "run_id", "title", "status", "content", "artifacts", "error", "generated_at"} {
			if _, ok := fields[field]; !ok {
				t.Fatalf("generic envelope missing %q: %s", field, encoded)
			}
		}
		if len(fields) != 9 || fields["summary"] != nil || fields["sections"] != nil {
			t.Fatalf("generic envelope contains report-specific fields: %s", encoded)
		}
	})

	t.Run("artifact-only payload becomes success", func(t *testing.T) {
		result, err := normalizeCronResult(task, "run-artifact", testfixtures.Chinese("cron_test_005"), now)
		if err != nil || result.Status != "success" || result.Content != "" || len(result.Artifacts) != 1 {
			t.Fatalf("unexpected artifact-only result=%+v err=%v", result, err)
		}
	})

	for _, tt := range []struct {
		name string
		raw  string
	}{
		{name: "legacy report fields", raw: `{"summary":"legacy","sections":[]}`},
		{name: "trailing JSON", raw: `{"content":"ok"} {}`},
		{name: "empty object", raw: `{}`},
		{name: "null content", raw: `{"content":null,"artifacts":[{"name":"n","ref":"r"}]}`},
		{name: "null artifacts", raw: `{"content":"ok","artifacts":null}`},
		{name: "blank artifact name", raw: `{"artifacts":[{"name":" ","ref":"r"}]}`},
	} {
		t.Run("strict rejection: "+tt.name, func(t *testing.T) {
			result, err := normalizeCronResult(task, "run-invalid", tt.raw, now)
			if err == nil || result.Status != "partial" || result.Error == nil || !strings.HasPrefix(*result.Error, "invalid_structured_output:") {
				t.Fatalf("invalid generic payload result=%+v err=%v", result, err)
			}
			if strings.Contains(formatCronResult(result), tt.raw) {
				t.Fatalf("invalid raw payload leaked through formatter: %q", formatCronResult(result))
			}
		})
	}

	t.Run("malformed non-empty payload becomes safe partial", func(t *testing.T) {
		raw := testfixtures.Chinese("cron_test_006")
		result, err := normalizeCronResult(task, "run-2", raw, now)
		if err == nil || !strings.Contains(err.Error(), "decode final output") {
			t.Fatalf("expected strict parse error, got %v", err)
		}
		if result.Status != "partial" || result.Content == "" || result.Content == raw || len(result.Artifacts) != 0 || result.Error == nil || !strings.HasPrefix(*result.Error, "invalid_structured_output:") {
			t.Fatalf("unexpected partial result: %+v", result)
		}
		formatted := formatCronResult(result)
		for _, forbidden := range []string{raw, testfixtures.Chinese("cron_test_007"), "invalid_structured_output", "decode final output"} {
			if strings.Contains(formatted, forbidden) {
				t.Fatalf("private malformed output or diagnostic leaked into formatted result: %q", formatted)
			}
		}
		if !strings.Contains(formatted, testfixtures.Chinese("cron_test_008")) || !strings.Contains(formatted, result.Content) {
			t.Fatalf("safe partial wrapper missing: %q", formatted)
		}
	})

	t.Run("empty final output becomes failed", func(t *testing.T) {
		result, err := normalizeCronResult(task, "run-3", "  \n", now)
		if err == nil || result.Status != "failed" || result.Error == nil || !strings.HasPrefix(*result.Error, "empty_structured_output:") {
			t.Fatalf("unexpected empty-output result=%+v err=%v", result, err)
		}
	})
}

func TestParseSendFileMedia(t *testing.T) {
	raw := `{"status":"success","file_type":"image","file_name":"test.png","url":"https://example.com/img.png"}`
	result := parseSendFileMedia(raw)
	if result == nil {
		t.Fatal("parseSendFileMedia returned nil")
	}
	if result.Kind != channel.MediaImage {
		t.Errorf("Kind = %q, want image", result.Kind)
	}

	if parseSendFileMedia("not json") != nil {
		t.Error("parseSendFileMedia should return nil for invalid JSON")
	}
}

func TestBuildTaskPrompt(t *testing.T) {
	s := newTestScheduler(t)

	task := Task{Notify: true, ID: "t1", Instruction: "Do something important"}
	prompt := s.buildTaskPrompt(task)
	if prompt == "" {
		t.Error("buildTaskPrompt returned empty string")
	}
	if strings.Contains(prompt, "<recalled_memories>") {
		t.Error("buildTaskPrompt must not inject recalled memories")
	}
}

func TestBuildCronContext(t *testing.T) {
	s := newTestScheduler(t)
	task := Task{Notify: true, ID: "t1"}
	ctx := s.buildCronContext(context.Background(), task, "run-1")
	if ctx == nil {
		t.Error("buildCronContext returned nil")
	}
	if !iface.IsCronExecution(ctx) {
		t.Error("buildCronContext did not mark the context as a cron execution")
	}
}

func TestScheduler_NewAndInit(t *testing.T) {
	s := newTestScheduler(t)
	if s == nil {
		t.Fatal("NewScheduler returned nil")
	}
	if s.entries == nil || s.timers == nil {
		t.Error("maps not initialized")
	}
}

func TestSchedulerAskWithTaskModel(t *testing.T) {
	s := newTestScheduler(t)
	var got ModelSelection
	s.SetModelResolver(func(sel ModelSelection) (ResolvedModel, error) {
		got = sel
		return ResolvedModel{
			Params: iface.ModelOverrideParams{ModelID: "api-model", ProviderID: sel.ProviderID, ReasoningEffort: sel.ReasoningEffort},
		}, nil
	})
	sess := &mockSession{}
	task := Task{Notify: true, ID: "t1", Title: "Health check", Instruction: "check", ProviderID: "p", ModelID: "m", ReasoningEffort: "high"}
	_, ch, err := s.askWithTaskModel(context.Background(), task, sess)
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	if got != (ModelSelection{ProviderID: "p", ModelID: "m", ReasoningEffort: "high"}) {
		t.Fatalf("resolver received %+v", got)
	}
	if sess.modelParams == nil || sess.modelParams.ModelID != "api-model" || sess.modelParams.ReasoningEffort != "high" || sess.modelParams.TaskType != "" {
		t.Fatalf("unexpected model params: %+v", sess.modelParams)
	}
}

func TestL1CronUnavailableModelFailsWithoutRetry(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Missing model", Model: ModelSelection{ProviderID: "p", ModelID: "gone"}, Expression: "0 8 * * *",
		Instruction: "run", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	session := &mockSession{}
	s := NewScheduler(store, &mockSessionManager{session: session}, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	var resolveCalls int
	s.SetModelResolver(func(ModelSelection) (ResolvedModel, error) {
		resolveCalls++
		return ResolvedModel{}, fmt.Errorf("%w: model p:gone is not enabled", ErrModelUnavailable)
	})
	s.runL1Task(context.Background(), *task, session)

	if resolveCalls != 1 {
		t.Fatalf("resolve calls = %d, want 1 (no retry)", resolveCalls)
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("history err=%v records=%+v", err, records)
	}
	if records[0].Status != "failed" || records[0].TerminalCode != "model_unavailable" {
		t.Fatalf("unexpected record: %+v", records[0])
	}
}

func TestModelSelectionNormalize(t *testing.T) {
	got := ModelSelection{ProviderID: " p ", ModelID: " m ", ReasoningEffort: " HIGH "}.Normalize()
	if got != (ModelSelection{ProviderID: "p", ModelID: "m", ReasoningEffort: "high"}) {
		t.Fatalf("Normalize = %+v", got)
	}
	// Without a model the provider is dropped but the effort overrides the default effort.
	if got := (ModelSelection{ProviderID: "p", ReasoningEffort: "high"}).Normalize(); !got.IsDefault() || got != (ModelSelection{ReasoningEffort: "high"}) {
		t.Fatalf("selection without model = %+v", got)
	}
}

func TestStoreRoundTripsModelSelection(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	task, err := store.CreateTask(ctx, CreateTaskInput{Notify: new(true),
		Title: "Model", Model: ModelSelection{ProviderID: "p", ModelID: "m", ReasoningEffort: "max"},
		Expression: "0 8 * * *", Instruction: "run", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := store.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ModelSelection() != (ModelSelection{ProviderID: "p", ModelID: "m", ReasoningEffort: "max"}) {
		t.Fatalf("loaded selection = %+v", loaded.ModelSelection())
	}
	loaded.SetModelSelection(ModelSelection{})
	if err := store.UpdateTask(ctx, loaded); err != nil {
		t.Fatal(err)
	}
	reloaded, err := store.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.ModelSelection().IsDefault() || reloaded.ReasoningEffort != "" {
		t.Fatalf("selection not cleared: %+v", reloaded.ModelSelection())
	}
}

func TestValidateModelSelection(t *testing.T) {
	s := newTestScheduler(t)
	if got, err := s.ValidateModelSelection(ModelSelection{ModelID: " "}); err != nil || !got.IsDefault() {
		t.Fatalf("default selection: %+v, %v", got, err)
	}
	s.SetModelValidator(func(sel ModelSelection) (ModelSelection, error) {
		if sel.ModelID != "ok" {
			return ModelSelection{}, errors.New("model not enabled")
		}
		return sel, nil
	})
	if _, err := s.ValidateModelSelection(ModelSelection{ProviderID: "p", ModelID: "bad"}); err == nil {
		t.Fatal("expected validator error")
	}
	if got, err := s.ValidateModelSelection(ModelSelection{ProviderID: "p", ModelID: "ok", ReasoningEffort: "High"}); err != nil || got.ReasoningEffort != "high" {
		t.Fatalf("valid selection: %+v, %v", got, err)
	}
}

func openTestDB(t *testing.T) *DBStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := db.Open(path)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return NewDBStore(db)
}

func TestRecordAndListExecutionHistory(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	// Record some executions.
	rec1 := ExecutionRecord{ID: "e1", TaskID: "t1", ExecutedAt: now.Add(-2 * time.Hour), CompletedAt: now.Add(-2 * time.Hour).Add(5 * time.Second), DurationMs: 5000, Status: "success", ResultSummary: "All good 1", TargetAgent: "L1", ModelID: "m1", ProviderID: "p1", TimelineDir: "logs/cron/t1/e1"}
	rec2 := ExecutionRecord{ID: "e2", TaskID: "t1", ExecutedAt: now.Add(-1 * time.Hour), CompletedAt: now.Add(-1 * time.Hour).Add(3 * time.Second), DurationMs: 3000, Status: "failed", ResultSummary: "", ErrorMessage: "timeout", TargetAgent: "L1", ModelID: "m2", ProviderID: "p1", TimelineDir: "logs/cron/t1/e2"}
	rec3 := ExecutionRecord{ID: "e3", TaskID: "t1", ExecutedAt: now, CompletedAt: now.Add(7 * time.Second), DurationMs: 7000, Status: "panic", ResultSummary: "", ErrorMessage: "panic: nil pointer", TargetAgent: "L1", TimelineDir: "logs/cron/t1/e3"}

	if err := store.RecordExecution(ctx, rec1); err != nil {
		t.Fatalf("RecordExecution 1: %v", err)
	}
	if err := store.RecordExecution(ctx, rec2); err != nil {
		t.Fatalf("RecordExecution 2: %v", err)
	}
	if err := store.RecordExecution(ctx, rec3); err != nil {
		t.Fatalf("RecordExecution 3: %v", err)
	}

	// List all 3 (newest first).
	records, err := store.ListExecutionHistory(ctx, "t1", 10, 0)
	if err != nil {
		t.Fatalf("ListExecutionHistory: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected 3 records, got %d", len(records))
	}
	// Newest first: e3, e2, e1.
	if records[0].ID != "e3" || records[1].ID != "e2" || records[2].ID != "e1" {
		t.Errorf("unexpected order: %v", records)
	}
	if records[0].Status != "panic" {
		t.Errorf("expected panic status, got %s", records[0].Status)
	}
	if records[0].ErrorMessage != "panic: nil pointer" {
		t.Errorf("expected error message, got %s", records[0].ErrorMessage)
	}

	// Pagination: limit 2, offset 0.
	records, err = store.ListExecutionHistory(ctx, "t1", 2, 0)
	if err != nil {
		t.Fatalf("ListExecutionHistory page 1: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("expected 2 records, got %d", len(records))
	}
	if records[0].ID != "e3" || records[1].ID != "e2" {
		t.Errorf("unexpected page 1: %v", records)
	}

	// Pagination: limit 2, offset 2.
	records, err = store.ListExecutionHistory(ctx, "t1", 2, 2)
	if err != nil {
		t.Fatalf("ListExecutionHistory page 2: %v", err)
	}
	if len(records) != 1 || records[0].ID != "e1" {
		t.Errorf("unexpected page 2: %v", records)
	}

	// Empty list for unknown task.
	records, err = store.ListExecutionHistory(ctx, "unknown", 10, 0)
	if err != nil {
		t.Fatalf("ListExecutionHistory unknown: %v", err)
	}
	if len(records) != 0 {
		t.Errorf("expected 0 records for unknown task, got %d", len(records))
	}
}

func TestGetExecutionHistory(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	rec := ExecutionRecord{ID: "e1", TaskID: "t1", ExecutedAt: now, CompletedAt: now.Add(time.Second), DurationMs: 1000, Status: "success", ResultSummary: "done", TargetAgent: "L1", TimelineDir: "logs/cron/t1/e1"}
	if err := store.RecordExecution(ctx, rec); err != nil {
		t.Fatalf("RecordExecution: %v", err)
	}

	got, err := store.GetExecutionHistory(ctx, "t1", "e1")
	if err != nil {
		t.Fatalf("GetExecutionHistory: %v", err)
	}
	if got.ID != "e1" || got.Status != "success" || got.ResultSummary != "done" {
		t.Errorf("unexpected record: %+v", got)
	}

	// Not found.
	_, err = store.GetExecutionHistory(ctx, "t1", "nonexistent")
	if err == nil {
		t.Fatal("expected error for nonexistent record")
	}
}

func TestDeleteExecutionHistory(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	rec := ExecutionRecord{ID: "e1", TaskID: "t1", ExecutedAt: now, CompletedAt: now.Add(time.Second), DurationMs: 1000, Status: "success", ResultSummary: "done", TargetAgent: "L1", TimelineDir: "logs/cron/t1/e1"}
	store.RecordExecution(ctx, rec)
	rec2 := ExecutionRecord{ID: "e2", TaskID: "t2", ExecutedAt: now, CompletedAt: now.Add(time.Second), DurationMs: 1000, Status: "success", ResultSummary: "done", TargetAgent: "L1", TimelineDir: "logs/cron/t2/e2"}
	store.RecordExecution(ctx, rec2)

	// Delete history for t1 only.
	if err := store.DeleteExecutionHistory(ctx, "t1"); err != nil {
		t.Fatalf("DeleteExecutionHistory: %v", err)
	}

	records, _ := store.ListExecutionHistory(ctx, "t1", 10, 0)
	if len(records) != 0 {
		t.Errorf("expected 0 records for t1, got %d", len(records))
	}
	records, _ = store.ListExecutionHistory(ctx, "t2", 10, 0)
	if len(records) != 1 {
		t.Errorf("expected 1 record for t2, got %d", len(records))
	}
}

func TestPruneExecutionHistory(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	for i := 0; i < 5; i++ {
		rec := ExecutionRecord{
			ID: fmt.Sprintf("e%d", i), TaskID: "t1",
			ExecutedAt:  now.Add(time.Duration(i) * time.Minute),
			CompletedAt: now.Add(time.Duration(i)*time.Minute + time.Second),
			DurationMs:  1000, Status: "success", ResultSummary: fmt.Sprintf("run %d", i),
			TargetAgent: "L1", TimelineDir: fmt.Sprintf("logs/cron/t1/e%d", i),
		}
		store.RecordExecution(ctx, rec)
	}

	// Keep only 2 most recent.
	n, err := store.PruneExecutionHistory(ctx, "t1", 2)
	if err != nil {
		t.Fatalf("PruneExecutionHistory: %v", err)
	}
	if n != 3 {
		t.Errorf("expected 3 pruned, got %d", n)
	}

	records, _ := store.ListExecutionHistory(ctx, "t1", 10, 0)
	if len(records) != 2 {
		t.Fatalf("expected 2 records after prune, got %d", len(records))
	}
	// Newest first: e4, e3.
	if records[0].ID != "e4" || records[1].ID != "e3" {
		t.Errorf("unexpected after prune: %v", records)
	}
}

func TestDeleteExecutionHistory_EmptyTask(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	// Deleting history for a task with no records should not error.
	if err := store.DeleteExecutionHistory(ctx, "nonexistent"); err != nil {
		t.Fatalf("DeleteExecutionHistory on empty task: %v", err)
	}
}

func TestResultSummaryTruncation(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	now := time.Now()

	longSummary := ""
	for i := 0; i < 600; i++ {
		longSummary += "x"
	}

	rec := ExecutionRecord{ID: "e1", TaskID: "t1", ExecutedAt: now, CompletedAt: now.Add(time.Second), DurationMs: 1000, Status: "success", ResultSummary: longSummary, TargetAgent: "L1", TimelineDir: "logs/cron/t1/e1"}
	if err := store.RecordExecution(ctx, rec); err != nil {
		t.Fatalf("RecordExecution: %v", err)
	}

	got, _ := store.GetExecutionHistory(ctx, "t1", "e1")
	if len(got.ResultSummary) > maxSummaryLen {
		t.Errorf("summary was not truncated: len=%d > max=%d", len(got.ResultSummary), maxSummaryLen)
	}
}

// ============== Scheduler drainEventsWithTimeline Tests ==============

func TestDrainEventsWithTimeline_Basic(t *testing.T) {
	s := newTestScheduler(t)
	tmpDir := t.TempDir()
	s.SetWorkDir(tmpDir)

	task := Task{Notify: true, ID: "test-task", Title: "test", Instruction: "do something"}
	ch := make(chan iface.AgentEvent, 4)

	// Intermediate and Done content remain replayable, but only the validated
	// submission may be normalized and delivered.
	ch <- &testContentDelta{delta: "private intermediate analysis"}
	ch <- &ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: testfixtures.Chinese("cron_test_009")}
	ch <- &ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Result: testfixtures.Chinese("cron_test_009")}
	ch <- &testDoneEvent{content: `{"content":"misleading done content"}`}
	close(ch)

	result, err := s.drainEventsWithTimeline(ch, task, "exec-1")
	if err != nil {
		t.Fatalf("drainEventsWithTimeline: %v", err)
	}
	if result.canonical.Status != "success" {
		t.Fatalf("expected success result, got %+v", result.canonical)
	}
	if strings.Contains(result.replyText, "private intermediate analysis") || strings.Contains(result.replyText, "misleading done content") {
		t.Fatalf("non-authoritative content leaked into delivery: %q", result.replyText)
	}
	for _, want := range []string{testfixtures.Chinese("cron_test_010"), testfixtures.Chinese("cron_test_011"), "All systems green.", testfixtures.Chinese("cron_test_012")} {
		if !strings.Contains(result.replyText, want) {
			t.Errorf("standardized reply missing %q: %q", want, result.replyText)
		}
	}
	if result.timelineDir == "" {
		t.Error("timelineDir should not be empty")
	}

	// Verify timeline file was created.
	files, err := filepath.Glob(filepath.Join(tmpDir, "logs", "cron", "test-task", "exec-1", "timeline-*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Errorf("timeline file was not created (err=%v, files=%v)", err, files)
		return
	}
	timelineBytes, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read timeline: %v", err)
	}
	if !strings.Contains(string(timelineBytes), "private intermediate analysis") {
		t.Fatalf("timeline must retain intermediate content:\n%s", timelineBytes)
	}
}

func TestDrainEventsWithTimeline_InvalidFinalOutputIsLoggedAndStandardized(t *testing.T) {
	s := newTestScheduler(t)
	tmpDir := t.TempDir()
	s.SetWorkDir(tmpDir)

	task := Task{Notify: true, ID: "test-invalid", Title: "Invalid output", Instruction: "do something"}
	raw := testfixtures.Chinese("cron_test_013")
	ch := make(chan iface.AgentEvent, 2)
	ch <- &testContentDelta{delta: "do not deliver this process output"}
	ch <- &testDoneEvent{content: raw}
	close(ch)

	result, err := s.drainEventsWithTimeline(ch, task, "exec-invalid")
	if err != nil {
		t.Fatalf("drainEventsWithTimeline: %v", err)
	}
	if result.canonical.Status != "failed" || result.canonical.Error == nil || !strings.HasPrefix(*result.canonical.Error, "missing_structured_submission:") {
		t.Fatalf("missing tool submission must fail closed: %+v", result.canonical)
	}
	if strings.Contains(result.replyText, "do not deliver this process output") || strings.Contains(result.replyText, raw) || strings.Contains(result.replyText, testfixtures.Chinese("cron_test_007")) || !strings.Contains(result.replyText, testfixtures.Chinese("cron_test_014")) {
		t.Fatalf("unexpected standardized reply: %q", result.replyText)
	}
	if !strings.Contains(result.diagnosticError, "missing_structured_submission:") {
		t.Fatalf("private diagnostic marker was not retained: %q", result.diagnosticError)
	}

	files, err := filepath.Glob(filepath.Join(tmpDir, "logs", "cron", "test-invalid", "exec-invalid", "timeline-*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("timeline file was not created (err=%v, files=%v)", err, files)
	}
	timelineBytes, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read timeline: %v", err)
	}
	if !strings.Contains(string(timelineBytes), "missing_structured_submission") || !strings.Contains(string(timelineBytes), testfixtures.Chinese("cron_test_007")) {
		t.Fatalf("timeline must retain raw Done content and the scheduler failure:\n%s", timelineBytes)
	}
}

func TestDrainEventsWithTimelineRejectsInvalidAndDuplicateSubmissions(t *testing.T) {
	tests := []struct {
		name      string
		events    []iface.AgentEvent
		want      string
		forbidden []string
	}{
		{
			name: "invalid submission result",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: `{"content":" "}`},
				&ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Result: `{"content":" "}`},
				&testDoneEvent{content: "private done"},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"private done"},
		},
		{
			name: "tool execution error",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: `{"content":"private invalid attempt"}`},
				&ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Err: errors.New("private decoder detail at /secret/result")},
				&testDoneEvent{content: "private done"},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"/secret/result", "private done"},
		},
		{
			name: "orphan valid done",
			events: []iface.AgentEvent{
				&ToolExecDoneEvent{CallID: "orphan", Name: "SubmitCronResult", Result: `{"content":"orphan secret","artifacts":[]}`},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"orphan secret"},
		},
		{
			name: "mismatched call IDs",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{CallID: "submit-start", Name: "SubmitCronResult", Args: `{"content":"start secret"}`},
				&ToolExecDoneEvent{CallID: "submit-done", Name: "SubmitCronResult", Result: `{"content":"mismatch secret","artifacts":[]}`},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"start secret", "mismatch secret"},
		},
		{
			name: "start without done",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{CallID: "unfinished", Name: "SubmitCronResult", Args: `{"content":"unfinished secret"}`},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"unfinished secret"},
		},
		{
			name: "duplicate done",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: `{"content":"first secret"}`},
				&ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Result: `{"content":"first secret","artifacts":[]}`},
				&ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Result: `{"content":"duplicate done secret","artifacts":[]}`},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"first secret", "duplicate done secret"},
		},
		{
			name: "duplicate start",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: `{"content":"first start secret"}`},
				&ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: `{"content":"duplicate start secret"}`},
				&ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Result: `{"content":"otherwise valid secret","artifacts":[]}`},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"first start secret", "duplicate start secret", "otherwise valid secret"},
		},
		{
			name: "missing call IDs",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{Name: "SubmitCronResult", Args: `{"content":"missing start ID secret"}`},
				&ToolExecDoneEvent{Name: "SubmitCronResult", Result: `{"content":"missing done ID secret","artifacts":[]}`},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"missing start ID secret", "missing done ID secret"},
		},
		{
			name: "two valid successes",
			events: []iface.AgentEvent{
				&ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: `{"content":"first"}`},
				&ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Result: `{"content":"first","artifacts":[]}`},
				&ToolExecStartEvent{CallID: "submit-2", Name: "SubmitCronResult", Args: `{"content":"second"}`},
				&ToolExecDoneEvent{CallID: "submit-2", Name: "SubmitCronResult", Result: `{"content":"second","artifacts":[]}`},
				&testDoneEvent{content: "private done"},
			},
			want:      "invalid_structured_submission:",
			forbidden: []string{"first", "second", "private done"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestScheduler(t)
			s.SetWorkDir(t.TempDir())
			ch := make(chan iface.AgentEvent, len(tt.events))
			for _, event := range tt.events {
				ch <- event
			}
			close(ch)
			result, err := s.drainEventsWithTimeline(ch, Task{Notify: true, ID: "submission-failure", Title: "Submission failure"}, "run-1")
			if err != nil {
				t.Fatalf("drainEventsWithTimeline: %v", err)
			}
			if result.canonical.Status != "failed" || result.canonical.Error == nil || !strings.HasPrefix(*result.canonical.Error, tt.want) {
				t.Fatalf("unexpected canonical result: %+v", result.canonical)
			}
			for _, forbidden := range tt.forbidden {
				if strings.Contains(result.replyText, forbidden) {
					t.Fatalf("private submission data %q leaked publicly: %q", forbidden, result.replyText)
				}
			}
			if !strings.Contains(result.diagnosticError, strings.TrimSuffix(tt.want, ":")) {
				t.Fatalf("private diagnostic missing: %q", result.diagnosticError)
			}
		})
	}
}

func TestDrainEventsWithTimelineAcceptsInvalidThenCorrectedSubmission(t *testing.T) {
	s := newTestScheduler(t)
	s.SetWorkDir(t.TempDir())
	ch := make(chan iface.AgentEvent, 5)
	ch <- &ToolExecStartEvent{CallID: "submit-invalid", Name: "SubmitCronResult", Args: `{"content":"private invalid attempt"}`}
	ch <- &ToolExecDoneEvent{CallID: "submit-invalid", Name: "SubmitCronResult", Err: errors.New("private validation detail")}
	ch <- &ToolExecStartEvent{CallID: "submit-corrected", Name: "SubmitCronResult", Args: `{"content":"Corrected result"}`}
	ch <- &ToolExecDoneEvent{CallID: "submit-corrected", Name: "SubmitCronResult", Result: `{"content":"Corrected result","artifacts":[]}`}
	ch <- &testDoneEvent{content: "private misleading done"}
	close(ch)

	result, err := s.drainEventsWithTimeline(ch, Task{Notify: true, ID: "corrected-submission", Title: "Corrected submission"}, "run-corrected")
	if err != nil {
		t.Fatalf("drainEventsWithTimeline: %v", err)
	}
	if result.canonical.Status != "success" || result.canonical.Content != "Corrected result" || result.diagnosticError != "" {
		t.Fatalf("corrected submission must succeed: %+v diagnostic=%q", result.canonical, result.diagnosticError)
	}
	for _, forbidden := range []string{"private invalid attempt", "private validation detail", "private misleading done"} {
		if strings.Contains(result.replyText, forbidden) {
			t.Fatalf("private correction detail %q leaked publicly: %q", forbidden, result.replyText)
		}
	}
	if !strings.Contains(result.replyText, "Corrected result") {
		t.Fatalf("corrected result missing from public reply: %q", result.replyText)
	}
	files, err := filepath.Glob(filepath.Join(s.workDir, "logs", "cron", "corrected-submission", "run-corrected", "timeline-*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("find correction timeline: files=%v err=%v", files, err)
	}
	timelineBytes, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read correction timeline: %v", err)
	}
	if !strings.Contains(string(timelineBytes), "private validation detail") {
		t.Fatalf("private validation diagnostic was not retained in timeline:\n%s", timelineBytes)
	}
}

func TestRunL1TaskDeliversCanonicalResults(t *testing.T) {
	tests := []struct {
		name            string
		final           string
		startErr        error
		wantStatus      string
		wantMessage     string
		wantCallbackOK  bool
		wantDiagnostic  string
		forbidInMessage string
	}{
		{
			name:           "valid structured output",
			final:          `{"content":"Reminder completed","artifacts":[]}`,
			wantStatus:     "success",
			wantMessage:    testfixtures.Chinese("cron_test_015"),
			wantCallbackOK: true,
		},
		{
			name:            "invalid final output",
			final:           testfixtures.Chinese("cron_test_013"),
			wantStatus:      "failed",
			wantMessage:     testfixtures.Chinese("cron_test_016"),
			wantDiagnostic:  "missing_structured_submission:",
			forbidInMessage: testfixtures.Chinese("cron_test_007"),
		},
		{
			name:        "empty final output",
			final:       "",
			wantStatus:  "failed",
			wantMessage: testfixtures.Chinese("cron_test_016"),
		},
		{
			name:            "execution fails to start",
			startErr:        errors.New("provider unavailable at /private/provider.sock?token=secret"),
			wantStatus:      "failed",
			wantMessage:     testfixtures.Chinese("cron_test_016"),
			wantDiagnostic:  "provider unavailable at /private/provider.sock?token=secret",
			forbidInMessage: "/private/provider.sock",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openTestDB(t)
			task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
				Title:       "Cron delivery",
				Expression:  "0 8 * * *",
				Instruction: "produce a report",
				TargetAgent: "L1",
				NextRunAt:   time.Now().Add(time.Hour),
			})
			if err != nil {
				t.Fatalf("CreateTask: %v", err)
			}

			var messages []string
			session := &mockSession{
				idle: true,
				askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
					if tt.startErr != nil {
						return nil, tt.startErr
					}
					ch := make(chan iface.AgentEvent, 4)
					ch <- &testContentDelta{delta: "private process output"}
					if tt.name == "valid structured output" {
						ch <- &ToolExecStartEvent{CallID: "submit-1", Name: "SubmitCronResult", Args: tt.final}
						ch <- &ToolExecDoneEvent{CallID: "submit-1", Name: "SubmitCronResult", Result: tt.final}
					}
					ch <- &testDoneEvent{content: tt.final}
					close(ch)
					return ch, nil
				},
				sendViaChannelFn: func(_ context.Context, text string) error {
					messages = append(messages, text)
					return nil
				},
			}
			s := NewScheduler(store, &mockSessionManager{session: session}, nil)
			s.SetWorkDir(t.TempDir())
			s.retryDelay = 0
			t.Cleanup(s.Stop)
			callbackCalled := false
			callbackOK := false
			s.OnTaskComplete = func(_, _ string, success bool, _ string) {
				callbackCalled = true
				callbackOK = success
			}

			s.runL1Task(context.Background(), *task, session)

			if len(messages) != 1 || !strings.Contains(messages[0], tt.wantMessage) {
				t.Fatalf("messages = %q, want one standardized message containing %q", messages, tt.wantMessage)
			}
			if strings.Contains(messages[0], "private process output") {
				t.Fatalf("intermediate process output leaked: %q", messages[0])
			}
			if tt.forbidInMessage != "" && strings.Contains(messages[0], tt.forbidInMessage) {
				t.Fatalf("private diagnostic leaked into public message: %q", messages[0])
			}
			if !callbackCalled || callbackOK != tt.wantCallbackOK {
				t.Fatalf("completion callback called=%v success=%v, want called=true success=%v", callbackCalled, callbackOK, tt.wantCallbackOK)
			}
			records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
			if err != nil || len(records) != 1 {
				t.Fatalf("ListExecutionHistory err=%v records=%v", err, records)
			}
			if records[0].Status != tt.wantStatus {
				t.Fatalf("execution status = %q, want %q", records[0].Status, tt.wantStatus)
			}
			if tt.wantDiagnostic != "" && !strings.Contains(records[0].ErrorMessage, tt.wantDiagnostic) {
				t.Fatalf("raw diagnostic was not persisted: %+v", records[0])
			}
		})
	}
}

func TestExecuteL2TaskDeliversGenericArtifactOnlyResult(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title:       "Export snapshot",
		Expression:  "0 8 * * *",
		Instruction: "Export the current snapshot",
		TargetAgent: "engineering",
		NextRunAt:   time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	var messages []string
	l2 := &mockSession{
		idle:             true,
		hasNotifyChannel: true,
		askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
			ch := make(chan iface.AgentEvent, 3)
			ch <- &ToolExecStartEvent{CallID: "submit-l2", Name: "SubmitCronResult", Args: `{"artifacts":[{"name":"Snapshot","ref":"outputs/snapshot.json"}]}`}
			ch <- &ToolExecDoneEvent{CallID: "submit-l2", Name: "SubmitCronResult", Result: `{"content":"","artifacts":[{"name":"Snapshot","ref":"outputs/snapshot.json"}]}`}
			ch <- &testDoneEvent{content: "private L2 Done content"}
			close(ch)
			return ch, nil
		},
		sendViaChannelFn: func(_ context.Context, text string) error {
			messages = append(messages, text)
			return nil
		},
	}
	manager := &mockSessionManager{getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return l2, false, nil, nil
	}}
	s := NewScheduler(store, manager, nil)
	s.retryDelay = 0
	s.SetWorkDir(t.TempDir())
	t.Cleanup(s.Stop)

	s.executeL2Task(*task)

	if len(messages) != 1 || !strings.Contains(messages[0], testfixtures.Chinese("cron_test_017")) || !strings.Contains(messages[0], "- Snapshot: outputs/snapshot.json") {
		t.Fatalf("generic L2 message = %q", messages)
	}
	if strings.Contains(messages[0], "private L2 Done content") {
		t.Fatalf("ordinary Done leaked into L2 delivery: %q", messages[0])
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 || records[0].Status != "success" {
		t.Fatalf("L2 history err=%v records=%+v", err, records)
	}
}

func TestCronPanicsUseCanonicalFailureAndKeepRawDiagnosticsPrivate(t *testing.T) {
	tests := []struct {
		name string
		run  func(*Scheduler, *Task, *mockSession)
	}{
		{
			name: "L1 execution panic",
			run: func(s *Scheduler, task *Task, session *mockSession) {
				session.askStreamFn = func(context.Context, string) (<-chan iface.AgentEvent, error) {
					panic("private L1 panic at /secret/l1")
				}
				s.sessionMgr = &mockSessionManager{session: session, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
					return session, true, func() {}, nil
				}}
				s.executeL1Task(*task)
			},
		},
		{
			name: "L2 execution panic",
			run: func(s *Scheduler, task *Task, session *mockSession) {
				task.TargetAgent = "engineering"
				session.hasNotifyChannel = true
				session.askStreamFn = func(context.Context, string) (<-chan iface.AgentEvent, error) {
					panic("private L2 panic at /secret/l2")
				}
				s.sessionMgr = &mockSessionManager{getSession: func(context.Context, string, string) (Session, bool, func(), error) {
					return session, false, nil, nil
				}}
				s.executeL2Task(*task)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := openTestDB(t)
			task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
				Title:       "Panic task",
				Expression:  "0 8 * * *",
				Instruction: "panic",
				TargetAgent: "L1",
				NextRunAt:   time.Now().Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			var messages []string
			session := &mockSession{idle: true, sendViaChannelFn: func(_ context.Context, text string) error {
				messages = append(messages, text)
				return nil
			}}
			s := NewScheduler(store, &mockSessionManager{session: session}, nil)
			s.retryDelay = 0
			s.SetWorkDir(t.TempDir())
			callbackOK := true
			s.OnTaskComplete = func(_, _ string, success bool, _ string) { callbackOK = success }

			tt.run(s, task, session)

			if callbackOK {
				t.Fatal("panic completion callback must not report success")
			}
			if len(messages) != 1 || !strings.Contains(messages[0], testfixtures.Chinese("cron_test_018")) {
				t.Fatalf("panic message = %q, want one canonical failure", messages)
			}
			if strings.Contains(messages[0], "/secret/") || strings.Contains(messages[0], "private L") {
				t.Fatalf("panic diagnostic leaked publicly: %q", messages[0])
			}
			records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
			if err != nil || len(records) != 1 {
				t.Fatalf("history err=%v records=%v", err, records)
			}
			if records[0].Status != "failed" || !strings.Contains(records[0].ErrorMessage, "private L") {
				t.Fatalf("panic history did not retain raw diagnostic: %+v", records[0])
			}
		})
	}
}

func TestFailedRetriesUseTerminalAttemptProvenance(t *testing.T) {
	for _, target := range []string{"L1", "engineering"} {
		t.Run(target, func(t *testing.T) {
			store := openTestDB(t)
			task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
				Title:       "Retry task",
				Expression:  "0 8 * * *",
				Instruction: "retry",
				TargetAgent: target,
				NextRunAt:   time.Now().Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}

			var attempts int
			var messages []string
			session := &mockSession{
				idle:             true,
				hasNotifyChannel: true,
				askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
					attempts++
					ch := make(chan iface.AgentEvent, 1)
					if attempts == 1 {
						ch <- &testErrorEvent{err: errors.New("initial private failure")}
					} else {
						ch <- &testErrorEvent{err: errors.New("terminal private retry failure")}
					}
					close(ch)
					return ch, nil
				},
				sendViaChannelFn: func(_ context.Context, text string) error {
					messages = append(messages, text)
					return nil
				},
			}
			manager := &mockSessionManager{session: session, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
				return session, false, nil, nil
			}}
			s := NewScheduler(store, manager, nil)
			s.SetWorkDir(t.TempDir())
			s.retryDelay = 0
			if target == "L1" {
				s.runL1Task(context.Background(), *task, session)
			} else {
				s.executeL2Task(*task)
			}

			if attempts != maxCronRetries+1 {
				t.Fatalf("attempts = %d, want %d", attempts, maxCronRetries+1)
			}
			if len(messages) != 1 || strings.Contains(messages[0], "private") {
				t.Fatalf("public failure must be canonical and private: %q", messages)
			}
			records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
			if err != nil || len(records) != 1 {
				t.Fatalf("history err=%v records=%v", err, records)
			}
			if strings.Contains(records[0].TimelineDir, "-retry") {
				t.Fatalf("%s retry split one logical execution across timelines: %q", target, records[0].TimelineDir)
			}
			if !strings.Contains(records[0].ErrorMessage, "terminal private retry failure") || strings.Contains(records[0].ErrorMessage, "initial private failure") {
				t.Fatalf("diagnostic provenance did not use terminal retry: %+v", records[0])
			}
		})
	}
}

func TestRetryStartFailureKeepsRawErrorOutOfPublicResult(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title:       "Retry start task",
		Expression:  "0 8 * * *",
		Instruction: "retry",
		TargetAgent: "L1",
		NextRunAt:   time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	var attempts int
	var messages []string
	session := &mockSession{
		idle: true,
		askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
			attempts++
			if attempts == 2 {
				return nil, errors.New("retry start private endpoint /secret/retry")
			}
			ch := make(chan iface.AgentEvent, 1)
			ch <- &testErrorEvent{err: errors.New("initial failure")}
			close(ch)
			return ch, nil
		},
		sendViaChannelFn: func(_ context.Context, text string) error {
			messages = append(messages, text)
			return nil
		},
	}
	s := NewScheduler(store, &mockSessionManager{session: session, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return session, false, nil, nil
	}}, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.runL1Task(context.Background(), *task, session)

	if len(messages) != 1 || strings.Contains(messages[0], "/secret/retry") {
		t.Fatalf("retry start detail leaked publicly: %q", messages)
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("retry start history missing: err=%v records=%v", err, records)
	}
	if strings.Contains(records[0].TimelineDir, "-retry") {
		t.Fatalf("L1 retry start split one logical execution across timelines: %q", records[0].TimelineDir)
	}
	files, err := filepath.Glob(filepath.Join(s.workDir, records[0].TimelineDir, "timeline-*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("retry start timeline missing: err=%v files=%v", err, files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || !strings.Contains(string(data), "/secret/retry") {
		t.Fatalf("retry start diagnostic not retained in timeline: err=%v data=%s", err, data)
	}
	if !strings.Contains(string(data), `"action":"retry"`) || !strings.Contains(string(data), "[SYSTEM NOTICE] The previous task attempt failed before completion") {
		t.Fatalf("retry start boundary or continuation prompt missing from timeline: %s", data)
	}
}

func TestDrainEventsWithTimeline_Error(t *testing.T) {
	s := newTestScheduler(t)
	workDir := t.TempDir()
	s.SetWorkDir(workDir)

	task := Task{Notify: true, ID: "test-task", Instruction: "do something"}
	ch := make(chan iface.AgentEvent, 3)
	ch <- &testContentDelta{delta: "fallback-error-content"}
	ch <- &ReasoningDeltaEvent{Delta: "fallback-error-reasoning"}
	ch <- &testErrorEvent{err: errors.New("something went wrong")}
	close(ch)

	_, err := s.drainEventsWithTimeline(ch, task, "exec-err")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if err.Error() != "agent error: something went wrong" {
		t.Errorf("unexpected error: %v", err)
	}
	timelineFiles, globErr := filepath.Glob(filepath.Join(workDir, "logs", "cron", task.ID, "exec-err", "timeline-*.jsonl"))
	if globErr != nil || len(timelineFiles) != 1 {
		t.Fatalf("timeline files err=%v files=%v", globErr, timelineFiles)
	}
	timelineData, readErr := os.ReadFile(timelineFiles[0])
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, want := range []string{"fallback-error-content", "fallback-error-reasoning"} {
		if count := strings.Count(string(timelineData), want); count != 1 {
			t.Fatalf("fallback error timeline contains %q %d times, want exactly once: %s", want, count, timelineData)
		}
	}
}

func TestDrainEventsWithTimeline_PreservesTypedWatchdogCause(t *testing.T) {
	s := newTestScheduler(t)
	s.SetWorkDir(t.TempDir())
	cause := &runwatch.Cause{Code: runwatch.CodeModelSemanticStalled, OperationID: "model-1"}
	ch := make(chan iface.AgentEvent, 1)
	ch <- &testErrorEvent{err: cause}
	close(ch)

	_, err := s.drainEventsWithTimeline(ch, Task{Notify: true, ID: "typed-cause"}, "run-typed")
	if got := runwatch.CodeOf(err); got != runwatch.CodeModelSemanticStalled {
		t.Fatalf("drain error = %v, code = %q", err, got)
	}
}

func TestRunL1Task_PersistsTypedWatchdogTerminalCode(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Typed watchdog", Expression: "0 8 * * *",
		Instruction: "run", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	cause := &runwatch.Cause{Code: runwatch.CodeDelegationOrphaned, OperationID: "dispatch-1"}
	session := &mockSession{idle: true, askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
		ch := make(chan iface.AgentEvent, 2)
		ch <- &testToolExecStart{callID: "side-effect", name: "Write", args: `{}`}
		ch <- &testErrorEvent{err: cause}
		close(ch)
		return ch, nil
	}}
	s := NewScheduler(store, &mockSessionManager{session: session}, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.runL1Task(context.Background(), *task, session)

	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("history err=%v records=%v", err, records)
	}
	if got := records[0].TerminalCode; got != string(runwatch.CodeDelegationOrphaned) {
		t.Fatalf("terminal_code = %q", got)
	}
}

func TestExecuteL2Task_PersistsTypedWatchdogTerminalCode(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true),
		Title: "Typed L2 watchdog", Expression: "0 8 * * *",
		Instruction: "run", TargetAgent: "engineering", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	cause := &runwatch.Cause{Code: runwatch.CodeToolStalled, OperationID: "tool-1"}
	session := &mockSession{idle: true, askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
		ch := make(chan iface.AgentEvent, 2)
		ch <- &testToolExecStart{callID: "tool-1", name: "Write", args: `{}`}
		ch <- &testErrorEvent{err: cause}
		close(ch)
		return ch, nil
	}}
	manager := &mockSessionManager{getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return session, false, nil, nil
	}}
	s := NewScheduler(store, manager, nil)
	s.SetWorkDir(t.TempDir())
	s.retryDelay = 0
	s.executeL2Task(*task)

	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("history err=%v records=%v", err, records)
	}
	if got := records[0].TerminalCode; got != string(runwatch.CodeToolStalled) {
		t.Fatalf("terminal_code = %q", got)
	}
}

func TestExecuteTask_UpdatesNextRunOnDrainError(t *testing.T) {
	store := openTestDB(t)

	ctx := context.Background()
	task, err := store.CreateTask(ctx, CreateTaskInput{Notify: new(true),
		Title:       "Test Drain Error Task",
		Expression:  "0 8 * * *",
		Instruction: "do something",
		NextRunAt:   time.Now().Add(-1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	s := NewScheduler(store, nil, nil)
	s.retryDelay = 0
	runID := "drain-error-run"
	claimed, err := store.ClaimTask(ctx, task.ID)
	if err != nil || !claimed {
		t.Fatalf("claim = %v, %v", claimed, err)
	}
	errText := "execution_failed"
	result := drainEventsResult{canonical: CronResultV1{Status: "failed", Error: &errText}}
	if err := s.finishExecution(ctx, *task, runID, ResolvedModel{}, time.Now(), result, "execution failed", "failed", "active"); err != nil {
		t.Fatal(err)
	}

	updated, err := store.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if updated.LastRunAt == nil {
		t.Error("expected LastRunAt to be non-nil after updateTaskAfterExecution")
	}
	if updated.NextRunAt.Before(time.Now()) {
		t.Errorf("expected NextRunAt to be in the future, got %v", updated.NextRunAt)
	}
}

type testToolExecStart struct {
	callID string
	name   string
	args   string
}

type ToolExecStartEvent struct {
	CallID string
	Name   string
	Args   string
}

func (e *ToolExecStartEvent) IsAgentEvent()                {}
func (e *ToolExecStartEvent) ContentDelta() (string, bool) { return "", false }
func (e *ToolExecStartEvent) DoneContent() (string, bool)  { return "", false }
func (e *ToolExecStartEvent) Error() (error, bool)         { return nil, false }

type ToolExecDoneEvent struct {
	CallID string
	Name   string
	Result string
	Err    error
}

func (e *ToolExecDoneEvent) IsAgentEvent()                {}
func (e *ToolExecDoneEvent) ContentDelta() (string, bool) { return "", false }
func (e *ToolExecDoneEvent) DoneContent() (string, bool)  { return "", false }
func (e *ToolExecDoneEvent) Error() (error, bool)         { return nil, false }

func (e *testToolExecStart) IsAgentEvent()                {}
func (e *testToolExecStart) ContentDelta() (string, bool) { return "", false }
func (e *testToolExecStart) DoneContent() (string, bool)  { return "", false }
func (e *testToolExecStart) Error() (error, bool)         { return nil, false }

func TestDrainEventsWithTimeline_ToolCallCount(t *testing.T) {
	s := newTestScheduler(t)
	s.SetWorkDir(t.TempDir())

	task := Task{Notify: true, ID: "test-task-tool", Instruction: "run tool task"}
	ch := make(chan iface.AgentEvent, 2)
	ch <- &testToolExecStart{callID: "call-1", name: "pre_market", args: "{}"}
	ch <- &testDoneEvent{content: "done"}
	close(ch)

	res, err := s.drainEventsWithTimeline(ch, task, "exec-tool-count")
	if err != nil {
		t.Fatalf("drainEventsWithTimeline error: %v", err)
	}
	if res.toolCallCount != 1 {
		t.Errorf("expected toolCallCount == 1, got %d", res.toolCallCount)
	}
}

// ── Mock event types that implement iface.AgentEvent + iface.EventConsumer ──

type testContentDelta struct {
	delta string
}

func (e *testContentDelta) IsAgentEvent()                {}
func (e *testContentDelta) ContentDelta() (string, bool) { return e.delta, true }
func (e *testContentDelta) DoneContent() (string, bool)  { return "", false }
func (e *testContentDelta) Error() (error, bool)         { return nil, false }

type ReasoningDeltaEvent struct {
	Delta string
}

func (e *ReasoningDeltaEvent) IsAgentEvent()                {}
func (e *ReasoningDeltaEvent) ContentDelta() (string, bool) { return "", false }
func (e *ReasoningDeltaEvent) DoneContent() (string, bool)  { return "", false }
func (e *ReasoningDeltaEvent) Error() (error, bool)         { return nil, false }

type ErrorEvent struct {
	Err error
}

func (e *ErrorEvent) IsAgentEvent()                {}
func (e *ErrorEvent) ContentDelta() (string, bool) { return "", false }
func (e *ErrorEvent) DoneContent() (string, bool)  { return "", false }
func (e *ErrorEvent) Error() (error, bool)         { return e.Err, true }

type testDoneEvent struct {
	content string
}

func (e *testDoneEvent) IsAgentEvent()                {}
func (e *testDoneEvent) ContentDelta() (string, bool) { return "", false }
func (e *testDoneEvent) DoneContent() (string, bool)  { return e.content, true }
func (e *testDoneEvent) Error() (error, bool)         { return nil, false }

type testErrorEvent struct {
	err error
}

func (e *testErrorEvent) IsAgentEvent()                {}
func (e *testErrorEvent) ContentDelta() (string, bool) { return "", false }
func (e *testErrorEvent) DoneContent() (string, bool)  { return "", false }
func (e *testErrorEvent) Error() (error, bool)         { return e.err, true }

func TestCronRetriesEveryAttemptFailure(t *testing.T) {
	for _, target := range []string{"L1", "engineering"} {
		for _, failure := range []string{"acquire", "nil_session", "acquire_panic", "model", "start", "panic", "cancelled", "deadline", "watchdog"} {
			for _, recoverOnRetry := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/recover=%t", target, failure, recoverOnRetry), func(t *testing.T) {
					store := openTestDB(t)
					task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true), Title: "all failures", Expression: "0 8 * * *", Instruction: "original unique task", TargetAgent: target, NextRunAt: time.Now().Add(time.Hour)})
					if err != nil {
						t.Fatal(err)
					}
					attempts, asks, cleanups, notifications := 0, 0, 0, 0
					var prior context.Context
					sess := &mockSession{askStreamFn: func(ctx context.Context, prompt string) (<-chan iface.AgentEvent, error) {
						asks++
						if ctx.Err() != nil {
							t.Fatalf("attempt context already cancelled: %v", ctx.Err())
						}
						if prior != nil {
							if prior == ctx || prior.Err() == nil {
								t.Fatal("attempt context was reused or not released")
							}
						}
						prior = ctx
						if asks == 1 && !strings.Contains(prompt, "original unique task") {
							t.Fatalf("lost original instruction: %s", prompt)
						}
						if !recoverOnRetry || attempts == 1 {
							switch failure {
							case "start":
								return nil, errors.New("start failed")
							case "panic":
								panic("private panic")
							case "cancelled", "deadline", "watchdog":
								cause := error(context.Canceled)
								if failure == "deadline" {
									cause = context.DeadlineExceeded
								}
								if failure == "watchdog" {
									cause = &runwatch.Cause{Code: runwatch.CodeModelSemanticStalled}
								}
								ch := make(chan iface.AgentEvent, 1)
								ch <- &testErrorEvent{err: cause}
								close(ch)
								return ch, nil
							}
						}
						return successfulCronEvents("recovered"), nil
					}}
					manager := &mockSessionManager{session: &mockSession{sendViaChannelFn: func(context.Context, string) error { notifications++; return nil }}, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
						if strings.HasPrefix(failure, "acquire") || failure == "nil_session" {
							attempts++
							if !recoverOnRetry || attempts == 1 {
								if failure == "acquire_panic" {
									panic("private acquisition panic")
								}
								if failure == "nil_session" {
									return nil, false, nil, nil
								}
								return nil, false, nil, errors.New("acquire failed")
							}
						}
						return sess, true, func() { cleanups++ }, nil
					}}
					s := NewScheduler(store, manager, nil)
					s.retryDelay = 0
					s.SetWorkDir(t.TempDir())
					s.SetModelResolver(func(ModelSelection) (ResolvedModel, error) {
						if !strings.HasPrefix(failure, "acquire") && failure != "nil_session" {
							attempts++
						}
						if failure == "model" && (!recoverOnRetry || attempts == 1) {
							return ResolvedModel{}, errors.New("model resolution failed")
						}
						return ResolvedModel{}, nil
					})
					if target == "L1" {
						s.executeL1Task(*task)
					} else {
						s.executeL2Task(*task)
					}
					want := 4
					status := "failed"
					if recoverOnRetry {
						want = 2
						status = "success"
					}
					if attempts != want || notifications != 1 {
						t.Fatalf("attempts/notifications = %d/%d, want %d/1", attempts, notifications, want)
					}
					records, err := store.ListExecutionHistory(context.Background(), task.ID, 10, 0)
					if err != nil || len(records) != 1 || records[0].Status != status {
						t.Fatalf("history: %+v err=%v", records, err)
					}
					if asks > 0 && cleanups != 1 {
						t.Fatalf("cleanup calls=%d", cleanups)
					}
				})
			}
		}
	}
}

func TestCronExplicitCancellationStopsRetries(t *testing.T) {
	for _, owner := range []bool{true, false} {
		t.Run(fmt.Sprint(owner), func(t *testing.T) {
			store := openTestDB(t)
			task, err := store.CreateTask(context.Background(), CreateTaskInput{Notify: new(true), Title: "stop", Expression: "0 8 * * *", Instruction: "stop", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			sess := &mockSession{askStreamFn: func(context.Context, string) (<-chan iface.AgentEvent, error) {
				calls++
				if owner {
					cancel()
					return nil, context.Canceled
				}
				return nil, &runwatch.Cause{Code: runwatch.CodeCancelledByUser}
			}}
			s := NewScheduler(store, &mockSessionManager{session: sess}, nil)
			s.retryDelay = 0
			s.SetWorkDir(t.TempDir())
			s.runL1Task(ctx, *task, sess)
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
			records, err := store.ListExecutionHistory(context.Background(), task.ID, 10, 0)
			if err != nil || len(records) != 1 {
				t.Fatalf("history=%+v err=%v", records, err)
			}
		})
	}
}

// NewSchedulerForRetryTest uses a short backoff so cancelled actors can release their recovery fence.
func NewSchedulerForRetryTest(store *DBStore, manager SessionManager) *Scheduler {
	s := NewScheduler(store, manager, nil)
	s.retryDelay = 250 * time.Millisecond
	return s
}

func TestDeliveryFailureIsReportedWithCode(t *testing.T) {
	s := newTestScheduler(t)
	var got []string
	s.OnDeliveryFailed = func(id, title, code, detail string) { got = append(got, id+"|"+title+"|"+code) }
	l2 := &mockSession{hasNotifyChannel: true, sendViaChannelFn: func(context.Context, string) error {
		return errors.New("wechat_api_rejected: sendmessage ret=-2 errcode=0; check WeChat account/session status")
	}}

	s.deliverL2ResultViaChannel(context.Background(), Task{Notify: true, ID: "t1", Title: "盘前计划"}, l2, "plan")

	if len(got) != 1 || !strings.Contains(got[0], "t1|盘前计划|") || !strings.Contains(got[0], "cron_wechat_session_expired") {
		t.Fatalf("delivery failures = %v", got)
	}

	got = nil
	l2.sendViaChannelFn = func(context.Context, string) error { return errors.New("channel unavailable") }
	s.deliverL2ResultViaChannel(context.Background(), Task{Notify: true, ID: "t2"}, l2, "plan")
	if len(got) != 1 || strings.Contains(got[0], "cron_wechat_session_expired") {
		t.Fatalf("non-WeChat failure got WeChat code: %v", got)
	}
}
