package server

import (
	"context"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
)

// profileEvidenceScan is how many of the most recent active memories are
// examined. Keyword search is deliberately not used: FTS requires every query
// term to appear, which natural-language queries (and non-English text) rarely
// satisfy, so recency plus a type filter is both simpler and more reliable.
const profileEvidenceScan = 200

// ProfileEvidenceFromEngine returns a ProfileEvidence that reads the most recent
// L1 global long-term memories that state facts, preferences or decisions and
// were recorded after since. The model decides which of them concern the user's
// profile. getEngine is called per request because the engine can be replaced
// at runtime; it may return nil when memory is disabled.
func ProfileEvidenceFromEngine(getEngine func() *engine.Engine) ProfileEvidence {
	return func(ctx context.Context, since time.Time) ([]prompt.ProfileEvidenceItem, error) {
		eng := getEngine()
		if eng == nil {
			return nil, nil
		}
		entries, err := eng.BindL1(engine.ScopeGlobal, "", true).Timeline(ctx, "", "", profileEvidenceScan)
		if err != nil {
			return nil, err
		}
		var items []prompt.ProfileEvidenceItem
		for _, e := range entries {
			if usableProfileEvidence(e) && recordedAfter(e, since) {
				items = append(items, prompt.ProfileEvidenceItem{Content: e.Content, Date: e.Date})
			}
		}
		return items, nil
	}
}

// recordedAfter reports whether the entry was written after since. created_at
// (the write time, UTC) is used rather than event_time, which can be backdated.
// An entry whose write time cannot be read is kept: offering it costs the user
// one reviewed suggestion, hiding it could lose a real change.
func recordedAfter(e engine.MemoryEntry, since time.Time) bool {
	if since.IsZero() {
		return true
	}
	created, err := time.ParseInLocation("2006-01-02 15:04:05", e.CreatedAt, time.UTC)
	if err != nil {
		created, err = time.Parse(time.RFC3339, e.CreatedAt)
	}
	if err != nil {
		return true
	}
	return created.After(since)
}

// usableProfileEvidence keeps active facts, preferences and decisions. Legacy
// notes and reusable solutions are about work, not about the user.
func usableProfileEvidence(e engine.MemoryEntry) bool {
	if e.Status != engine.StatusActive {
		return false
	}
	switch e.MemoryType {
	case engine.MemoryTypePreference, engine.MemoryTypeStableFact, engine.MemoryTypeDecision:
		return true
	}
	return false
}
