package harness_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/claude"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
)

type stubConversation struct{ closed chan struct{} }

func (c *stubConversation) Prompt(context.Context, harness.Input, func(harness.Event)) (harness.Result, error) {
	return harness.Result{}, nil
}
func (c *stubConversation) Alive() bool { return true }
func (c *stubConversation) Close()      { close(c.closed) }

type stubDriver struct{ harness.Driver }

func (stubDriver) Open(context.Context, harness.SessionSpec, *harness.Processes) (harness.Conversation, error) {
	return &stubConversation{closed: make(chan struct{})}, nil
}

func isClosed(c harness.Conversation) bool {
	select {
	case <-c.(*stubConversation).closed:
		return true
	default:
		return false
	}
}

func TestPoolReusesOnlyAMatchingConversation(t *testing.T) {
	p := harness.NewPool(nil)
	ctx := context.Background()
	acquire := func(key string, spec harness.SessionSpec) harness.Conversation {
		t.Helper()
		c, err := p.Acquire(ctx, key, stubDriver{}, spec)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	started := harness.SessionSpec{Model: "a"}
	first := acquire("k", started)
	started.ResumeID = "ext"
	p.Release("k", first, started)
	if again := acquire("k", started); again != first {
		t.Fatal("matching conversation was not reused")
	}
	p.Release("k", first, started)
	changed := started
	changed.Model = "b"
	second := acquire("k", changed)
	if second == first || !isClosed(first) {
		t.Fatal("a changed model must replace the process")
	}
	p.Release("k", second, harness.SessionSpec{Model: "b"}) // reset meanwhile
	if !isClosed(second) {
		t.Fatal("a conversation without an id must not be kept")
	}

	var kept []harness.Conversation
	for i := range 9 {
		key := fmt.Sprint("many-", i)
		c := acquire(key, started)
		kept = append(kept, c)
		p.Release(key, c, started)
	}
	if !isClosed(kept[0]) || isClosed(kept[1]) {
		t.Fatal("the least recently used conversation should be the only one closed")
	}
	busy := acquire("busy", started)
	p.Close()
	if !isClosed(busy) || !isClosed(kept[8]) {
		t.Fatal("Close left a conversation open")
	}
	if _, err := p.Acquire(ctx, "late", stubDriver{}, started); err == nil {
		t.Fatal("a closed pool must refuse new conversations")
	}
}

// A SoloQueue that crashed leaves its record; the next start ends the harness
// and its commands, but never a process that merely reuses a PID.
func TestLeftoversOfACrashedRunAreEnded(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the job object ends the processes together with SoloQueue")
	}
	f := harnesstest.New(t, harness.Claude)
	dir := t.TempDir()
	conv, err := claude.Driver{}.Open(context.Background(), harness.SessionSpec{Path: f.Path, WorkDir: t.TempDir()}, harness.NewProcesses(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = conv.Prompt(ctx, harness.Input{Text: "HANG"}, func(harness.Event) {}) }()
	child := f.ChildPID(t)
	time.Sleep(600 * time.Millisecond) // recorded shortly after the tool start

	records, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(records) != 1 {
		t.Fatalf("records = %v", records)
	}
	harness.NewProcesses(dir) // the owner (this test) is alive: hands off
	if !harnesstest.Running(child) {
		t.Fatal("a record of a running SoloQueue was swept")
	}

	bystander := exec.Command("sleep", "60")
	if err := bystander.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bystander.Process.Kill(); _ = bystander.Wait() })
	var record map[string]any
	data, err := os.ReadFile(records[0])
	if err != nil || json.Unmarshal(data, &record) != nil {
		t.Fatalf("read record: %v", err)
	}
	record["owner"] = map[string]any{"pid": 999999, "start": "gone"}
	record["members"] = append(record["members"].([]any), map[string]any{"pid": bystander.Process.Pid, "start": "another time"})
	data, _ = json.Marshal(record)
	if err := os.WriteFile(records[0], data, 0o600); err != nil {
		t.Fatal(err)
	}
	harness.NewProcesses(dir)
	harnesstest.WaitGone(t, child, 3*time.Second)
	if !harnesstest.Running(bystander.Process.Pid) {
		t.Fatal("a process with a reused PID was killed")
	}
}
