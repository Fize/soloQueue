package preview

import (
	"context"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/db"
)

// SQLStore keeps manual previews in the shared SQLite database.
type SQLStore struct{ db *db.DB }

// NewSQLStore returns a Store backed by the shared database.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{db: d} }

const sqliteTime = "2006-01-02 15:04:05"

func (s *SQLStore) ListManual(ctx context.Context) ([]Manual, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, port, created_at FROM previews ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Manual
	for rows.Next() {
		var m Manual
		var created string
		if err := rows.Scan(&m.ID, &m.Name, &m.Port, &created); err != nil {
			return nil, err
		}
		m.CreatedAt, _ = time.ParseInLocation(sqliteTime, created, time.UTC)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *SQLStore) SaveManual(ctx context.Context, m Manual) error {
	s.db.WMu.Lock()
	defer s.db.WMu.Unlock()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO previews (id, name, port, created_at) VALUES (?, ?, ?, ?)`,
		m.ID, m.Name, m.Port, m.CreatedAt.UTC().Format(sqliteTime))
	return err
}

func (s *SQLStore) DeleteManual(ctx context.Context, id string) error {
	s.db.WMu.Lock()
	defer s.db.WMu.Unlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM previews WHERE id = ?`, id)
	return err
}
