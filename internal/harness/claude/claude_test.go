package claude

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
)

func open(t *testing.T, f *harnesstest.Fake) harness.Conversation {
	return f.Open(t, Driver{}, harness.SessionSpec{})
}

func TestInheritedMarkersDoNotReachTheCLI(t *testing.T) {
	f := harnesstest.New(t, harness.Claude)
	t.Setenv("CLAUDECODE", "1")
	harnesstest.Prompt(t, open(t, f), "one")
}

func TestBackgroundTaskEndsWithTheLaterAnswer(t *testing.T) {
	r := harnesstest.Prompt(t, open(t, harnesstest.New(t, harness.Claude)), "BG")
	if got := r.Text(harness.EventText); got != "started|background finished" {
		t.Fatalf("text = %q", got)
	}
}

func TestStoppingAnEndlessBackgroundTaskEndsIt(t *testing.T) {
	f := harnesstest.New(t, harness.Claude)
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	if _, err := open(t, f).Prompt(ctx, harness.Input{Text: "BGFOREVER"}, harnesstest.NewRecorder().Sink); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	harnesstest.WaitGone(t, f.ChildPID(t), 2*time.Second)
}
