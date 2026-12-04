package db

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// l1MemoryRow is one L1 memory still stored outside the global scope.
type l1MemoryRow struct {
	hash, status, memoryType, subjectKey, canonicalHash, validFrom, updatedAt string
}

// migrateL1MemoryToGlobal moves every L1 memory into the global scope.
//
// L1 memory has no project level: older builds bound L1 to a project scope
// when SOLOQUEUE_WORK_DIR did not end in ".soloqueue", the legacy cleanup
// could assign a project scope from content, and compaction could write a team
// scope. The L1 capability now reads only the global scope, so such rows would
// otherwise be unreachable. The migration is idempotent and runs every startup.
//
// Rows keep their content hash. An active row that collides with an active
// global row keeps the original revision semantics: for a mutable subject the
// newer revision stays active and the older one is superseded; an identical
// canonical duplicate is superseded by the row already in the global scope.
func migrateL1MemoryToGlobal(tx *sql.Tx) error {
	rows, err := tx.Query(`
		SELECT content_hash, status, memory_type, subject_key, canonical_hash, valid_from, updated_at
		FROM mem_entries
		WHERE owner_type = 'l1' AND (scope_type != 'global' OR scope_id != '')
		ORDER BY valid_from, updated_at, content_hash`)
	if err != nil {
		return fmt.Errorf("select scoped L1 memory: %w", err)
	}
	var pending []l1MemoryRow
	for rows.Next() {
		var r l1MemoryRow
		if err := rows.Scan(&r.hash, &r.status, &r.memoryType, &r.subjectKey, &r.canonicalHash, &r.validFrom, &r.updatedAt); err != nil {
			rows.Close()
			return fmt.Errorf("scan scoped L1 memory: %w", err)
		}
		pending = append(pending, r)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, r := range pending {
		if r.status == "active" {
			if err := resolveGlobalCollision(tx, r, now); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`
			UPDATE mem_entries SET scope_type = 'global', scope_id = '', updated_at = ?
			WHERE content_hash = ?`, now, r.hash); err != nil {
			return fmt.Errorf("move L1 memory %s to global: %w", r.hash, err)
		}
	}

	// Remote-embedding vectors carry their own scope columns; local vectors
	// join mem_entries and need no change.
	hasVectors, err := tableHasColumn(tx, "mem_vec", "scope_type")
	if err != nil {
		return fmt.Errorf("inspect mem_vec scope column: %w", err)
	}
	if hasVectors {
		if _, err := tx.Exec(`
			UPDATE mem_vec SET scope_type = 'global', scope_id = ''
			WHERE owner_type = 'l1' AND (scope_type != 'global' OR scope_id != '')`); err != nil {
			return fmt.Errorf("move L1 vectors to global: %w", err)
		}
	}
	return nil
}

// resolveGlobalCollision supersedes whichever side loses when an active row
// joins the global scope, so the active-subject unique index stays satisfied
// and duplicates do not stay active twice.
func resolveGlobalCollision(tx *sql.Tx, r l1MemoryRow, now string) error {
	subjectUnique := r.subjectKey != "" &&
		(r.memoryType == "preference" || r.memoryType == "decision" || r.memoryType == "stable_fact")
	if subjectUnique {
		var otherHash, otherValidFrom, otherUpdatedAt string
		err := tx.QueryRow(`
			SELECT content_hash, valid_from, updated_at FROM mem_entries
			WHERE owner_type = 'l1' AND owner_id = '' AND scope_type = 'global' AND scope_id = ''
			  AND status = 'active' AND memory_type = ? AND subject_key = ?
			LIMIT 1`, r.memoryType, r.subjectKey).Scan(&otherHash, &otherValidFrom, &otherUpdatedAt)
		switch {
		case err == sql.ErrNoRows:
		case err != nil:
			return fmt.Errorf("lookup global subject for %s: %w", r.hash, err)
		case memoryNewer(r.validFrom, r.updatedAt, otherValidFrom, otherUpdatedAt):
			return supersede(tx, otherHash, r.hash, r.validFrom, now)
		default:
			return supersede(tx, r.hash, otherHash, otherValidFrom, now)
		}
	}
	if r.canonicalHash == "" {
		return nil
	}
	var duplicate string
	err := tx.QueryRow(`
		SELECT content_hash FROM mem_entries
		WHERE owner_type = 'l1' AND owner_id = '' AND scope_type = 'global' AND scope_id = ''
		  AND status = 'active' AND canonical_hash = ?
		LIMIT 1`, r.canonicalHash).Scan(&duplicate)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lookup global duplicate for %s: %w", r.hash, err)
	}
	return supersede(tx, r.hash, duplicate, "", now)
}

func supersede(tx *sql.Tx, oldHash, newHash, validUntil, now string) error {
	if validUntil == "" {
		validUntil = now
	}
	if _, err := tx.Exec(`
		UPDATE mem_entries
		SET status = 'superseded', supersedes_hash = ?, valid_until = ?, updated_at = ?
		WHERE content_hash = ?`, newHash, validUntil, now, oldHash); err != nil {
		return fmt.Errorf("supersede memory %s: %w", oldHash, err)
	}
	return nil
}

// memoryNewer reports whether revision a is newer than revision b, comparing
// valid_from first and updated_at as the tie-breaker.
func memoryNewer(aValidFrom, aUpdatedAt, bValidFrom, bUpdatedAt string) bool {
	if c := compareMemoryTime(aValidFrom, bValidFrom); c != 0 {
		return c > 0
	}
	return compareMemoryTime(aUpdatedAt, bUpdatedAt) > 0
}

func compareMemoryTime(a, b string) int {
	at, aok := parseMemoryTime(a)
	bt, bok := parseMemoryTime(b)
	if aok && bok {
		return at.Compare(bt)
	}
	return strings.Compare(a, b)
}

func parseMemoryTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
