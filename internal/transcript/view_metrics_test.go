package transcript

import "testing"

func TestItemDoneCarriesMetrics(t *testing.T) {
	v := NewView()
	id := OutputItemID("r1", 0)
	v.Apply(Frame{Seq: 1, Kind: KindItemDelta, RequestID: "r1", ItemID: id, Channel: ChannelContent, Text: "hi"})
	v.Apply(Frame{Seq: 2, Kind: KindItemDone, RequestID: "r1", ItemID: id,
		Metrics: &Metrics{TTFTMS: 700, GenMS: 1000, CompletionTokens: 42}})
	m := v.Items[id].Metrics
	if m == nil || m.CompletionTokens != 42 || m.TTFTMS != 700 {
		t.Fatalf("metrics not recorded: %+v", m)
	}
}
