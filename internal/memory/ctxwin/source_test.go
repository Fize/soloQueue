package ctxwin

import (
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

func TestDrainPendingStampsLastPartSource(t *testing.T) {
	cw := NewContextWindow(100000, 1000, 0, NewTokenizer())
	cw.SetPendingDrainer(func() PendingInput {
		return PendingInput{
			Content: "one\n\ntwo",
			TemporalParts: []TemporalPart{
				{Content: "one", RequestID: "a", Source: &msgsource.Source{Origin: "telegram"}},
				{Content: "two", RequestID: "b", Source: &msgsource.Source{Origin: "desktop"}},
			},
			RequestIDs: []string{"a", "b"},
		}
	})
	cw.DrainPending()
	last, ok := cw.PopLast()
	if !ok || last.Source == nil || last.Source.Origin != "desktop" || last.TemporalParts[0].Source.Origin != "telegram" {
		t.Fatalf("message = %#v", last)
	}
}
