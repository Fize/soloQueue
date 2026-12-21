package cron

import (
	"context"
	"testing"
	"time"
)

func newRunningEditHarness(t *testing.T, expression string, nextRun time.Time) (*Scheduler, *DBStore, *Task) {
	t.Helper()
	ctx := context.Background()
	store := openTestDB(t)
	s := NewScheduler(store, &mockSessionManager{}, nil)
	t.Cleanup(s.Stop)
	task, err := store.CreateTask(ctx, CreateTaskInput{Notify: new(true),
		Title: "report", Expression: expression, Instruction: "old", TargetAgent: "L1", NextRunAt: nextRun,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Schedule(*task)
	if claimed, err := store.ClaimTask(ctx, task.ID); err != nil || !claimed {
		t.Fatalf("ClaimTask = %v, %v", claimed, err)
	}
	return s, store, task
}

// editWhileRunning mirrors the manage_cron and HTTP update paths: read the
// stored task, apply the edit, save it, then sync the scheduler.
func editWhileRunning(t *testing.T, s *Scheduler, store *DBStore, id string, apply func(*Task)) {
	t.Helper()
	current, err := store.GetTask(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	apply(current)
	if err := store.UpdateTask(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	s.Sync(*current)
}

func finishRun(t *testing.T, s *Scheduler, task *Task) {
	t.Helper()
	if err := s.finishExecution(context.Background(), *task, "run", ResolvedModel{}, time.Now(), drainEventsResult{}, "", "success", taskStatusAfterExecution(*task)); err != nil {
		t.Fatal(err)
	}
}

func scheduled(s *Scheduler, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, recurring := s.entries[id]
	_, oneTime := s.timers[id]
	return recurring || oneTime
}

func TestEditingRunningRecurringTaskKeepsItScheduled(t *testing.T) {
	s, store, task := newRunningEditHarness(t, "0 9 * * *", time.Now().Add(time.Hour))

	editWhileRunning(t, s, store, task.ID, func(current *Task) {
		current.Instruction = "new"
		current.Expression = "30 9 * * *"
	})
	if got, _ := store.GetTask(context.Background(), task.ID); got.Status != "running" {
		t.Fatalf("status during run = %q, want running", got.Status)
	}
	finishRun(t, s, task)

	got, err := store.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "active" || got.Instruction != "new" || got.Expression != "30 9 * * *" {
		t.Fatalf("task after run = %+v", got)
	}
	if !scheduled(s, task.ID) {
		t.Fatal("edited running task was dropped from the scheduler")
	}
}

func TestPausingRunningTaskSurvivesRunCompletion(t *testing.T) {
	s, store, task := newRunningEditHarness(t, "0 9 * * *", time.Now().Add(time.Hour))

	editWhileRunning(t, s, store, task.ID, func(current *Task) { current.Status = "paused" })
	finishRun(t, s, task)

	got, err := store.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "paused" {
		t.Fatalf("status after run = %q, want paused", got.Status)
	}
	if scheduled(s, task.ID) {
		t.Fatal("paused task is still scheduled")
	}
}

func TestEditRacingRunCompletionDoesNotLeaveTaskRunning(t *testing.T) {
	s, store, task := newRunningEditHarness(t, "0 9 * * *", time.Now().Add(time.Hour))

	// The editor read the task while it was running...
	stale, err := store.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	// ...the run finished before the edit was saved.
	finishRun(t, s, task)
	stale.Instruction = "new"
	if err := store.UpdateTask(context.Background(), stale); err != nil {
		t.Fatal(err)
	}
	s.Sync(*stale)

	got, err := store.GetTask(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "active" || got.Instruction != "new" {
		t.Fatalf("task after racing edit = %+v", got)
	}
	if !scheduled(s, task.ID) {
		t.Fatal("task dropped from scheduler after racing edit")
	}
}

func TestSyncLeavesRunningOneTimeTaskToComplete(t *testing.T) {
	runAt := time.Now().Add(time.Hour)
	s, store, task := newRunningEditHarness(t, runAt.Format("2006-01-02 15:04:05"), runAt)
	s.Unschedule(task.ID) // stand-in for the timer that fired this run

	editWhileRunning(t, s, store, task.ID, func(current *Task) { current.Instruction = "new" })
	if scheduled(s, task.ID) {
		t.Fatal("running one-time task was re-armed")
	}
	finishRun(t, s, task)
	if got, _ := store.GetTask(context.Background(), task.ID); got.Status != "completed" {
		t.Fatalf("one-time status after run = %q, want completed", got.Status)
	}
}
