package codex

import (
	"context"
	"errors"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
)

func TestPatchIsOneToolCallPerFileAndEveryCallIsCounted(t *testing.T) {
	r := harnesstest.Prompt(t, harnesstest.New(t, harness.Codex).Open(t, Driver{}, harness.SessionSpec{}), "PATCH")
	start, end := r.Of(harness.EventToolStart), r.Of(harness.EventToolEnd)
	if len(start) != 2 || start[0].Name != "Write" || start[1].Name != "Edit" || start[0].CallID == start[1].CallID {
		t.Fatalf("starts = %+v", start)
	}
	if start[0].Args != `{"content":"new","file_path":"/a"}` {
		t.Fatalf("args = %s", start[0].Args)
	}
	for i, ev := range end {
		if ev.CallID != start[i].CallID || !ev.Failed || ev.Text != "declined" {
			t.Fatalf("end %d = %+v", i, ev)
		}
	}
	if steps, usage := r.Of(harness.EventStep), r.Of(harness.EventUsage); len(steps) != 2 || len(usage) != 2 {
		t.Fatalf("%d steps, %d usage reports, want 2 each: usage is booked per step", len(steps), len(usage))
	}
}

// Codex retries a missing login for a while, so it is checked at the start.
func TestMissingLoginIsFoundBeforeAPrompt(t *testing.T) {
	f := harnesstest.New(t, harness.Codex)
	f.Pretend(t, "loggedout")
	_, err := Driver{}.Open(context.Background(), harness.SessionSpec{Path: f.Path, WorkDir: t.TempDir()}, harness.NewProcesses(""))
	var login *harness.NotLoggedInError
	if !errors.As(err, &login) {
		t.Fatalf("err = %v", err)
	}
}
