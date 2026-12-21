package errand

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MaxParts is the most parts one errand is split into.
const MaxParts = 8

// Part is one piece of work an errand is split into. Project and team
// default to the ones given to Decompose.
type Part struct {
	Title      string
	Notes      string
	ProjectID  string
	TargetTeam string
}

// DecomposeInput says how the Dispatcher splits an inbox errand.
type DecomposeInput struct {
	// ProjectID and TargetTeam are recorded on the split errand and given to
	// every part that names neither.
	ProjectID  string
	TargetTeam string
	Parts      []Part
	RunID      string
}

// Decompose splits an inbox errand into parts that are queued right away. The
// parts are written, and the errand moved to split, in one transaction, so a
// failed or repeated call never leaves a partial or duplicate set: once the
// errand is split, another call returns its existing parts and changes
// nothing (created is false). The errand keeps its source link, so a later
// sync still finds it, and it closes when its parts have closed (rollUp).
func (s *Store) Decompose(ctx context.Context, id string, in DecomposeInput) (parent *Errand, parts []Errand, created bool, err error) {
	if len(in.Parts) < 2 || len(in.Parts) > MaxParts {
		return nil, nil, false, fmt.Errorf("%w: a split needs 2 to %d parts", ErrInvalid, MaxParts)
	}
	type row struct {
		id, title, notes, project, team string
	}
	rows := make([]row, 0, len(in.Parts))
	seen := map[string]bool{}
	for _, p := range in.Parts {
		title, err := validateTitle(p.Title)
		if err != nil {
			return nil, nil, false, err
		}
		key := strings.ToLower(title)
		if seen[key] {
			return nil, nil, false, fmt.Errorf("%w: two parts are both titled %q", ErrInvalid, title)
		}
		seen[key] = true
		project, team := strings.TrimSpace(p.ProjectID), strings.TrimSpace(p.TargetTeam)
		if project == "" {
			project = strings.TrimSpace(in.ProjectID)
		}
		if team == "" {
			team = strings.TrimSpace(in.TargetTeam)
		}
		if project == "" || team == "" {
			return nil, nil, false, fmt.Errorf("%w: part %q needs a project and a team", ErrInvalid, title)
		}
		rows = append(rows, row{id: uuid.NewString(), title: title, notes: strings.TrimSpace(p.Notes), project: project, team: team})
	}

	var already bool
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		e, err := getErrand(ctx, tx, id)
		if err != nil {
			return err
		}
		if e.Status == StatusSplit || (e.Status.Terminal() && hasParts(ctx, tx, id)) {
			already = true
			return nil
		}
		if e.ParentID != "" {
			return fmt.Errorf("%w: this errand is already a part of a split; queue or escalate it", ErrTransition)
		}
		if err := CanTransition(e, StatusSplit, ActorDispatcher); err != nil {
			return err
		}
		check := s.projectChecker()
		checked := map[string]bool{}
		titles := make([]string, len(rows))
		for i, r := range rows {
			titles[i] = r.title
			if check != nil && !checked[r.project] {
				if err := check(ctx, r.project); err != nil {
					return fmt.Errorf("%w: part %q: %v", ErrTransition, r.title, err)
				}
				checked[r.project] = true
			}
		}
		now := s.now()
		for i, r := range rows {
			notes := partNotes(e, r.notes, titles, i)
			if err := validateNotes(notes); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO errands
				(id, parent_id, title, notes, status, priority, due_at, project_id, target_team,
				 source, origin, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'local', ?, ?, ?)`,
				r.id, e.ID, r.title, notes, string(StatusTodo), e.Priority, formatNullTime(e.DueAt),
				// Each part a nanosecond apart keeps their order wherever
				// errands are sorted by creation.
				r.project, r.team, OriginAgent, formatTime(now.Add(time.Duration(i))), formatTime(now)); err != nil {
				return fmt.Errorf("errand store: create part: %w", err)
			}
			body := fmt.Sprintf("created in %s as part %d of %d of %q", StatusTodo, i+1, len(rows), e.Title)
			if err := insertEvent(ctx, tx, now, r.id, ActorDispatcher, EventStatus, body, in.RunID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE errands SET status = ?, project_id = ?, target_team = ?, updated_at = ? WHERE id = ?`,
			string(StatusSplit), strings.TrimSpace(in.ProjectID), strings.TrimSpace(in.TargetTeam), formatTime(now), e.ID); err != nil {
			return fmt.Errorf("errand store: split: %w", err)
		}
		body := fmt.Sprintf("%s → %s: into %s", e.Status, StatusSplit, strings.Join(titles, "; "))
		return insertEvent(ctx, tx, now, e.ID, ActorDispatcher, EventStatus, body, in.RunID)
	})
	if err != nil {
		return nil, nil, false, err
	}
	if parent, err = s.Get(ctx, id); err != nil {
		return nil, nil, false, err
	}
	if parts, err = s.Parts(ctx, id); err != nil {
		return nil, nil, false, err
	}
	if already {
		return parent, parts, false, nil
	}
	for _, p := range parts {
		s.publish(Change{ErrandID: p.ID, Status: p.Status})
	}
	s.publish(Change{ErrandID: parent.ID, Status: parent.Status})
	return parent, parts, true, nil
}

// partNotes tells a part what it belongs to: its own notes, the other parts
// (done separately) and the description of the errand it was split from.
func partNotes(parent *Errand, own string, titles []string, index int) string {
	var b strings.Builder
	if own != "" {
		b.WriteString(own)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "Part %d of %d of the errand %q (id %s).", index+1, len(titles), parent.Title, parent.ID)
	if len(titles) > 1 {
		b.WriteString(" The other parts are separate errands, worked on separately; do not do them here:\n")
		for i, t := range titles {
			if i != index {
				fmt.Fprintf(&b, "- %s\n", t)
			}
		}
	} else {
		b.WriteString("\n")
	}
	if notes := strings.TrimSpace(parent.Notes); notes != "" {
		fmt.Fprintf(&b, "\nDescription of the whole errand:\n%s", notes)
	}
	return strings.TrimSpace(b.String())
}

// Parts returns the errands an errand was split into, in the order they were
// written.
func (s *Store) Parts(ctx context.Context, parentID string) ([]Errand, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+errandColumns+` FROM errands WHERE parent_id = ? ORDER BY created_at, rowid`, parentID)
	if err != nil {
		return nil, fmt.Errorf("errand store: parts: %w", err)
	}
	defer rows.Close()
	out := []Errand{}
	for rows.Next() {
		e, err := scanErrand(rows)
		if err != nil {
			return nil, fmt.Errorf("errand store: scan part: %w", err)
		}
		out = append(out, *e)
	}
	return out, rows.Err()
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func hasParts(ctx context.Context, q queryer, id string) bool {
	var n int
	_ = q.QueryRowContext(ctx, `SELECT COUNT(*) FROM errands WHERE parent_id = ?`, id).Scan(&n)
	return n > 0
}

// partCounts reports how many parts of an errand are still open and how many
// are done.
func partCounts(ctx context.Context, q queryer, id string) (open, done, total int, err error) {
	rows, err := q.QueryContext(ctx, `SELECT status FROM errands WHERE parent_id = ?`, id)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("errand store: count parts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return 0, 0, 0, err
		}
		total++
		switch Status(st) {
		case StatusDone:
			done++
		case StatusCancelled:
		default:
			open++
		}
	}
	return open, done, total, rows.Err()
}

// splitGuard enforces, inside a transition's transaction, what a split
// errand's status may be given its parts. It returns the parts the change
// cancels along with it.
func splitGuard(ctx context.Context, tx *sql.Tx, e *Errand, to Status, actor Actor) ([]Errand, error) {
	if e.Status != StatusSplit && to != StatusSplit && to != StatusTodo {
		return nil, nil
	}
	open, done, total, err := partCounts(ctx, tx, e.ID)
	if err != nil {
		return nil, err
	}
	switch {
	case to == StatusTodo:
		if total > 0 {
			return nil, fmt.Errorf("%w: this errand was split; rework one of its parts instead", ErrTransition)
		}
	case to == StatusSplit:
		if open == 0 {
			return nil, fmt.Errorf("%w: only an errand with open parts is split", ErrTransition)
		}
	case to == StatusDone:
		if open > 0 || done == 0 {
			return nil, fmt.Errorf("%w: a split errand is done when its parts are; %d of %d are still open", ErrTransition, open, total)
		}
	case to == StatusCancelled && open > 0:
		if actor != ActorUser {
			return nil, fmt.Errorf("%w: %d parts of this errand are still open", ErrTransition, open)
		}
		return openParts(ctx, tx, e.ID)
	}
	return nil, nil
}

func openParts(ctx context.Context, tx *sql.Tx, id string) ([]Errand, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+errandColumns+` FROM errands WHERE parent_id = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("errand store: open parts: %w", err)
	}
	defer rows.Close()
	var out []Errand
	for rows.Next() {
		p, err := scanErrand(rows)
		if err != nil {
			return nil, err
		}
		if !p.Status.Terminal() {
			out = append(out, *p)
		}
	}
	return out, rows.Err()
}

// cancelParts cancels the open parts of an errand the user cancelled, in the
// same transaction.
func cancelParts(ctx context.Context, tx *sql.Tx, parts []Errand, actor Actor, now time.Time) error {
	for i := range parts {
		p := &parts[i]
		if err := CanTransition(p, StatusCancelled, actor); err != nil {
			return fmt.Errorf("part %q: %w", p.Title, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE errands SET status = ?, finished_at = ?, updated_at = ? WHERE id = ?`,
			string(StatusCancelled), formatTime(now), formatTime(now), p.ID); err != nil {
			return fmt.Errorf("errand store: cancel part: %w", err)
		}
		body := fmt.Sprintf("%s → %s: the errand it is part of was cancelled", p.Status, StatusCancelled)
		if err := insertEvent(ctx, tx, now, p.ID, actor, EventStatus, body, ""); err != nil {
			return err
		}
		p.Status = StatusCancelled
	}
	return nil
}

// rollUp brings a split errand in line with its parts after one of them
// opened, closed or was deleted: done once all are closed and one is done,
// cancelled once all were cancelled, and split again when a part reopens.
func (s *Store) rollUp(ctx context.Context, parentID string, actor Actor) {
	if parentID == "" {
		return
	}
	parent, err := s.Get(ctx, parentID)
	if err != nil {
		return
	}
	open, done, total, err := partCounts(ctx, s.db, parentID)
	if err != nil {
		return
	}
	var to Status
	note := ""
	switch {
	case parent.Status == StatusSplit && total == 0:
		to, note = StatusCancelled, "its parts were deleted"
	case total == 0:
		return
	case parent.Status == StatusSplit && open == 0 && done > 0:
		to, note = StatusDone, fmt.Sprintf("all %d parts closed, %d done", total, done)
	case parent.Status == StatusSplit && open == 0:
		to, note = StatusCancelled, "all parts were cancelled"
	case parent.Status.Terminal() && open > 0:
		to, note = StatusSplit, "a part was reopened"
	default:
		return
	}
	// Racing changes to two parts may both try; the loser finds it done.
	_, _ = s.Transition(ctx, parentID, to, actor, note)
}
