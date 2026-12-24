package pi

import (
	"context"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
)

func TestPromptHandledByAnExtensionEndsTheTurn(t *testing.T) {
	conv := harnesstest.New(t, harness.Pi).Open(t, Driver{}, harness.SessionSpec{})
	if got := harnesstest.Prompt(t, conv, "HANDLED").Text(harness.EventText); got != "" {
		t.Fatalf("text = %q", got)
	}
}

func TestModelErrorAfterRetriesFailsTheTurn(t *testing.T) {
	conv := harnesstest.New(t, harness.Pi).Open(t, Driver{}, harness.SessionSpec{})
	_, err := conv.Prompt(context.Background(), harness.Input{Text: "RETRYFAIL"}, harnesstest.NewRecorder().Sink)
	if err == nil || !strings.Contains(err.Error(), "529 overloaded") {
		t.Fatalf("err = %v", err)
	}
}
