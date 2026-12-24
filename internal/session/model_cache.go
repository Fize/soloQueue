package session

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
)

// CacheState says how much prompt-prefix cache a model switch would throw away.
type CacheState string

const (
	// CacheNone: nothing worth keeping (empty or just-compacted context, a
	// provider that does not report caching, or a prefix that was never hit).
	CacheNone CacheState = "none"
	// CacheCold: idle long enough that the provider has dropped the prefix.
	CacheCold CacheState = "cold"
	// CachePartial: the prefix may have been partly evicted.
	CachePartial CacheState = "partial"
	// CacheWarm: the prefix is very likely still cached.
	CacheWarm CacheState = "warm"
)

// LastCall describes the latest main-conversation LLM call of the current
// context, which is what a provider's prefix cache is keyed on.
type LastCall struct {
	At             time.Time `json:"at"`
	InputTokens    int       `json:"input_tokens"`
	CacheHitTokens int       `json:"cache_hit_tokens"`
	// CacheReported is false when the provider does not report cache usage, in
	// which case CacheHitTokens says nothing.
	CacheReported bool `json:"cache_reported"`
	// ProviderID and ModelID identify the model that made the call.
	ProviderID string `json:"provider_id,omitempty"`
	ModelID    string `json:"model_id,omitempty"`
	// CacheProven records that this model has hit its prefix cache since the
	// context was last rewritten. A single call's hit count cannot stand in for
	// it: a call that appends a lot, or one that misses and rebuilds the cache,
	// still leaves a live prefix behind.
	CacheProven bool `json:"cache_proven,omitempty"`
}

// nextLastCall folds one finished call into the record of the previous one.
func nextLastCall(prev *LastCall, u telemetryctx.Usage, now time.Time) *LastCall {
	proven := u.CacheDetailsReported && u.CacheHitTokens >= minCacheablePrefix
	if prev != nil && prev.CacheProven && prev.ProviderID == u.ProviderID && prev.ModelID == u.ModelID {
		proven = proven || u.CacheDetailsReported
	}
	return &LastCall{
		At:             now,
		InputTokens:    u.InputTokens,
		CacheHitTokens: u.CacheHitTokens,
		CacheReported:  u.CacheDetailsReported,
		ProviderID:     u.ProviderID,
		ModelID:        u.ModelID,
		CacheProven:    proven,
	}
}

// CacheAdvice says whether switching away from the model that built the current
// prefix discards a cache. It carries no sizes or durations: those come from the
// last call and would be shown as if they were live.
type CacheAdvice struct {
	State CacheState `json:"state"`
	// Model is the display name of the model the cache was built by.
	Model string `json:"model,omitempty"`
}

// NeedsConfirmation reports that the user should agree before switching.
func (a CacheAdvice) NeedsConfirmation() bool {
	return a.State == CacheWarm || a.State == CachePartial
}

// CacheLossError rejects a model switch that would discard a live prefix cache
// until the caller confirms it.
type CacheLossError struct{ Advice CacheAdvice }

func (e *CacheLossError) Error() string {
	return fmt.Sprintf("the conversation cache was built by %s; switching model discards it, confirm to continue", e.Advice.Model)
}

// IsCacheLoss reports whether err is a CacheLossError and returns it.
func IsCacheLoss(err error) (*CacheLossError, bool) {
	var loss *CacheLossError
	if errors.As(err, &loss) {
		return loss, true
	}
	return nil, false
}

// cacheWindow bounds how long a provider keeps an idle prefix: warm until
// `warm`, possibly evicted until `cold`, gone afterwards.
type cacheWindow struct{ warm, cold time.Duration }

// defaultCacheWindow comes from measured first-call hit rates on a hosted
// DeepSeek endpoint: ~94% within 5 minutes, ~81% within an hour, ~26% after.
var defaultCacheWindow = cacheWindow{warm: 5 * time.Minute, cold: time.Hour}

// cacheWindows overrides the default for providers known to retain longer,
// keyed by the lower-cased host of the provider base URL. The model name is not
// a usable key: third-party hosts serve the same model names with a different
// cache.
var cacheWindows = map[string]cacheWindow{
	// The official DeepSeek API documents retention of hours to days without a
	// guarantee, so these are conservative.
	"api.deepseek.com": {warm: time.Hour, cold: 6 * time.Hour},
}

const (
	// minCacheablePrefix is below every provider's minimum cacheable prefix.
	minCacheablePrefix = 1024
)

func cacheWindowFor(baseURL string) cacheWindow {
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		if w, ok := cacheWindows[strings.ToLower(u.Hostname())]; ok {
			return w
		}
	}
	return defaultCacheWindow
}

// AssessCache classifies the prefix cache left by last, as served by baseURL.
func AssessCache(last *LastCall, baseURL string, now time.Time) CacheAdvice {
	if last == nil || last.InputTokens < minCacheablePrefix || !last.CacheReported || !last.CacheProven {
		return CacheAdvice{State: CacheNone}
	}
	idle := now.Sub(last.At)
	if idle < 0 {
		idle = 0
	}
	advice := CacheAdvice{State: CacheNone}
	w := cacheWindowFor(baseURL)
	switch {
	case idle < w.warm:
		advice.State = CacheWarm
	case idle < w.cold:
		advice.State = CachePartial
	default:
		advice.State = CacheCold
	}
	return advice
}

func resolveSelectionSpec(sel ModelSelection, lookup ModelLookup, def DefaultModelLookup) (ModelSpec, bool) {
	if !sel.IsAuto() {
		if lookup == nil {
			return ModelSpec{}, false
		}
		return lookup(sel.ProviderID, sel.ModelID)
	}
	if def == nil {
		return ModelSpec{}, false
	}
	return def()
}

// AssessModelSwitch reports what moving from cur to next costs. Switching to a
// model served by the same provider under the same API model keeps the cache,
// so a reasoning-effort change is free.
//
// The cache belongs to the model that made the last call. Once the user left
// that model, the cache is already given up: going back to it costs nothing,
// and leaving a model that never ran a call costs nothing either.
func AssessModelSwitch(last *LastCall, cur, next ModelSelection, lookup ModelLookup, def DefaultModelLookup, now time.Time) CacheAdvice {
	curSpec, ok := resolveSelectionSpec(cur, lookup, def)
	if !ok {
		return CacheAdvice{State: CacheNone}
	}
	if last == nil || last.ProviderID != curSpec.ProviderID || last.ModelID != curSpec.APIModel {
		return CacheAdvice{State: CacheNone}
	}
	if nextSpec, ok := resolveSelectionSpec(next, lookup, def); ok &&
		nextSpec.ProviderID == curSpec.ProviderID && nextSpec.APIModel == curSpec.APIModel {
		return CacheAdvice{State: CacheNone}
	}
	advice := AssessCache(last, curSpec.BaseURL, now)
	if advice.State != CacheNone {
		advice.Model = curSpec.Name
		if advice.Model == "" {
			advice.Model = curSpec.APIModel
		}
	}
	return advice
}

// LastCall returns the latest main-conversation call of the current context,
// or nil when there is none (new, cleared or just compacted).
func (s *Session) LastCall() *LastCall {
	if s == nil || s.usageMetaPath == "" {
		return nil
	}
	meta, err := LoadMetaPath(s.usageMetaPath)
	if err != nil || meta == nil {
		return nil
	}
	return meta.LastCall
}

// clearLastCall forgets the cached prefix after clear or compaction rewrote it.
func (s *Session) clearLastCall() {
	if s == nil || s.usageMetaPath == "" {
		return
	}
	if meta, err := LoadMetaPath(s.usageMetaPath); err != nil || meta == nil || meta.LastCall == nil {
		return
	}
	if err := MergeAndSavePath(s.usageMetaPath, func(m *SessionMeta) { m.LastCall = nil }); err != nil && s.logger != nil {
		s.logger.Warn(logger.CatApp, "session last call reset failed", "err", err.Error())
	}
}

// AssessModelChange reports the cache cost of switching this session to next.
func (s *Session) AssessModelChange(next ModelSelection) CacheAdvice {
	s.modelSelMu.RLock()
	lookup, def := s.modelLookup, s.defaultModelLookup
	s.modelSelMu.RUnlock()
	return AssessModelSwitch(s.LastCall(), s.ModelSelection(), next, lookup, def, time.Now())
}

// ChangeModelSelection applies sel like SetModelSelection, but refuses with a
// *CacheLossError while a live prefix cache would be discarded unless confirm.
func (s *Session) ChangeModelSelection(sel ModelSelection, confirm bool) error {
	if err := s.harnessRefusal("model selection"); err != nil {
		return err
	}
	s.modelSelMu.RLock()
	lookup := s.modelLookup
	s.modelSelMu.RUnlock()
	normalized, err := NormalizeModelSelection(sel, lookup)
	if err != nil {
		return err
	}
	if !confirm {
		if advice := s.AssessModelChange(normalized); advice.NeedsConfirmation() {
			return &CacheLossError{Advice: advice}
		}
	}
	return s.SetModelSelection(normalized)
}
