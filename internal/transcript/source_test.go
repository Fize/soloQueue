package transcript

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/memory/timeline"
	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

var tgGroup = &msgsource.Source{Origin: "telegram", ChatKind: msgsource.ChatGroup, ChatTitle: "Team", SenderName: "Alice"}

func TestViewCarriesSourceFromQueuedToCommitted(t *testing.T) {
	v := NewView()
	v.Apply(Frame{Seq: 1, Kind: KindInputQueued, RequestID: "r", Text: "hi", Origin: "telegram", Source: tgGroup})
	if p := v.Pending["r"]; p == nil || p.Source == nil || p.Source.ChatTitle != "Team" {
		t.Fatalf("pending = %#v", p)
	}
	v.Apply(Frame{Seq: 2, Kind: KindInputCommitted, RequestID: "r", ItemID: "in:r", Text: "hi", Source: tgGroup})
	items := v.List()
	if len(items) != 1 || items[0].Source == nil || *items[0].Source != *tgGroup {
		t.Fatalf("items = %#v", items)
	}
}

func TestViewKeepsPerPartSourceOfAggregatedInput(t *testing.T) {
	web := &msgsource.Source{Origin: "desktop"}
	v := NewView()
	v.Apply(Frame{Seq: 3, Kind: KindInputCommitted, RequestID: "b", ItemID: "in:b", RequestIDs: []string{"a", "b"},
		Parts: []InputPart{
			{RequestID: "a", ItemID: "in:a", Text: "one", Source: tgGroup},
			{RequestID: "b", ItemID: "in:b", Text: "two", Source: web},
		}})
	items := v.List()
	if len(items) != 2 || items[0].Source.Origin != "telegram" || items[1].Source.Origin != "desktop" {
		t.Fatalf("items = %#v", items)
	}
}

func TestBuildRestoresPersistedSource(t *testing.T) {
	events := []timeline.Event{
		msgEvent(ts(0), timeline.MessagePayload{Role: "user", Content: "q", RequestID: "r1", ItemID: "in:r1", Seq: 1, Source: tgGroup}),
		msgEvent(ts(1), timeline.MessagePayload{Role: "user", Content: "one\n\ntwo", RequestID: "r3", ItemID: "in:r3", Seq: 2,
			TemporalParts: []timeline.TemporalPartPayload{
				{Content: "one", RequestID: "r2", Source: &msgsource.Source{Origin: "qq", ChatKind: msgsource.ChatGroup}},
				{Content: "two", RequestID: "r3", Source: &msgsource.Source{Origin: "desktop"}},
			}}),
		msgEvent(ts(2), timeline.MessagePayload{Role: "user", Content: "legacy"}),
	}
	items := Build(events, BuildOptions{})
	if got := itemIDs(items); got != "in:r1,in:r2,in:r3,legacy:2" {
		t.Fatalf("ids = %s", got)
	}
	if items[0].Source == nil || items[0].Source.SenderName != "Alice" {
		t.Fatalf("stamped source = %#v", items[0].Source)
	}
	if items[1].Source.Origin != "qq" || items[2].Source.Origin != "desktop" {
		t.Fatalf("part sources = %#v %#v", items[1].Source, items[2].Source)
	}
	if items[3].Source != nil {
		t.Fatalf("legacy row without source = %#v", items[3].Source)
	}
}

func TestSourceIsOmittedFromJSONWhenAbsent(t *testing.T) {
	data, err := json.Marshal(Item{ID: "in:r", Kind: ItemUser})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "source") {
		t.Fatalf("json = %s", data)
	}
}
