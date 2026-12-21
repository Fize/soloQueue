package cron

import (
	"context"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/iface"
)

func TestCreateTaskNotifyDefaultsByKind(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	cases := []struct {
		name       string
		expression string
		notify     *bool
		want       bool
	}{
		{"one-time defaults on", "2099-01-01 08:00", nil, true},
		{"recurring defaults off", "0 8 * * *", nil, false},
		{"shorthand is recurring", "daily", nil, false},
		{"explicit off for one-time", "2099-01-01 08:00", new(false), false},
		{"explicit on for recurring", "0 8 * * *", new(true), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task, err := store.CreateTask(ctx, CreateTaskInput{
				Title: tc.name, Expression: tc.expression, Instruction: "do",
				Notify: tc.notify, NextRunAt: time.Now().Add(time.Hour),
			})
			if err != nil {
				t.Fatal(err)
			}
			stored, err := store.GetTask(ctx, task.ID)
			if err != nil {
				t.Fatal(err)
			}
			if task.Notify != tc.want || stored.Notify != tc.want {
				t.Fatalf("notify returned/stored = %v/%v, want %v", task.Notify, stored.Notify, tc.want)
			}
		})
	}
}

func TestUpdateTaskKeepsNotifyWhenKindChanges(t *testing.T) {
	store := openTestDB(t)
	ctx := context.Background()
	task, err := store.CreateTask(ctx, CreateTaskInput{
		Title: "Reminder", Expression: "2099-01-01 08:00", Instruction: "remind",
		NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil || !task.Notify {
		t.Fatalf("one-time task notify = %v, err = %v", task != nil && task.Notify, err)
	}
	task.Expression = "0 8 * * *"
	if err := store.UpdateTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	stored, _ := store.GetTask(ctx, task.ID)
	if !stored.Notify {
		t.Fatal("changing a one-time task to recurring turned notify off")
	}

	stored.Notify = false
	if err := store.UpdateTask(ctx, stored); err != nil {
		t.Fatal(err)
	}
	active, err := store.GetActiveTasks(ctx)
	if err != nil || len(active) != 1 || active[0].Notify {
		t.Fatalf("active tasks after turning notify off = %+v, err = %v", active, err)
	}
}

func TestQuietTaskSendsNothingToChannel(t *testing.T) {
	store := openTestDB(t)
	task, err := store.CreateTask(context.Background(), CreateTaskInput{
		Title: "Quiet", Expression: "0 8 * * *",
		Instruction: "quiet", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if task.Notify {
		t.Fatal("recurring task defaulted to notify")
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
	}
	var sent int
	permanent := &mockSession{
		hasNotifyChannel: true,
		sendViaChannelFn: func(context.Context, string) error { sent++; return nil },
		sendMediaFn:      func(context.Context, []channel.OutboundMedia) error { sent++; return nil },
	}
	manager := &mockSessionManager{session: permanent, getSession: func(context.Context, string, string) (Session, bool, func(), error) {
		return temporary, true, func() {}, nil
	}}
	s := NewScheduler(store, manager, nil)
	s.retryDelay = 0
	s.SetWorkDir(t.TempDir())
	var completed int
	s.OnTaskComplete = func(string, string, bool, string) { completed++ }
	s.executeL1Task(*task)

	if sent != 0 {
		t.Fatalf("quiet task sent %d channel messages", sent)
	}
	if completed != 1 {
		t.Fatalf("Web Console completion callbacks = %d, want 1", completed)
	}
	records, err := store.ListExecutionHistory(context.Background(), task.ID, 1, 0)
	if err != nil || len(records) != 1 || records[0].Status != "success" {
		t.Fatalf("quiet task history: err=%v records=%+v", err, records)
	}
}

func TestQuietL2TaskSkipsChannelAndFallback(t *testing.T) {
	s := newTestScheduler(t)
	var sent int
	send := func(context.Context, string) error { sent++; return nil }
	s.sessionMgr = &mockSessionManager{session: &mockSession{sendViaChannelFn: send}}

	s.deliverL2ResultViaChannel(context.Background(), Task{ID: "with-channel"}, &mockSession{hasNotifyChannel: true, sendViaChannelFn: send}, "done")
	s.deliverL2ResultViaChannel(context.Background(), Task{ID: "fallback"}, &mockSession{sendViaChannelFn: send}, "done")

	if sent != 0 {
		t.Fatalf("quiet L2 task sent %d channel messages", sent)
	}
}
