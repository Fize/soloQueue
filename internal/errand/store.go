package errand

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
)

const (
	maxTitleRunes = 200
	maxNotesBytes = 64 << 10
	maxEventBytes = 64 << 10
)

// Change describes a committed change so observers (the WebSocket hub, and
// later the Runner) can react without polling.
type Change struct {
	ErrandID  string `json:"id"`
	Status    Status `json:"status,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Deleted   bool   `json:"deleted,omitempty"`
}

// ProjectChecker rejects a project that cannot host errand work, for example
// one that does not exist or is not a git repository.
type ProjectChecker func(ctx context.Context, projectID string) error

// Store persists errands and their events in the shared SQLite database.
// Writes hold the database-wide write mutex shared with the other stores.
type Store struct {
	db  *sql.DB
	wmu *sync.Mutex
	now func() time.Time

	hookMu       sync.RWMutex
	onChange     []func(Change)
	checkProject ProjectChecker
}

// NewStore creates a Store on the shared database.
func NewStore(d *db.DB) *Store {
	return &Store{db: d.DB, wmu: &d.WMu, now: time.Now}
}

// OnChange registers an observer called after every committed change. It
// must not block.
func (s *Store) OnChange(fn func(Change)) {
	if fn == nil {
		return
	}
	s.hookMu.Lock()
	s.onChange = append(s.onChange, fn)
	s.hookMu.Unlock()
}

// SetProjectChecker installs the check applied whenever an errand is queued.
func (s *Store) SetProjectChecker(fn ProjectChecker) {
	s.hookMu.Lock()
	s.checkProject = fn
	s.hookMu.Unlock()
}

func (s *Store) publish(c Change) {
	s.hookMu.RLock()
	observers := append([]func(Change){}, s.onChange...)
	s.hookMu.RUnlock()
	for _, fn := range observers {
		fn(c)
	}
}

func (s *Store) projectChecker() ProjectChecker {
	s.hookMu.RLock()
	defer s.hookMu.RUnlock()
	return s.checkProject
}

// ─── Inputs ──────────────────────────────────────────────────────────────

// CreateInput holds the fields of a new errand. New errands start in inbox.
type CreateInput struct {
	Title       string
	Notes       string
	Priority    int
	DueAt       *time.Time
	ProjectID   string
	TargetTeam  string
	ParentID    string
	Source      string
	ExternalID  string
	ExternalURL string
	Origin      string
}

// UpdateInput changes descriptive fields; nil leaves a field unchanged.
// Status changes go through Transition.
type UpdateInput struct {
	Title      *string
	Notes      *string
	Priority   *int
	DueAt      **time.Time
	ProjectID  *string
	TargetTeam *string
}

// ListFilter narrows List. Empty fields do not filter.
type ListFilter struct {
	Statuses  []Status
	ProjectID string
	Source    string
	Limit     int
}

func validateTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("%w: title is required", ErrInvalid)
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return "", fmt.Errorf("%w: title must be at most %d characters", ErrInvalid, maxTitleRunes)
	}
	return title, nil
}

func validateNotes(notes string) error {
	if len(notes) > maxNotesBytes {
		return fmt.Errorf("%w: notes must be at most %d bytes", ErrInvalid, maxNotesBytes)
	}
	return nil
}

// ─── Queries ─────────────────────────────────────────────────────────────

const errandColumns = `id, parent_id, title, notes, status, priority, due_at,
	project_id, target_team, session_id, base_ref, base_commit, branch, worktree_path, worktree_state,
	source, external_id, external_url, source_state, origin,
	lease_until, stall_count, finished_at, last_synced_at, created_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanErrand(r rowScanner) (*Errand, error) {
	var e Errand
	var status string
	var due, lease, finished, synced sql.NullString
	var created, updated string
	err := r.Scan(&e.ID, &e.ParentID, &e.Title, &e.Notes, &status, &e.Priority, &due,
		&e.ProjectID, &e.TargetTeam, &e.SessionID, &e.BaseRef, &e.BaseCommit, &e.Branch, &e.WorktreePath, &e.WorktreeState,
		&e.Source, &e.ExternalID, &e.ExternalURL, &e.SourceState, &e.Origin,
		&lease, &e.StallCount, &finished, &synced, &created, &updated)
	if err != nil {
		return nil, err
	}
	e.Status = Status(status)
	e.DueAt = parseNullTime(due)
	e.LeaseUntil = parseNullTime(lease)
	e.FinishedAt = parseNullTime(finished)
	e.LastSyncedAt = parseNullTime(synced)
	e.CreatedAt = parseTime(created)
	e.UpdatedAt = parseTime(updated)
	return &e, nil
}

// timeLayout is fixed width so that times stored as text sort in time order;
// RFC3339Nano drops trailing zeros, which makes "…05.1Z" sort after
// "…05.1002Z".
const timeLayout = "2006-01-02T15:04:05.000000000Z"

func formatTime(t time.Time) string { return t.UTC().Format(timeLayout) }

func formatNullTime(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return formatTime(*t)
}

func parseTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	// Rows written by SQLite defaults use "YYYY-MM-DD HH:MM:SS" in UTC.
	if t, err := time.ParseInLocation(time.DateTime, s, time.UTC); err == nil {
		return t
	}
	return time.Time{}
}

func parseNullTime(v sql.NullString) *time.Time {
	if !v.Valid || v.String == "" {
		return nil
	}
	t := parseTime(v.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

// Get returns one errand.
func (s *Store) Get(ctx context.Context, id string) (*Errand, error) {
	return getErrand(ctx, s.db, id)
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func getErrand(ctx context.Context, q queryRower, id string) (*Errand, error) {
	e, err := scanErrand(q.QueryRowContext(ctx, `SELECT `+errandColumns+` FROM errands WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("errand store: get: %w", err)
	}
	return e, nil
}

// List returns errands ordered by priority, due date and age.
func (s *Store) List(ctx context.Context, f ListFilter) ([]Errand, error) {
	var where []string
	var args []any
	if len(f.Statuses) > 0 {
		marks := make([]string, len(f.Statuses))
		for i, st := range f.Statuses {
			marks[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "status IN ("+strings.Join(marks, ",")+")")
	}
	if f.ProjectID != "" {
		where = append(where, "project_id = ?")
		args = append(args, f.ProjectID)
	}
	if f.Source != "" {
		where = append(where, "source = ?")
		args = append(args, f.Source)
	}
	query := `SELECT ` + errandColumns + ` FROM errands`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY priority DESC, due_at IS NULL, due_at, created_at"
	if f.Limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("errand store: list: %w", err)
	}
	defer rows.Close()
	out := []Errand{}
	for rows.Next() {
		e, err := scanErrand(rows)
		if err != nil {
			return nil, fmt.Errorf("errand store: scan: %w", err)
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

// FindBySession returns the errand bound to an L2 session id.
func (s *Store) FindBySession(ctx context.Context, sessionID string) (*Errand, error) {
	if sessionID == "" {
		return nil, ErrNotFound
	}
	e, err := scanErrand(s.db.QueryRowContext(ctx, `SELECT `+errandColumns+` FROM errands WHERE session_id = ?`, sessionID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("errand store: find by session: %w", err)
	}
	return e, nil
}

// ListEvents returns an errand's events, oldest first. limit <= 0 returns all.
func (s *Store) ListEvents(ctx context.Context, errandID string, limit int) ([]Event, error) {
	query := `SELECT id, errand_id, at, actor, kind, body, run_id FROM errand_events WHERE errand_id = ? ORDER BY at DESC, rowid DESC`
	if limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", limit)
	}
	rows, err := s.db.QueryContext(ctx, query, errandID)
	if err != nil {
		return nil, fmt.Errorf("errand store: list events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var ev Event
		var at, actor string
		if err := rows.Scan(&ev.ID, &ev.ErrandID, &at, &actor, &ev.Kind, &ev.Body, &ev.RunID); err != nil {
			return nil, fmt.Errorf("errand store: scan event: %w", err)
		}
		ev.At = parseTime(at)
		ev.Actor = Actor(actor)
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Reverse into chronological order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if out == nil {
		out = []Event{}
	}
	return out, nil
}

// ─── Writes ──────────────────────────────────────────────────────────────

// withTx runs fn in a write transaction holding the shared write mutex.
func (s *Store) withTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("errand store: begin: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("errand store: commit: %w", err)
	}
	return nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, at time.Time, errandID string, actor Actor, kind, body, runID string) error {
	if len(body) > maxEventBytes {
		return fmt.Errorf("%w: event body must be at most %d bytes", ErrInvalid, maxEventBytes)
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO errand_events (id, errand_id, at, actor, kind, body, run_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		uuid.NewString(), errandID, formatTime(at), string(actor), kind, body, runID)
	if err != nil {
		return fmt.Errorf("errand store: insert event: %w", err)
	}
	return nil
}

// Create stores a new errand in inbox.
func (s *Store) Create(ctx context.Context, in CreateInput) (*Errand, error) {
	title, err := validateTitle(in.Title)
	if err != nil {
		return nil, err
	}
	if err := validateNotes(in.Notes); err != nil {
		return nil, err
	}
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = "local"
	}
	origin := in.Origin
	if origin == "" {
		origin = OriginUser
	}
	if origin != OriginUser && origin != OriginSync && origin != OriginAgent {
		return nil, fmt.Errorf("%w: unknown origin %q", ErrInvalid, origin)
	}
	now := s.now()
	id := uuid.NewString()
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO errands
			(id, parent_id, title, notes, status, priority, due_at, project_id, target_team,
			 source, external_id, external_url, origin, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, strings.TrimSpace(in.ParentID), title, in.Notes, string(StatusInbox), in.Priority, formatNullTime(in.DueAt),
			strings.TrimSpace(in.ProjectID), strings.TrimSpace(in.TargetTeam),
			source, strings.TrimSpace(in.ExternalID), strings.TrimSpace(in.ExternalURL), origin,
			formatTime(now), formatTime(now))
		if err != nil {
			return fmt.Errorf("errand store: create: %w", err)
		}
		return insertEvent(ctx, tx, now, id, originActor(origin), EventStatus, "created in inbox", "")
	})
	if err != nil {
		return nil, err
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.publish(Change{ErrandID: e.ID, Status: e.Status})
	return e, nil
}

func originActor(origin string) Actor {
	switch origin {
	case OriginSync:
		return ActorSync
	case OriginAgent:
		return ActorAgent
	default:
		return ActorUser
	}
}

// Update changes descriptive fields. Once an errand has a session its
// project and team are fixed, because its worktree and session belong to
// them.
func (s *Store) Update(ctx context.Context, id string, in UpdateInput, actor Actor) (*Errand, error) {
	var changed []string
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		e, err := getErrand(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.Title != nil {
			title, err := validateTitle(*in.Title)
			if err != nil {
				return err
			}
			if title != e.Title {
				e.Title = title
				changed = append(changed, "title")
			}
		}
		if in.Notes != nil && *in.Notes != e.Notes {
			if err := validateNotes(*in.Notes); err != nil {
				return err
			}
			e.Notes = *in.Notes
			changed = append(changed, "notes")
		}
		if in.Priority != nil && *in.Priority != e.Priority {
			e.Priority = *in.Priority
			changed = append(changed, "priority")
		}
		if in.DueAt != nil {
			e.DueAt = *in.DueAt
			changed = append(changed, "due")
		}
		if in.ProjectID != nil || in.TargetTeam != nil {
			project, team := e.ProjectID, e.TargetTeam
			if in.ProjectID != nil {
				project = strings.TrimSpace(*in.ProjectID)
			}
			if in.TargetTeam != nil {
				team = strings.TrimSpace(*in.TargetTeam)
			}
			if project != e.ProjectID || team != e.TargetTeam {
				if e.SessionID != "" {
					return fmt.Errorf("%w: project and team cannot change after work has started", ErrTransition)
				}
				// A queued errand must stay assigned.
				if e.Status == StatusTodo && (project == "" || team == "") {
					return fmt.Errorf("%w: a queued errand needs a project and a team", ErrTransition)
				}
				if e.Status == StatusTodo && project != e.ProjectID {
					if check := s.projectChecker(); check != nil {
						if err := check(ctx, project); err != nil {
							return fmt.Errorf("%w: %v", ErrTransition, err)
						}
					}
				}
				e.ProjectID, e.TargetTeam = project, team
				changed = append(changed, "assignment")
			}
		}
		if len(changed) == 0 {
			return nil
		}
		now := s.now()
		_, err = tx.ExecContext(ctx, `UPDATE errands SET title = ?, notes = ?, priority = ?, due_at = ?,
			project_id = ?, target_team = ?, updated_at = ? WHERE id = ?`,
			e.Title, e.Notes, e.Priority, formatNullTime(e.DueAt), e.ProjectID, e.TargetTeam, formatTime(now), id)
		if err != nil {
			return fmt.Errorf("errand store: update: %w", err)
		}
		return insertEvent(ctx, tx, now, id, actor, EventEdit, "updated "+strings.Join(changed, ", "), "")
	})
	if err != nil {
		return nil, err
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(changed) > 0 {
		s.publish(Change{ErrandID: e.ID, Status: e.Status, SessionID: e.SessionID})
	}
	return e, nil
}

// Transition moves an errand to another status through the transition table
// and records a status event. It is the only way to change status.
func (s *Store) Transition(ctx context.Context, id string, to Status, actor Actor, note string) (*Errand, error) {
	return s.transition(ctx, id, to, actor, note, nil)
}

// transition optionally records an extra event (for example the comment that
// caused a reply) in the same transaction.
func (s *Store) transition(ctx context.Context, id string, to Status, actor Actor, note string, extra func(tx *sql.Tx, now time.Time) error) (*Errand, error) {
	var from Status
	var cancelled []Errand
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		e, err := getErrand(ctx, tx, id)
		if err != nil {
			return err
		}
		from = e.Status
		if err := CanTransition(e, to, actor); err != nil {
			return err
		}
		if cancelled, err = splitGuard(ctx, tx, e, to, actor); err != nil {
			return err
		}
		if to == StatusTodo {
			if check := s.projectChecker(); check != nil {
				if err := check(ctx, e.ProjectID); err != nil {
					return fmt.Errorf("%w: %v", ErrTransition, err)
				}
			}
		}
		now := s.now()
		if extra != nil {
			if err := extra(tx, now); err != nil {
				return err
			}
		}
		if err := cancelParts(ctx, tx, cancelled, actor, now); err != nil {
			return err
		}
		var finished any
		if to.Terminal() {
			finished = formatTime(now)
		}
		// Work handed back (an answer, a reply, a resume) starts a fresh
		// count of turns without progress.
		_, err = tx.ExecContext(ctx, `UPDATE errands SET status = ?, finished_at = ?, updated_at = ?,
			stall_count = CASE WHEN ? THEN 0 ELSE stall_count END WHERE id = ?`,
			string(to), finished, formatTime(now), to == StatusDoing, id)
		if err != nil {
			return fmt.Errorf("errand store: transition: %w", err)
		}
		body := fmt.Sprintf("%s → %s", e.Status, to)
		if note = strings.TrimSpace(note); note != "" {
			body += ": " + note
		}
		return insertEvent(ctx, tx, now, id, actor, EventStatus, body, "")
	})
	if err != nil {
		return nil, err
	}
	for _, p := range cancelled {
		s.publish(Change{ErrandID: p.ID, Status: p.Status, SessionID: p.SessionID})
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.publish(Change{ErrandID: e.ID, Status: e.Status, SessionID: e.SessionID})
	if e.ParentID != "" && from.Terminal() != to.Terminal() {
		s.rollUp(ctx, e.ParentID, actor)
	}
	return s.Get(ctx, id)
}

// AppendEvent records an event without changing status.
func (s *Store) AppendEvent(ctx context.Context, id string, actor Actor, kind, body, runID string) (*Event, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return nil, fmt.Errorf("%w: event kind is required", ErrInvalid)
	}
	var ev Event
	var cur *Errand
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var err error
		if cur, err = getErrand(ctx, tx, id); err != nil {
			return err
		}
		now := s.now()
		if err := insertEvent(ctx, tx, now, id, actor, kind, body, runID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE errands SET updated_at = ? WHERE id = ?`, formatTime(now), id)
		ev = Event{ErrandID: id, At: now, Actor: actor, Kind: kind, Body: body, RunID: runID}
		return err
	})
	if err != nil {
		return nil, err
	}
	// Carry the session so a client that has not seen it yet (the Runner
	// just created it) reloads its session list.
	s.publish(Change{ErrandID: id, Status: cur.Status, SessionID: cur.SessionID})
	return &ev, nil
}

// Comment records a user comment. On a waiting_user errand the comment is the
// reply the system was waiting for, so the errand moves on in the same
// transaction.
func (s *Store) Comment(ctx context.Context, id string, actor Actor, body string) (*Errand, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, fmt.Errorf("%w: comment is empty", ErrInvalid)
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	// A reply to a waiting errand, or an answer to a blocked one that already
	// has a session, sends it back to work.
	if actor == ActorUser && (e.Status == StatusWaitingUser || (e.Status == StatusBlocked && e.SessionID != "")) {
		return s.transition(ctx, id, ReplyTarget(e), actor, "user replied", func(tx *sql.Tx, now time.Time) error {
			return insertEvent(ctx, tx, now, id, actor, EventComment, body, "")
		})
	}
	if _, err := s.AppendEvent(ctx, id, actor, EventComment, body, ""); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Answer records an answer to a blocked errand's question and sends it back
// to work in one transaction. The Runner passes the answer on in its next
// message to the session.
func (s *Store) Answer(ctx context.Context, id string, actor Actor, body, runID string) (*Errand, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, fmt.Errorf("%w: answer is empty", ErrInvalid)
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if e.Status != StatusBlocked || e.SessionID == "" {
		return nil, fmt.Errorf("%w: only a blocked errand with a session can be answered (it is %s)", ErrTransition, e.Status)
	}
	return s.transition(ctx, id, StatusDoing, actor, "answered", func(tx *sql.Tx, now time.Time) error {
		return insertEvent(ctx, tx, now, id, actor, EventAnswer, body, runID)
	})
}

// Escalate hands an errand to the user with a question, in one transaction.
func (s *Store) Escalate(ctx context.Context, id string, actor Actor, question, runID string) (*Errand, error) {
	question = strings.TrimSpace(question)
	if question == "" {
		return nil, fmt.Errorf("%w: question is empty", ErrInvalid)
	}
	return s.transition(ctx, id, StatusWaitingUser, actor, "needs you", func(tx *sql.Tx, now time.Time) error {
		return insertEvent(ctx, tx, now, id, actor, EventQuestion, question, runID)
	})
}

// Delete removes an errand and its events. Errands with work in flight must
// be paused or finished first.
func (s *Store) Delete(ctx context.Context, id string) error {
	var deleted *Errand
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		e, err := getErrand(ctx, tx, id)
		if err != nil {
			return err
		}
		switch e.Status {
		case StatusDoing, StatusBlocked, StatusTakeover:
			return fmt.Errorf("%w: pause or finish the errand before deleting it", ErrTransition)
		case StatusSplit:
			return fmt.Errorf("%w: cancel the errand, or finish its parts, before deleting it", ErrTransition)
		}
		// Its parts would lose the errand they belong to.
		if hasParts(ctx, tx, id) {
			return fmt.Errorf("%w: delete the parts of this errand first", ErrTransition)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM errand_events WHERE errand_id = ?`, id); err != nil {
			return fmt.Errorf("errand store: delete events: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM errands WHERE id = ?`, id); err != nil {
			return fmt.Errorf("errand store: delete: %w", err)
		}
		deleted = e
		return nil
	})
	if err != nil {
		return err
	}
	s.publish(Change{ErrandID: id, SessionID: deleted.SessionID, Deleted: true})
	if !deleted.Status.Terminal() {
		s.rollUp(ctx, deleted.ParentID, ActorUser)
	}
	return nil
}

// ─── Runner bookkeeping ──────────────────────────────────────────────────

// WorktreeInfo is where an errand's work lives in git.
type WorktreeInfo struct {
	BaseRef    string
	BaseCommit string
	Branch     string
	Path       string
	State      string // none | ready | removed
}

// SetWorktree records the errand's branch and worktree.
func (s *Store) SetWorktree(ctx context.Context, id string, w WorktreeInfo, note string) (*Errand, error) {
	switch w.State {
	case "none", "ready", "removed":
	default:
		return nil, fmt.Errorf("%w: unknown worktree state %q", ErrInvalid, w.State)
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := getErrand(ctx, tx, id); err != nil {
			return err
		}
		now := s.now()
		_, err := tx.ExecContext(ctx, `UPDATE errands SET base_ref = ?, base_commit = ?, branch = ?,
			worktree_path = ?, worktree_state = ?, updated_at = ? WHERE id = ?`,
			w.BaseRef, w.BaseCommit, w.Branch, w.Path, w.State, formatTime(now), id)
		if err != nil {
			return fmt.Errorf("errand store: set worktree: %w", err)
		}
		if note == "" {
			return nil
		}
		return insertEvent(ctx, tx, now, id, ActorRunner, EventGit, note, "")
	})
	if err != nil {
		return nil, err
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	s.publish(Change{ErrandID: e.ID, Status: e.Status, SessionID: e.SessionID})
	return e, nil
}

// BindSession records the session an errand works in. An errand keeps one
// session for its whole life, so a different existing binding is an error.
func (s *Store) BindSession(ctx context.Context, id, sessionID string) (*Errand, error) {
	if sessionID == "" {
		return nil, fmt.Errorf("%w: session id is required", ErrInvalid)
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		e, err := getErrand(ctx, tx, id)
		if err != nil {
			return err
		}
		if e.SessionID == sessionID {
			return nil
		}
		if e.SessionID != "" {
			return fmt.Errorf("%w: errand already has session %s", ErrTransition, e.SessionID)
		}
		now := s.now()
		if _, err := tx.ExecContext(ctx, `UPDATE errands SET session_id = ?, updated_at = ? WHERE id = ?`,
			sessionID, formatTime(now), id); err != nil {
			return fmt.Errorf("errand store: bind session: %w", err)
		}
		return insertEvent(ctx, tx, now, id, ActorRunner, EventDispatch, "session created", "")
	})
	if err != nil {
		return nil, err
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	// The session does not exist yet: announcing its id now would make
	// clients load the session list mid-creation and cache a default title.
	// The first event sent into the session carries the id instead.
	s.publish(Change{ErrandID: e.ID, Status: e.Status})
	return e, nil
}

// SetStallCount records consecutive turns without progress. It is internal
// bookkeeping and publishes no change.
func (s *Store) SetStallCount(ctx context.Context, id string, n int) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE errands SET stall_count = ? WHERE id = ?`, n, id)
		if err != nil {
			return fmt.Errorf("errand store: set stall count: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}
