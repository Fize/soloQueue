package errand

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// SyncItem is one todo as an external list reports it.
type SyncItem struct {
	ExternalID string
	Title      string
	Notes      string
	URL        string
	DueAt      *time.Time
	// Completed means the todo is done at its source.
	Completed bool
}

// SyncOutcome says what Upsert did with an item.
type SyncOutcome string

const (
	SyncCreated   SyncOutcome = "created"
	SyncUpdated   SyncOutcome = "updated"
	SyncUnchanged SyncOutcome = "unchanged"
	// SyncSkipped is a todo already completed at its source that was never
	// imported.
	SyncSkipped SyncOutcome = "skipped"
)

var sourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,39}$`)

// ValidateSource checks the name of an external source. "local" and "chat"
// belong to errands made in SoloQueue and can never be synced.
func ValidateSource(source string) error {
	if !sourcePattern.MatchString(source) {
		return fmt.Errorf("%w: source must be 1-40 lowercase letters, digits, '.', '_' or '-'", ErrInvalid)
	}
	if source == "local" || source == "chat" {
		return fmt.Errorf("%w: source %q is reserved", ErrInvalid, source)
	}
	return nil
}

// Upsert writes one external todo, keyed by source and external id, so that
// syncing the same list again never duplicates an errand. An update only
// touches title, notes, due date, link and source state; a todo completed at
// the source closes an errand that has not started.
func (s *Store) Upsert(ctx context.Context, source string, it SyncItem, runID string) (*Errand, SyncOutcome, error) {
	if err := ValidateSource(source); err != nil {
		return nil, "", err
	}
	it.ExternalID = strings.TrimSpace(it.ExternalID)
	if it.ExternalID == "" {
		return nil, "", fmt.Errorf("%w: external id is required", ErrInvalid)
	}
	title, err := validateTitle(it.Title)
	if err != nil {
		return nil, "", err
	}
	if err := validateNotes(it.Notes); err != nil {
		return nil, "", err
	}
	it.Title = title

	cur, err := s.findExternal(ctx, source, it.ExternalID)
	if errors.Is(err, ErrNotFound) {
		if it.Completed {
			return nil, SyncSkipped, nil
		}
		e, err := s.Create(ctx, CreateInput{Title: it.Title, Notes: it.Notes, DueAt: it.DueAt,
			Source: source, ExternalID: it.ExternalID, ExternalURL: it.URL, Origin: OriginSync})
		if err != nil {
			return nil, "", err
		}
		if err := s.markSynced(ctx, e.ID, "active"); err != nil {
			return nil, "", err
		}
		e, err = s.Get(ctx, e.ID)
		return e, SyncCreated, err
	}
	if err != nil {
		return nil, "", err
	}

	state := "active"
	if it.Completed {
		state = "completed"
	}
	var changed []string
	if cur.Title != it.Title {
		changed = append(changed, "title")
	}
	if cur.Notes != it.Notes {
		changed = append(changed, "notes")
	}
	if !sameDue(cur.DueAt, it.DueAt) {
		changed = append(changed, "due date")
	}
	if strings.TrimSpace(it.URL) != cur.ExternalURL {
		changed = append(changed, "link")
	}
	reopened := cur.SourceState != "active" && state == "active"
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		if _, err := tx.ExecContext(ctx, `UPDATE errands SET title = ?, notes = ?, due_at = ?, external_url = ?,
			last_synced_at = ?, updated_at = CASE WHEN ? THEN ? ELSE updated_at END WHERE id = ?`,
			it.Title, it.Notes, formatNullTime(it.DueAt), strings.TrimSpace(it.URL), formatTime(now),
			len(changed) > 0, formatTime(now), cur.ID); err != nil {
			return fmt.Errorf("errand store: upsert: %w", err)
		}
		if len(changed) > 0 {
			if err := insertEvent(ctx, tx, now, cur.ID, ActorSync, EventSync, "updated from "+source+": "+strings.Join(changed, ", "), runID); err != nil {
				return err
			}
		}
		if reopened {
			if _, err := tx.ExecContext(ctx, `UPDATE errands SET source_state = 'active' WHERE id = ?`, cur.ID); err != nil {
				return err
			}
			return insertEvent(ctx, tx, now, cur.ID, ActorSync, EventSync, "active again at "+source, runID)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	outcome := SyncUnchanged
	if len(changed) > 0 || reopened {
		outcome = SyncUpdated
		s.publish(Change{ErrandID: cur.ID, Status: cur.Status, SessionID: cur.SessionID})
	}
	if it.Completed && cur.SourceState == "active" {
		if err := s.sourceGone(ctx, cur.ID, source, "completed", runID); err != nil {
			return nil, "", err
		}
		outcome = SyncUpdated
	}
	e, err := s.Get(ctx, cur.ID)
	return e, outcome, err
}

// Reconcile handles todos that have disappeared from a source: every active
// errand of the source whose external id is not in seen is marked removed.
// seen must hold every id the source still has; an empty list is refused,
// because a failed read would otherwise close the whole list.
func (s *Store) Reconcile(ctx context.Context, source string, seen []string, runID string) ([]Errand, error) {
	if err := ValidateSource(source); err != nil {
		return nil, err
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("%w: reconcile needs the ids the source still has; refusing an empty list", ErrInvalid)
	}
	keep := make(map[string]bool, len(seen))
	for _, id := range seen {
		keep[strings.TrimSpace(id)] = true
	}
	all, err := s.List(ctx, ListFilter{Source: source})
	if err != nil {
		return nil, err
	}
	var gone []Errand
	for _, e := range all {
		if e.SourceState != "active" || keep[e.ExternalID] {
			continue
		}
		if err := s.sourceGone(ctx, e.ID, source, "removed", runID); err != nil {
			return gone, err
		}
		if cur, err := s.Get(ctx, e.ID); err == nil {
			gone = append(gone, *cur)
		}
	}
	return gone, nil
}

// sourceGone records that a todo was completed or removed at its source. An
// errand that has not started is cancelled; work in progress is never
// interrupted, it only gets an event.
func (s *Store) sourceGone(ctx context.Context, id, source, state, runID string) error {
	e, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE errands SET source_state = ? WHERE id = ?`, state, id)
		return err
	}); err != nil {
		return fmt.Errorf("errand store: source state: %w", err)
	}
	note := fmt.Sprintf("%s at %s", state, source)
	if err := s.closeUnstarted(ctx, e, note, runID); err != nil {
		return err
	}
	// The parts of a split todo are the same work: the ones not started yet
	// are cancelled, and the split errand closes once its parts have.
	parts, err := s.Parts(ctx, id)
	if err != nil {
		return err
	}
	for i := range parts {
		if parts[i].Status.Terminal() {
			continue
		}
		if err := s.closeUnstarted(ctx, &parts[i], note+" (the errand this is part of)", runID); err != nil {
			return err
		}
	}
	return nil
}

// closeUnstarted cancels an errand that has not started and only records the
// note on one that has.
func (s *Store) closeUnstarted(ctx context.Context, e *Errand, note, runID string) error {
	if e.Status == StatusInbox || e.Status == StatusTodo {
		_, err := s.Transition(ctx, e.ID, StatusCancelled, ActorSync, note)
		return err
	}
	if e.Status == StatusSplit {
		note += "; parts not started yet are cancelled"
	} else if !e.Status.Terminal() {
		note += "; the errand keeps its status"
	}
	_, err := s.AppendEvent(ctx, e.ID, ActorSync, EventSync, note, runID)
	return err
}

func (s *Store) findExternal(ctx context.Context, source, externalID string) (*Errand, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+errandColumns+` FROM errands WHERE source = ? AND external_id = ?`, source, externalID)
	e, err := scanErrand(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return e, err
}

func (s *Store) markSynced(ctx context.Context, id, state string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE errands SET source_state = ?, last_synced_at = ? WHERE id = ?`, state, formatTime(s.now()), id)
		return err
	})
}

func sameDue(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}
