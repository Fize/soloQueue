package engine

import "github.com/xiaobaitu/soloqueue/internal/textdata"
import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const maxAutomaticMemoryChars = 1200

var (
	markdownHeadingPattern = regexp.MustCompile(`(?m)^\s*#{1,6}\s+`)
	spacePattern           = regexp.MustCompile(`\s+`)
	entityTypePattern      = regexp.MustCompile(`[^a-z0-9_]+`)
	subjectKeyPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

var allowedEntityTypes = map[string]bool{
	"entity": true, "person": true, "project": true, "concept": true,
	"tool": true, "file": true, "decision": true, "configuration": true,
	"metric": true, "component": true, "event": true, "location": true,
	"organization": true,
}

// Ingest applies the long-term memory write policy and stores accepted
// candidates. Routine task logs stay in the timeline and short-term memory.
func (e *Engine) Ingest(ctx context.Context, candidate MemoryCandidate) (IngestResult, error) {
	if !e.beginOperation() {
		return IngestResult{}, ErrMemoryDisabled
	}
	defer e.lifecycle.RUnlock()
	normalized, reason := normalizeCandidate(candidate)
	if reason != "" {
		return IngestResult{Action: "skip", Reason: reason}, nil
	}
	if normalized.ReplacesContentHash != "" && normalized.SubjectKey == "" {
		return IngestResult{}, ErrMemoryReplacementInvalid
	}
	if !normalized.ExplicitUserRequest &&
		(normalized.SourceType == SourceAgent || normalized.SourceType == SourceCompaction) &&
		isRoutineTaskRecord(normalized.Content) {
		return IngestResult{Action: "skip", Reason: "routine task result"}, nil
	}

	canonicalHash := hashContent(canonicalizeMemory(normalized.Content))
	hash, isNew, err := e.store.saveCandidate(ctx, normalized, canonicalHash)
	if err != nil {
		return IngestResult{}, err
	}
	if isNew && len(normalized.Entities) > 0 {
		e.indexEntities(ctx, normalized.OwnerType, normalized.OwnerID, normalized.Content, hash, normalized.EventTime, normalized.Entities)
	}
	action := "insert"
	if !isNew {
		action = "skip"
		reason = "duplicate canonical memory in scope"
	} else if normalized.ReplacesContentHash != "" {
		action = "replace"
	}
	return IngestResult{
		Action:      action,
		ContentHash: hash,
		IsNew:       isNew,
		Reason:      reason,
	}, nil
}

func normalizeCandidate(candidate MemoryCandidate) (MemoryCandidate, string) {
	candidate.OwnerType, candidate.OwnerID = normalizeOwner(candidate.OwnerType, candidate.OwnerID)
	if !validOwner(candidate.OwnerType, candidate.OwnerID) {
		return candidate, "invalid memory owner"
	}
	candidate.Content = strings.TrimSpace(candidate.Content)
	candidate.SubjectKey = strings.ToLower(strings.TrimSpace(candidate.SubjectKey))
	candidate.ReplacesContentHash = strings.TrimSpace(candidate.ReplacesContentHash)
	if candidate.Content == "" {
		return candidate, "empty content"
	}
	if candidate.SubjectKey != "" &&
		(len([]rune(candidate.SubjectKey)) > 200 || !subjectKeyPattern.MatchString(candidate.SubjectKey)) {
		return candidate, "invalid subject key"
	}
	if !candidate.ExplicitUserRequest &&
		len([]rune(candidate.Content)) > maxAutomaticMemoryChars {
		return candidate, "automatic memory exceeds size limit"
	}

	switch candidate.MemoryType {
	case MemoryTypePreference, MemoryTypeDecision, MemoryTypeStableFact, MemoryTypeReusableSolution:
	default:
		return candidate, "unsupported memory type"
	}
	switch {
	case candidate.OwnerType == OwnerL1 && candidate.ScopeType == ScopeGlobal:
		candidate.ScopeID = ""
	case candidate.OwnerType == OwnerL2Group && candidate.ScopeType == ScopeTeam &&
		strings.TrimSpace(candidate.ScopeID) == candidate.OwnerID:
		candidate.ScopeID = candidate.OwnerID
	default:
		return candidate, "unsupported scope for memory owner"
	}
	switch candidate.SourceType {
	case SourceExplicit, SourceAgent, SourceCompaction, SourceMigration:
	default:
		return candidate, "unsupported source type"
	}

	now := time.Now()
	if candidate.Date == "" {
		candidate.Date = now.Format("2006-01-02")
	}
	if candidate.EventTime == "" {
		candidate.EventTime = now.Format(time.RFC3339)
	}
	if candidate.Confidence <= 0 {
		candidate.Confidence = 1.0
	}
	if candidate.Confidence > 1 {
		candidate.Confidence = 1
	}
	if candidate.ExpiresAt != "" {
		if _, err := time.Parse(time.RFC3339, candidate.ExpiresAt); err != nil {
			return candidate, fmt.Sprintf("invalid expires_at: %v", err)
		}
	}
	return candidate, ""
}

func canonicalizeMemory(content string) string {
	content = markdownHeadingPattern.ReplaceAllString(content, "")
	content = strings.ToLower(strings.TrimSpace(content))
	return spacePattern.ReplaceAllString(content, " ")
}

func isRoutineTaskRecord(content string) bool {
	lower := strings.ToLower(content)
	routineMarkers := []string{
		textdata.Chinese("routine_layout_complete"), textdata.Chinese("routine_report_complete"), textdata.Chinese("routine_task_complete"), "completed:", "completed ",
		"build completed", "tests passed", "test passed", "commit and push",
		"git commit", textdata.Chinese("routine_output_300dpi"), "output file:", textdata.Chinese("routine_midday_review"), textdata.Chinese("routine_evening_review"),
		textdata.Chinese("routine_premarket_report"),
	}
	for _, marker := range routineMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func normalizeEntityType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = entityTypePattern.ReplaceAllString(value, "_")
	value = strings.Trim(value, "_")
	if !allowedEntityTypes[value] {
		return "entity"
	}
	return value
}
