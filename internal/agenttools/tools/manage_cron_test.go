package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/cron"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
)

func newCronToolTestConfig(t *testing.T) Config {
	t.Helper()
	db, err := db.Open(filepath.Join(t.TempDir(), "cron.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := cron.NewDBStore(db)
	return Config{
		CronStore: store, CronScheduler: cron.NewScheduler(store, nil, nil), ManageCron: true,
	}
}

func findCronTool(t *testing.T, cfg Config, name string) Tool {
	t.Helper()
	for _, tool := range Build(cfg) {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("tool %q not registered", name)
	return nil
}

func TestManageCron_RequiresExplicitOptIn(t *testing.T) {
	cfg := newCronToolTestConfig(t)
	cfg.ManageCron = false
	for _, tool := range Build(cfg) {
		if tool.Name() == "manage_cron" {
			t.Fatal("manage_cron registered without ManageCron")
		}
	}
}

func TestManageCron_RejectInvalidArguments(t *testing.T) {
	cfg := newCronToolTestConfig(t)
	tool := findCronTool(t, cfg, "manage_cron")
	tests := []struct {
		name string
		raw  string
	}{
		{name: "invalid action", raw: `{"action":"unknown"}`},
		{name: "create invalid title", raw: `{"action":"create","title":"","schedule":"0 9 * * 1","instruction":"run"}`},
		{name: "list invalid status", raw: `{"action":"list","status":"unknown"}`},
		{name: "update missing id", raw: `{"action":"update"}`},
		{name: "delete missing id", raw: `{"action":"delete"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tool.Execute(context.Background(), tt.raw); err == nil {
				t.Fatalf("%s accepted invalid arguments", tt.name)
			}
		})
	}
}

func TestManageCron_CanTargetAnyAgent(t *testing.T) {
	cfg := newCronToolTestConfig(t)
	manage := findCronTool(t, cfg, "manage_cron")
	raw, err := manage.Execute(context.Background(), `{"action":"create","title":"Finance report","schedule":"0 9 * * 1","instruction":"Prepare report","target_agent":"finance"}`)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(raw), &created)
	task, err := cfg.CronStore.GetTask(context.Background(), created.ID)
	if err != nil || task.TargetAgent != "finance" {
		t.Fatalf("create target: task=%+v err=%v", task, err)
	}
}

func TestManageCron_ListFiltersByStatusAndTarget(t *testing.T) {
	ctx := context.Background()
	cfg := newCronToolTestConfig(t)
	manage := findCronTool(t, cfg, "manage_cron")
	createTask := func(title, target string) *cron.Task {
		t.Helper()
		task, err := cfg.CronStore.CreateTask(ctx, cron.CreateTaskInput{
			Title: title, Expression: "0 9 * * 1",
			Instruction: "Run " + title, TargetAgent: target, NextRunAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	pausedEngineering := createTask("Paused engineering", "engineering")
	activeEngineering := createTask("Active engineering", "engineering")
	pausedFinance := createTask("Paused finance", "finance")
	if err := cfg.CronStore.UpdateTaskStatus(ctx, pausedEngineering.ID, "paused"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.CronStore.UpdateTaskStatus(ctx, pausedFinance.ID, "paused"); err != nil {
		t.Fatal(err)
	}

	raw, err := manage.Execute(ctx, `{"action":"list","status":"paused","target_agent":"engineering"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(raw, pausedEngineering.ID) || strings.Contains(raw, activeEngineering.ID) || strings.Contains(raw, pausedFinance.ID) {
		t.Fatalf("unexpected filtered list: %s", raw)
	}
}

func TestManageCron_UpdateUpdatesAllEditableFields(t *testing.T) {
	ctx := context.Background()
	cfg := newCronToolTestConfig(t)
	manage := findCronTool(t, cfg, "manage_cron")
	task, err := cfg.CronStore.CreateTask(ctx, cron.CreateTaskInput{
		Title: "Old title", Expression: "0 9 * * 1",
		Instruction: "Old instruction", TargetAgent: "engineering", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}

	raw := `{"action":"update","task_id":"` + task.ID + `","title":"New title","model":"deepseek:v4","reasoning_effort":"high","schedule":"30 10 * * 2","instruction":"New instruction","target_agent":"finance","status":"paused"}`
	if _, err := manage.Execute(ctx, raw); err != nil {
		t.Fatal(err)
	}
	updated, err := cfg.CronStore.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "New title" || updated.ModelSelection() != (cron.ModelSelection{ProviderID: "deepseek", ModelID: "v4", ReasoningEffort: "high"}) || updated.Expression != "30 10 * * 2" ||
		updated.Instruction != "New instruction" || updated.TargetAgent != "finance" || updated.Status != "paused" {
		t.Fatalf("unexpected updated job: %+v", updated)
	}
}

func TestManageCron_DeleteRemovesJob(t *testing.T) {
	ctx := context.Background()
	cfg := newCronToolTestConfig(t)
	manage := findCronTool(t, cfg, "manage_cron")
	task, err := cfg.CronStore.CreateTask(ctx, cron.CreateTaskInput{
		Title: "Delete me", Expression: "0 9 * * 1",
		Instruction: "Delete test", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manage.Execute(ctx, `{"action":"delete","task_id":"`+task.ID+`"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.CronStore.GetTask(ctx, task.ID); err == nil {
		t.Fatal("deleted cron job still exists")
	}
}

func TestManageCron_ModelArguments(t *testing.T) {
	ctx := context.Background()
	cfg := newCronToolTestConfig(t)
	cfg.CronScheduler.SetModelValidator(func(sel cron.ModelSelection) (cron.ModelSelection, error) {
		// The default model here is deepseek:v4 too.
		if !sel.IsDefault() && (sel.ProviderID != "deepseek" || sel.ModelID != "v4") {
			return cron.ModelSelection{}, errors.New("model is not enabled")
		}
		if sel.ReasoningEffort != "" && sel.ReasoningEffort != "high" {
			return cron.ModelSelection{}, errors.New("unsupported reasoning effort")
		}
		return sel, nil
	})
	manage := findCronTool(t, cfg, "manage_cron")

	for name, raw := range map[string]string{
		"malformed model":           `{"action":"create","title":"x","model":"v4","schedule":"0 9 * * 1","instruction":"run"}`,
		"disabled model":            `{"action":"create","title":"x","model":"other:m","schedule":"0 9 * * 1","instruction":"run"}`,
		"undeclared effort":         `{"action":"create","title":"x","model":"deepseek:v4","reasoning_effort":"max","schedule":"0 9 * * 1","instruction":"run"}`,
		"undeclared default effort": `{"action":"create","title":"x","reasoning_effort":"max","schedule":"0 9 * * 1","instruction":"run"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := manage.Execute(ctx, raw); err == nil {
				t.Fatal("expected error")
			}
		})
	}

	raw, err := manage.Execute(ctx, `{"action":"create","title":"Default","schedule":"0 9 * * 1","instruction":"run"}`)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	}
	if err := json.Unmarshal([]byte(raw), &created); err != nil || created.Model != "default" {
		t.Fatalf("create output %s, err %v", raw, err)
	}

	if _, err := manage.Execute(ctx, `{"action":"update","task_id":"`+created.ID+`","model":"deepseek:v4"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := manage.Execute(ctx, `{"action":"update","task_id":"`+created.ID+`","reasoning_effort":"high"}`); err != nil {
		t.Fatal(err)
	}
	task, err := cfg.CronStore.GetTask(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.ModelSelection() != (cron.ModelSelection{ProviderID: "deepseek", ModelID: "v4", ReasoningEffort: "high"}) {
		t.Fatalf("selection after updates = %+v", task.ModelSelection())
	}

	if _, err := manage.Execute(ctx, `{"action":"update","task_id":"`+created.ID+`","model":"default"}`); err != nil {
		t.Fatal(err)
	}
	task, err = cfg.CronStore.GetTask(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !task.ModelSelection().IsDefault() || task.ReasoningEffort != "" {
		t.Fatalf("selection not reset: %+v", task.ModelSelection())
	}

	// The default model can carry its own effort, and "default" clears it again.
	raw, err = manage.Execute(ctx, `{"action":"create","title":"Default effort","reasoning_effort":"high","schedule":"0 9 * * 1","instruction":"run"}`)
	if err != nil {
		t.Fatal(err)
	}
	var withEffort struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(raw), &withEffort); err != nil {
		t.Fatal(err)
	}
	if task, err = cfg.CronStore.GetTask(ctx, withEffort.ID); err != nil || task.ModelSelection() != (cron.ModelSelection{ReasoningEffort: "high"}) {
		t.Fatalf("default-model effort = %+v, %v", task, err)
	}
	if _, err := manage.Execute(ctx, `{"action":"update","task_id":"`+withEffort.ID+`","reasoning_effort":"default"}`); err != nil {
		t.Fatal(err)
	}
	if task, err = cfg.CronStore.GetTask(ctx, withEffort.ID); err != nil || task.ModelSelection() != (cron.ModelSelection{}) {
		t.Fatalf("effort not cleared: %+v, %v", task, err)
	}
}

func TestManageCron_UpdateWhileRunningKeepsRunStatus(t *testing.T) {
	ctx := context.Background()
	cfg := newCronToolTestConfig(t)
	manage := findCronTool(t, cfg, "manage_cron")
	task, err := cfg.CronStore.CreateTask(ctx, cron.CreateTaskInput{
		Title: "Running", Expression: "0 9 * * 1",
		Instruction: "Old", TargetAgent: "L1", NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := cfg.CronStore.ClaimTask(ctx, task.ID); err != nil || !claimed {
		t.Fatalf("ClaimTask = %v, %v", claimed, err)
	}

	if _, err := manage.Execute(ctx, `{"action":"update","task_id":"`+task.ID+`","instruction":"New","status":"active"}`); err != nil {
		t.Fatal(err)
	}
	got, err := cfg.CronStore.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" || got.Instruction != "New" {
		t.Fatalf("task after mid-run update = %+v", got)
	}
}

func TestManageCron_NotifyDefaultsAndUpdates(t *testing.T) {
	ctx := context.Background()
	cfg := newCronToolTestConfig(t)
	manage := findCronTool(t, cfg, "manage_cron")
	create := func(raw string) *cron.Task {
		t.Helper()
		out, err := manage.Execute(ctx, raw)
		if err != nil {
			t.Fatal(err)
		}
		var res struct {
			ID     string `json:"id"`
			Notify bool   `json:"notify"`
		}
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatal(err)
		}
		task, err := cfg.CronStore.GetTask(ctx, res.ID)
		if err != nil {
			t.Fatal(err)
		}
		if task.Notify != res.Notify {
			t.Fatalf("result notify %v differs from stored %v", res.Notify, task.Notify)
		}
		return task
	}
	once := time.Now().Add(24 * time.Hour).Format("2006-01-02 15:04:05")

	if task := create(`{"action":"create","title":"Remind","schedule":"` + once + `","instruction":"remind"}`); !task.Notify {
		t.Fatal("one-time task without notify must notify")
	}
	recurring := create(`{"action":"create","title":"Report","schedule":"0 8 * * *","instruction":"report"}`)
	if recurring.Notify {
		t.Fatal("recurring task without notify must stay quiet")
	}
	if task := create(`{"action":"create","title":"Daily","schedule":"0 9 * * *","instruction":"daily","notify":true}`); !task.Notify {
		t.Fatal("explicit notify=true ignored")
	}

	if _, err := manage.Execute(ctx, `{"action":"update","task_id":"`+recurring.ID+`","notify":true}`); err != nil {
		t.Fatalf("notify alone must be a valid update: %v", err)
	}
	if _, err := manage.Execute(ctx, `{"action":"update","task_id":"`+recurring.ID+`","instruction":"new report"}`); err != nil {
		t.Fatal(err)
	}
	updated, err := cfg.CronStore.GetTask(ctx, recurring.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Notify || updated.Instruction != "new report" {
		t.Fatalf("update without notify must keep it: %+v", updated)
	}
}
