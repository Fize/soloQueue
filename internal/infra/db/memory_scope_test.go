package db

import (
	"path/filepath"
	"testing"
)

func TestOpenMovesScopedL1MemoryToGlobal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const groupID = "6f1c2a4e-8b0d-4c7e-9a51-3d2f7e6b1c90"
	insert := `INSERT INTO mem_entries (
		id, content, content_hash, date, event_time, memory_type, scope_type, scope_id,
		source_type, status, owner_type, owner_id, subject_key, canonical_hash, valid_from
	) VALUES (?, ?, ?, '2026-08-01', ?, ?, ?, ?, 'agent', 'active', ?, ?, ?, ?, ?)`
	seed := []struct {
		hash, memoryType, scopeType, scopeID, ownerType, ownerID, subject, canonical, validFrom string
	}{
		// A newer project revision replaces the global subject.
		{"g-theme", "preference", "global", "", "l1", "", "ui.theme", "c-theme-old", "2026-08-01T09:00:00Z"},
		{"p-theme", "preference", "project", "/work/a", "l1", "", "ui.theme", "c-theme-new", "2026-09-01T09:00:00Z"},
		// An older team revision loses to the global subject.
		{"g-db", "decision", "global", "", "l1", "", "db.engine", "c-db-new", "2026-09-01T09:00:00Z"},
		{"t-db", "decision", "team", "L1", "l1", "", "db.engine", "c-db-old", "2026-07-01T09:00:00Z"},
		// A canonical duplicate yields to the row already global.
		{"g-dup", "stable_fact", "global", "", "l1", "", "", "c-dup", "2026-08-01T09:00:00Z"},
		{"p-dup", "stable_fact", "project", "/work/b", "l1", "", "", "c-dup", "2026-08-02T09:00:00Z"},
		// A unique project memory simply becomes global.
		{"p-plain", "stable_fact", "project", "/work/a", "l1", "", "", "c-plain", "2026-08-01T09:00:00Z"},
		// L2 group memory keeps its own partition.
		{"l2-own", "stable_fact", "team", groupID, "l2_group", groupID, "", "c-l2", "2026-08-01T09:00:00Z"},
	}
	for _, s := range seed {
		if _, err := database.Exec(insert, s.hash, "content "+s.hash, s.hash, s.validFrom, s.memoryType,
			s.scopeType, s.scopeID, s.ownerType, s.ownerID, s.subject, s.canonical, s.validFrom); err != nil {
			t.Fatalf("seed %s: %v", s.hash, err)
		}
	}
	if _, err := database.Exec(`
		CREATE TABLE mem_vec (
			id TEXT PRIMARY KEY, content TEXT, embedding BLOB, timestamp TEXT, source TEXT,
			owner_type TEXT NOT NULL DEFAULT 'l1', owner_id TEXT NOT NULL DEFAULT '',
			scope_type TEXT NOT NULL DEFAULT 'global', scope_id TEXT NOT NULL DEFAULT '');
		INSERT INTO mem_vec (id, owner_type, owner_id, scope_type, scope_id) VALUES
			('v-l1', 'l1', '', 'project', '/work/a'),
			('v-l2', 'l2_group', '` + groupID + `', 'team', '` + groupID + `');`); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	database, err = Open(path)
	if err != nil {
		t.Fatalf("reopen with migration: %v", err)
	}
	defer database.Close()

	want := map[string]struct{ scopeType, status, supersedes string }{
		"g-theme": {"global", "superseded", "p-theme"},
		"p-theme": {"global", "active", ""},
		"g-db":    {"global", "active", ""},
		"t-db":    {"global", "superseded", "g-db"},
		"g-dup":   {"global", "active", ""},
		"p-dup":   {"global", "superseded", "g-dup"},
		"p-plain": {"global", "active", ""},
		"l2-own":  {"team", "active", ""},
	}
	for hash, w := range want {
		var scopeType, scopeID, status, supersedes string
		if err := database.QueryRow(`SELECT scope_type, scope_id, status, supersedes_hash FROM mem_entries WHERE content_hash = ?`, hash).
			Scan(&scopeType, &scopeID, &status, &supersedes); err != nil {
			t.Fatalf("%s: %v", hash, err)
		}
		if scopeType != w.scopeType || status != w.status || supersedes != w.supersedes {
			t.Errorf("%s = scope %s/%q status %s supersedes %q, want scope %s status %s supersedes %q",
				hash, scopeType, scopeID, status, supersedes, w.scopeType, w.status, w.supersedes)
		}
		if w.scopeType == "global" && scopeID != "" {
			t.Errorf("%s kept scope_id %q", hash, scopeID)
		}
	}

	for id, wantScope := range map[string]string{"v-l1": "global", "v-l2": "team"} {
		var scopeType string
		if err := database.QueryRow(`SELECT scope_type FROM mem_vec WHERE id = ?`, id).Scan(&scopeType); err != nil {
			t.Fatal(err)
		}
		if scopeType != wantScope {
			t.Errorf("vector %s scope = %s, want %s", id, scopeType, wantScope)
		}
	}
}
