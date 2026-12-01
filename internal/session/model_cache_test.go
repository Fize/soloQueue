package session

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
)

func cacheLookup(providerID, modelID string) (ModelSpec, bool) {
	switch providerID + ":" + modelID {
	case "ds:a":
		return ModelSpec{ProviderID: "ds", BaseURL: "https://api.deepseek.com/v1", APIModel: "m1", ReasoningEfforts: []string{"low", "high"}}, true
	case "ds:a2":
		return ModelSpec{ProviderID: "ds", BaseURL: "https://api.deepseek.com/v1", APIModel: "m1", ReasoningEfforts: []string{"low", "high"}}, true
	case "ds:b":
		return ModelSpec{ProviderID: "ds", BaseURL: "https://api.deepseek.com/v1", APIModel: "m2"}, true
	case "tc:a":
		return ModelSpec{ProviderID: "tc", BaseURL: "https://tc.example.com/v1", APIModel: "m1"}, true
	}
	return ModelSpec{}, false
}

func cacheDefault() (ModelSpec, bool) { return cacheLookup("tc", "a") }

func hotCall(now time.Time, idle time.Duration) *LastCall {
	return &LastCall{At: now.Add(-idle), InputTokens: 20000, CacheHitTokens: 19000, CacheReported: true, CacheProven: true}
}

func TestAssessCache(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	const tc = "https://tc.example.com/v1"
	const ds = "https://API.deepseek.com/v1"
	tests := []struct {
		name string
		last *LastCall
		url  string
		want CacheState
	}{
		{"no call yet", nil, tc, CacheNone},
		{"warm default", hotCall(now, time.Minute), tc, CacheWarm},
		{"partial default", hotCall(now, 30*time.Minute), tc, CachePartial},
		{"cold default", hotCall(now, 2*time.Hour), tc, CacheCold},
		{"deepseek stays warm at 30m", hotCall(now, 30*time.Minute), ds, CacheWarm},
		{"deepseek partial at 3h", hotCall(now, 3*time.Hour), ds, CachePartial},
		{"deepseek cold at 7h", hotCall(now, 7*time.Hour), ds, CacheCold},
		{"tiny context", &LastCall{At: now, InputTokens: 500, CacheHitTokens: 500, CacheReported: true, CacheProven: true}, tc, CacheNone},
		{"cache never hit", &LastCall{At: now, InputTokens: 133013, CacheHitTokens: 187, CacheReported: true}, tc, CacheNone},
		{"cache not reported", &LastCall{At: now, InputTokens: 20000, CacheHitTokens: 20000, CacheProven: true}, tc, CacheNone},
		{"a missing call still leaves a live prefix", &LastCall{At: now, InputTokens: 140422, CacheHitTokens: 300, CacheReported: true, CacheProven: true}, tc, CacheWarm},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AssessCache(tt.last, tt.url, now).State; got != tt.want {
				t.Fatalf("state = %s, want %s", got, tt.want)
			}
		})
	}
	if got := AssessCache(hotCall(now, 90*time.Second), "https://tc.example.com", now); got.State != CacheWarm {
		t.Fatalf("advice = %+v", got)
	}
}

func TestAssessModelSwitch(t *testing.T) {
	now := time.Now()
	sel := func(p, m, e string) ModelSelection {
		return ModelSelection{ProviderID: p, ModelID: m, ReasoningEffort: e}
	}
	tests := []struct {
		name      string
		cur, next ModelSelection
		// lastBy is the model that made the last call; it defaults to cur.
		lastBy ModelSelection
		want   CacheState
	}{
		{"effort only", sel("ds", "a", "low"), sel("ds", "a", "high"), ModelSelection{}, CacheNone},
		{"alias of the same api model", sel("ds", "a", ""), sel("ds", "a2", ""), ModelSelection{}, CacheNone},
		{"other api model", sel("ds", "a", ""), sel("ds", "b", ""), ModelSelection{}, CacheWarm},
		{"other provider", sel("ds", "a", ""), sel("tc", "a", ""), ModelSelection{}, CacheWarm},
		{"auto to the same default", ModelSelection{}, sel("tc", "a", ""), ModelSelection{}, CacheNone},
		{"auto away to another model", ModelSelection{}, sel("ds", "b", ""), ModelSelection{}, CacheWarm},
		{"model back to auto", sel("ds", "a", ""), ModelSelection{}, ModelSelection{}, CacheWarm},
		{"unknown current model", sel("gone", "x", ""), sel("ds", "b", ""), ModelSelection{}, CacheNone},
		// The user already left ds:a for ds:b without sending anything.
		{"back to the model that holds the cache", sel("ds", "b", ""), sel("ds", "a", ""), sel("ds", "a", ""), CacheNone},
		{"on to a third model after leaving the cached one", sel("ds", "b", ""), sel("tc", "a", ""), sel("ds", "a", ""), CacheNone},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			owner := tt.lastBy
			if owner == (ModelSelection{}) {
				owner = tt.cur
			}
			spec, _ := resolveSelectionSpec(owner, cacheLookup, cacheDefault)
			last := hotCall(now, time.Minute)
			last.ProviderID, last.ModelID = spec.ProviderID, spec.APIModel
			if got := AssessModelSwitch(last, tt.cur, tt.next, cacheLookup, cacheDefault, now).State; got != tt.want {
				t.Fatalf("state = %s, want %s", got, tt.want)
			}
		})
	}
}

func newCacheSession(t *testing.T) *Session {
	t.Helper()
	s := NewSession("l2:c", "team", nil, nil, nil, newTestLog(t))
	s.usageMetaPath = filepath.Join(t.TempDir(), "l2-c", MetaFileName)
	s.modelLookup = cacheLookup
	s.defaultModelLookup = cacheDefault
	return s
}

func chatUsage(input, hit int) telemetryctx.Usage { return chatUsageBy("m1", input, hit) }

// chatUsageBy is a finished chat call served by the API model apiModel of "ds".
func chatUsageBy(apiModel string, input, hit int) telemetryctx.Usage {
	return telemetryctx.Usage{InputTokens: input, TotalTokens: input, CacheHitTokens: hit, CacheDetailsReported: true, UsageType: "chat", ProviderID: "ds", ModelID: apiModel}
}

func TestNextLastCallProvesCacheOncePerModel(t *testing.T) {
	now := time.Now()
	first := nextLastCall(nil, chatUsage(20000, 0), now)
	if first.CacheProven {
		t.Fatal("a first call with no hit proves nothing")
	}
	hit := nextLastCall(first, chatUsage(40000, 20000), now)
	if !hit.CacheProven {
		t.Fatal("a call that hit must prove the cache")
	}
	miss := nextLastCall(hit, chatUsage(60000, 100), now)
	if !miss.CacheProven {
		t.Fatal("a later call that missed must not forget the proof")
	}
	other := chatUsage(60000, 100)
	other.ModelID = "m2"
	if nextLastCall(miss, other, now).CacheProven {
		t.Fatal("another model starts unproven")
	}
	silent := chatUsage(60000, 0)
	silent.CacheDetailsReported = false
	if nextLastCall(miss, silent, now).CacheProven {
		t.Fatal("an unreported call must not keep the proof")
	}
}

func TestChangeModelSelectionRequiresConfirmationForWarmCache(t *testing.T) {
	s := newCacheSession(t)
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "b"}, false); err != nil {
		t.Fatalf("switch with no history: %v", err)
	}
	s.recordUsage(0, chatUsageBy("m2", 20000, 19000)) // ds:b ran the last call

	err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "a"}, false)
	loss, ok := IsCacheLoss(err)
	if !ok {
		t.Fatalf("err = %v, want cache loss", err)
	}
	if loss.Advice.State != CacheWarm || loss.Advice.Model != "m2" {
		t.Fatalf("advice = %+v", loss.Advice)
	}
	if got := s.ModelSelection().ModelID; got != "b" {
		t.Fatalf("selection changed to %q without confirmation", got)
	}
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "a"}, true); err != nil {
		t.Fatalf("confirmed switch: %v", err)
	}
	if got := s.ModelSelection().ModelID; got != "a" {
		t.Fatalf("selection = %q after confirmation", got)
	}
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "a", ReasoningEffort: "high"}, false); err != nil {
		t.Fatalf("effort-only switch must not ask: %v", err)
	}
}

func TestChangeModelSelectionValidationBeatsCacheLoss(t *testing.T) {
	s := newCacheSession(t)
	s.recordUsage(0, chatUsage(20000, 19000))
	err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "missing"}, false)
	if err == nil {
		t.Fatal("expected an error")
	}
	if _, ok := IsCacheLoss(err); ok {
		t.Fatalf("an invalid model must fail validation, got %v", err)
	}
}

func TestLastCallIgnoresSideCallsAndStaleSegments(t *testing.T) {
	s := newCacheSession(t)
	side := chatUsage(20000, 19000)
	side.UsageType = "compactor"
	s.recordUsage(0, side)
	if s.LastCall() != nil {
		t.Fatal("a non-chat call must not count as the conversation prefix")
	}
	s.usageIndex = 1
	s.recordUsage(0, chatUsage(20000, 19000))
	if s.LastCall() != nil {
		t.Fatal("a call from a closed segment must not count")
	}
	s.recordUsage(1, chatUsage(20000, 19000))
	if s.LastCall() == nil {
		t.Fatal("a chat call in the current segment must count")
	}
}

func TestCompactionAndClearDropTheLastCall(t *testing.T) {
	s := newCacheSession(t)
	s.recordUsage(0, chatUsage(20000, 19000))
	s.advanceUsageSegment()
	if s.LastCall() != nil {
		t.Fatal("compaction must drop the last call")
	}
	s.recordUsage(1, chatUsage(20000, 19000))
	if s.LastCall() == nil {
		t.Fatal("the call after compaction must be recorded")
	}
	s.clearLastCall()
	if s.LastCall() != nil {
		t.Fatal("clear must drop the last call")
	}
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "b"}, false); err != nil {
		t.Fatalf("switch after compact/clear must not ask: %v", err)
	}
}

func TestModelCommandAsksBeforeDiscardingCache(t *testing.T) {
	s := newCacheSession(t)
	// Auto resolves to the default model, tc:a.
	usage := chatUsage(20000, 19000)
	usage.ProviderID = "tc"
	s.recordUsage(0, usage)

	reply := s.ModelCommand("ds:b")
	if !strings.Contains(reply, "Model not changed") || !strings.Contains(reply, "/model ds:b --yes") {
		t.Fatalf("reply = %q", reply)
	}
	if !s.ModelSelection().IsAuto() {
		t.Fatal("selection changed without --yes")
	}
	if reply := s.ModelCommand("ds:b --yes"); !strings.HasPrefix(reply, "Model: ds:b") {
		t.Fatalf("confirmed reply = %q", reply)
	}
	if got := s.ModelSelection().ModelID; got != "b" {
		t.Fatalf("selection = %q", got)
	}
	var loss *CacheLossError
	if !errors.As(&CacheLossError{}, &loss) {
		t.Fatal("CacheLossError must be matchable with errors.As")
	}
}

// Leaving a model without sending anything must not cost a second prompt when
// the user returns: the cache never left the model that made the last call.
func TestSwitchingBackBeforeAnyCallDoesNotAskAgain(t *testing.T) {
	s := newCacheSession(t)
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "a"}, false); err != nil {
		t.Fatalf("select a: %v", err)
	}
	s.recordUsage(0, chatUsageBy("m1", 20000, 19000)) // ds:a warms its cache

	if _, ok := IsCacheLoss(s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "b"}, false)); !ok {
		t.Fatal("leaving the model with a warm cache must ask")
	}
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "b"}, true); err != nil {
		t.Fatalf("confirmed switch: %v", err)
	}
	// No message was sent on b. Going back to a loses nothing, and neither does
	// moving on to a third model.
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "tc", ModelID: "a"}, false); err != nil {
		t.Fatalf("b -> tc:a before any call must not ask: %v", err)
	}
	if err := s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "a"}, false); err != nil {
		t.Fatalf("back to a before any call must not ask: %v", err)
	}

	// a still holds the only live cache, so leaving it again asks again.
	if _, ok := IsCacheLoss(s.ChangeModelSelection(ModelSelection{ProviderID: "ds", ModelID: "b"}, false)); !ok {
		t.Fatal("leaving a again while its cache is still live must ask")
	}
}

// Walks a chain of switches across three models and checks, at every step,
// whether the user is asked. Only the model that made the last call holds a
// cache worth protecting.
func TestSwitchChainAcrossThreeModels(t *testing.T) {
	s := newCacheSession(t)
	a := ModelSelection{ProviderID: "ds", ModelID: "a"}
	b := ModelSelection{ProviderID: "ds", ModelID: "b"}
	c := ModelSelection{ProviderID: "tc", ModelID: "a"}
	call := func(provider, apiModel string) {
		u := chatUsageBy(apiModel, 20000, 19000)
		u.ProviderID = provider
		s.recordUsage(0, u)
	}
	steps := []struct {
		name    string
		act     func()
		to      ModelSelection
		wantAsk bool
	}{
		{"a runs", func() { call("ds", "m1") }, b, true},
		{"b chosen, nothing sent: on to c", nil, c, false},
		{"c chosen, nothing sent: back to a", nil, a, false},
		{"a again, nothing sent: to b", nil, b, true},
		{"b runs", func() { call("ds", "m2") }, c, true},
		{"c chosen, nothing sent: back to b", nil, b, false},
		{"b compacted away", func() { s.advanceUsageSegment() }, a, false},
	}
	// Start on a.
	if err := s.ChangeModelSelection(a, true); err != nil {
		t.Fatal(err)
	}
	for _, st := range steps {
		if st.act != nil {
			st.act()
		}
		// Segment moves on after compaction, keep the session in step.
		err := s.ChangeModelSelection(st.to, false)
		_, asked := IsCacheLoss(err)
		if err != nil && !asked {
			t.Fatalf("%s: %v", st.name, err)
		}
		if asked != st.wantAsk {
			t.Fatalf("%s: asked = %v, want %v", st.name, asked, st.wantAsk)
		}
		if asked {
			if err := s.ChangeModelSelection(st.to, true); err != nil {
				t.Fatalf("%s: confirm: %v", st.name, err)
			}
		}
	}
}
