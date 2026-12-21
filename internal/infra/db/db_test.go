package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestOpen_Memory(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) = %v", err)
	}
	defer db.Close()

	if db.DB == nil {
		t.Fatal("db.DB is nil")
	}
}

func TestOpenFreshDatabaseIncludesCronHistoryTerminalCode(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "cron-history.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer database.Close()

	for table, columns := range map[string][]string{
		"cron_execution_history": {"terminal_code"},
	} {
		for _, column := range columns {
			var count int
			query := `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`
			if err := database.QueryRow(query, table, column).Scan(&count); err != nil {
				t.Fatalf("inspect %s.%s: %v", table, column, err)
			}
			if count != 1 {
				t.Fatalf("column %s.%s count = %d", table, column, count)
			}
		}
	}
	for _, column := range []string{"active_run_id", "lease_expires_at"} {
		var count int
		if err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`, "scheduled_tasks", column).Scan(&count); err != nil {
			t.Fatalf("inspect removed scheduled_tasks.%s: %v", column, err)
		}
		if count != 0 {
			t.Fatalf("removed column scheduled_tasks.%s still exists", column)
		}
	}
	var intentTables int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'cron_terminal_intents'`).Scan(&intentTables); err != nil {
		t.Fatalf("inspect removed cron_terminal_intents table: %v", err)
	}
	if intentTables != 0 {
		t.Fatal("removed cron_terminal_intents table still exists")
	}
}

func TestOpen_File(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open(%q) = %v", path, err)
	}
	// Verify the file was created.
	if _, statErr := os.Stat(path); statErr != nil {
		t.Errorf("database file not created: %v", statErr)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = Open(path)
	if err != nil {
		t.Fatalf("Open current schema = %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenFreshDatabaseDoesNotCreateWorkflowSchema(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatalf("Open fresh database = %v", err)
	}
	defer database.Close()

	var count int
	if err := database.QueryRow(`
		SELECT COUNT(*) FROM sqlite_master
		WHERE (type = 'table' OR type = 'index') AND name LIKE 'workflow_%'
	`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("fresh database workflow schema objects = %d, want 0", count)
	}
}

func TestOpen_SubdirectoryCreation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "test.db")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open should create subdirectory: %v", err)
	}
	db.Close()
}

func TestOpenDropsObsoleteMCPTableWithoutTouchingOtherData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "incompatible.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE mcp_policies (
			legacy_value TEXT NOT NULL
		);
		INSERT INTO mcp_policies (legacy_value) VALUES ('obsolete');
		CREATE TABLE preserved_data (value TEXT NOT NULL);
		INSERT INTO preserved_data (value) VALUES ('keep me');
		CREATE INDEX idx_mcp_policies_state ON preserved_data(value);
		PRAGMA user_version = 20;
	`)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	database, err := Open(path)
	if err != nil {
		t.Fatalf("Open with obsolete MCP table = %v", err)
	}
	defer database.Close()

	var tableCount int
	if err := database.QueryRow(`
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'table' AND name = ?
	`, "mcp_policies").Scan(&tableCount); err != nil {
		t.Fatal(err)
	}
	if tableCount != 0 {
		t.Fatalf("obsolete MCP table count = %d, want 0", tableCount)
	}

	var preserved string
	if err := database.QueryRow(`SELECT value FROM preserved_data`).Scan(&preserved); err != nil {
		t.Fatal(err)
	}
	if preserved != "keep me" {
		t.Fatalf("preserved data = %q, want %q", preserved, "keep me")
	}
	var indexCount int
	if err := database.QueryRow(`
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_mcp_policies_state'
	`).Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Fatalf("unrelated same-named index count = %d, want 1", indexCount)
	}
}

func TestOpenCurrentSchemaDoesNotReserveObsoleteNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "current.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`
		CREATE TABLE mcp_policies (value TEXT NOT NULL);
		INSERT INTO mcp_policies (value) VALUES ('preserve reuse');
		CREATE TABLE unrelated_index_owner (value TEXT NOT NULL);
		CREATE INDEX idx_mcp_policies_state ON unrelated_index_owner(value);
	`); err != nil {
		database.Close()
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	database, err = Open(path)
	if err != nil {
		t.Fatalf("reopen current schema = %v", err)
	}
	defer database.Close()
	var value string
	if err := database.QueryRow(`SELECT value FROM mcp_policies`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "preserve reuse" {
		t.Fatalf("reused table value = %q, want %q", value, "preserve reuse")
	}
	var indexCount int
	if err := database.QueryRow(`
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_mcp_policies_state'
	`).Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Fatalf("reused index count = %d, want 1", indexCount)
	}
}

func TestOpenMigratesLegacyScheduledTasksToModelSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE scheduled_tasks (
			id TEXT PRIMARY KEY, expression TEXT NOT NULL, instruction TEXT NOT NULL,
			target_agent TEXT NOT NULL, status TEXT NOT NULL, last_run_at TEXT,
			next_run_at TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`INSERT INTO scheduled_tasks VALUES (?, ?, ?, ?, ?, NULL, ?, ?, ?)`,
		"t1", "daily", "Check database health\nInclude slow queries", "engineering", "active",
		"2026-07-18T09:00:00+08:00", "2026-07-17T09:00:00+08:00", "2026-07-17T09:00:00+08:00")
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var title, modelID string
	if err := db.QueryRow(`SELECT title, model_id FROM scheduled_tasks WHERE id = 't1'`).Scan(&title, &modelID); err != nil {
		t.Fatal(err)
	}
	if title != "Check database health" || modelID != "" {
		t.Fatalf("unexpected migrated task: title=%q model_id=%q", title, modelID)
	}
}

func TestOpenMigratesScheduledTaskLevelsToModelSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE scheduled_tasks (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL CHECK(length(trim(title)) > 0),
			task_level TEXT NOT NULL CHECK(task_level IN ('L0','L1','L2','L3')),
			expression TEXT NOT NULL, instruction TEXT NOT NULL, target_agent TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','running','completed','failed')),
			last_run_at TEXT, next_run_at TEXT NOT NULL, created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);
		INSERT INTO scheduled_tasks VALUES (
			't1', 'Existing task', 'L3', 'daily', 'run', 'L1', 'active', NULL,
			'2026-07-18T09:00:00+08:00', '2026-07-17T09:00:00+08:00',
			'2026-07-17T09:00:00+08:00'
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	assertScheduledTasksUseModelSelection(t, db)
	var title, modelID string
	if err := db.QueryRow(`SELECT title, model_id FROM scheduled_tasks WHERE id = 't1'`).Scan(&title, &modelID); err != nil {
		t.Fatal(err)
	}
	if title != "Existing task" || modelID != "" {
		t.Fatalf("unexpected migrated task: title=%q model_id=%q", title, modelID)
	}
}

// TestOpenMigratesTaskTypesToModelSelection covers the v26 -> v27 step: every
// task type followed the default model, so tasks migrate to the default
// selection and history drops its task_type column without losing rows.
func TestOpenMigratesTaskTypesToModelSelection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v26.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE scheduled_tasks (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL CHECK(length(trim(title)) > 0),
			task_type TEXT NOT NULL CHECK(task_type IN ('general','engineering','research')),
			expression TEXT NOT NULL, instruction TEXT NOT NULL, target_agent TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','running','completed','failed')),
			last_run_at TEXT, next_run_at TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		);
		INSERT INTO scheduled_tasks (id, title, task_type, expression, instruction, target_agent, status, next_run_at)
		VALUES ('t1', 'Research task', 'research', '0 8 * * *', 'run', 'finance', 'paused', '2026-07-18T09:00:00+08:00');
		CREATE TABLE cron_execution_history (
			id TEXT PRIMARY KEY, task_id TEXT NOT NULL, executed_at TEXT NOT NULL, completed_at TEXT NOT NULL,
			duration_ms INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'success' CHECK(status IN ('success','failed','panic')),
			result_summary TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', task_type TEXT NOT NULL DEFAULT '',
			target_agent TEXT NOT NULL DEFAULT '', model_id TEXT NOT NULL DEFAULT '', provider_id TEXT NOT NULL DEFAULT '',
			timeline_dir TEXT NOT NULL DEFAULT '', terminal_code TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO cron_execution_history (id, task_id, executed_at, completed_at, task_type, model_id, provider_id)
		VALUES ('e1', 't1', '2026-07-17T09:00:00+08:00', '2026-07-17T09:00:05+08:00', 'research', 'm1', 'p1');
		PRAGMA user_version = 26;
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	for i := 0; i < 2; i++ { // the second open must be a no-op
		db, err := Open(path)
		if err != nil {
			t.Fatalf("open #%d: %v", i+1, err)
		}
		assertScheduledTasksUseModelSelection(t, db)
		var title, target, status, providerID, modelID, effort string
		if err := db.QueryRow(`SELECT title, target_agent, status, provider_id, model_id, reasoning_effort FROM scheduled_tasks WHERE id = 't1'`).
			Scan(&title, &target, &status, &providerID, &modelID, &effort); err != nil {
			t.Fatal(err)
		}
		if title != "Research task" || target != "finance" || status != "paused" || providerID != "" || modelID != "" || effort != "" {
			t.Fatalf("unexpected migrated task: %q %q %q %q %q %q", title, target, status, providerID, modelID, effort)
		}
		var historyModel, historyEffort string
		if err := db.QueryRow(`SELECT model_id, reasoning_effort FROM cron_execution_history WHERE id = 'e1'`).Scan(&historyModel, &historyEffort); err != nil {
			t.Fatal(err)
		}
		if historyModel != "m1" || historyEffort != "" {
			t.Fatalf("unexpected migrated history: model=%q effort=%q", historyModel, historyEffort)
		}
		if _, err := db.Exec(`SELECT task_type FROM cron_execution_history`); err == nil {
			t.Fatal("cron_execution_history still has task_type")
		}
		db.Close()
	}
}

func assertScheduledTasksUseModelSelection(t *testing.T, db *DB) {
	t.Helper()
	if _, err := db.Exec(`SELECT task_type FROM scheduled_tasks`); err == nil {
		t.Fatal("scheduled_tasks still has task_type")
	}
	if _, err := db.Exec(`SELECT task_level FROM scheduled_tasks`); err == nil {
		t.Fatal("scheduled_tasks still has task_level")
	}
	var indexCount int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_scheduled_tasks_next_run'`).Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Fatalf("next-run index count = %d, want 1", indexCount)
	}
}

func TestOpenMigratesMemoryMetadataV8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory-v7.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE mem_entries (
			id TEXT PRIMARY KEY, content TEXT NOT NULL, content_hash TEXT NOT NULL UNIQUE,
			date TEXT NOT NULL, tags TEXT NOT NULL DEFAULT '', event_time TEXT NOT NULL,
			salience REAL NOT NULL DEFAULT 1.0, last_recalled_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);
		INSERT INTO mem_entries VALUES (
			'm1', 'legacy memory', 'hash1', '2026-07-01', '', '2026-07-01',
			1.0, '', '2026-07-01T00:00:00Z'
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var memoryType, scopeType, status, updatedAt, ownerType, ownerID string
	if err := db.QueryRow(`
		SELECT memory_type, scope_type, status, updated_at, owner_type, owner_id
		FROM mem_entries WHERE id = 'm1'
	`).Scan(&memoryType, &scopeType, &status, &updatedAt, &ownerType, &ownerID); err != nil {
		t.Fatal(err)
	}
	if memoryType != "legacy" || scopeType != "global" || status != "active" ||
		updatedAt != "2026-07-01T00:00:00Z" || ownerType != "l1" || ownerID != "" {
		t.Fatalf("unexpected migrated metadata: %q %q %q %q %q %q",
			memoryType, scopeType, status, updatedAt, ownerType, ownerID)
	}
}

func TestOpenMigratesMemoryRevisionMetadataV20(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory-v19.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE mem_entries (
			id TEXT PRIMARY KEY, content TEXT NOT NULL, content_hash TEXT NOT NULL UNIQUE,
			date TEXT NOT NULL, tags TEXT NOT NULL DEFAULT '', event_time TEXT NOT NULL,
			salience REAL NOT NULL DEFAULT 1.0, last_recalled_at TEXT NOT NULL DEFAULT '',
			memory_type TEXT NOT NULL DEFAULT 'legacy', scope_type TEXT NOT NULL DEFAULT 'global',
			scope_id TEXT NOT NULL DEFAULT '', source_type TEXT NOT NULL DEFAULT 'legacy',
			source_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active',
			confidence REAL NOT NULL DEFAULT 1.0, expires_at TEXT NOT NULL DEFAULT '',
			supersedes_hash TEXT NOT NULL DEFAULT '', canonical_hash TEXT NOT NULL DEFAULT '',
			recall_count INTEGER NOT NULL DEFAULT 0, used_count INTEGER NOT NULL DEFAULT 0,
			last_used_at TEXT NOT NULL DEFAULT '', owner_type TEXT NOT NULL DEFAULT 'l1',
			owner_id TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL, created_at TEXT NOT NULL
		);
		INSERT INTO mem_entries (
			id, content, content_hash, date, event_time, memory_type, status, updated_at, created_at
		) VALUES
			('active', 'current value', 'active-hash', '2026-08-01', '2026-08-01T09:00:00Z',
			 'stable_fact', 'active', '2026-08-01T09:00:00Z', '2026-08-01T09:00:00Z'),
			('old', 'old value', 'old-hash', '2026-07-01', '2026-07-01T09:00:00Z',
			 'stable_fact', 'superseded', '2026-08-01T09:00:00Z', '2026-07-01T09:00:00Z');
	`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 19`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	rows, err := database.Query(`
		SELECT id, subject_key, valid_from, valid_until
		FROM mem_entries ORDER BY id
	`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	type revisionMetadata struct {
		id, subjectKey, validFrom, validUntil string
	}
	var got []revisionMetadata
	for rows.Next() {
		var row revisionMetadata
		if err := rows.Scan(&row.id, &row.subjectKey, &row.validFrom, &row.validUntil); err != nil {
			t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []revisionMetadata{
		{id: "active", validFrom: "2026-08-01T09:00:00Z"},
		{id: "old", validFrom: "2026-07-01T09:00:00Z", validUntil: "2026-08-01T09:00:00Z"},
	}
	if len(got) != len(want) {
		t.Fatalf("revision metadata row count = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("revision metadata row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	var version int
	if err := database.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("schema version = %d, want %d", version, schemaVersion)
	}
}

func TestMemoryRevisionSubjectIndexRejectsDuplicateActiveMutableMemory(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	insert := `INSERT INTO mem_entries (
		id, content, content_hash, date, event_time, memory_type, scope_type, scope_id,
		source_type, status, owner_type, owner_id, subject_key, valid_from
	) VALUES (?, ?, ?, '2026-08-01', '2026-08-01T09:00:00Z',
		'stable_fact', 'project', '/work/project', 'agent', 'active', 'l1', '',
		'project.runtime.go_version', '2026-08-01T09:00:00Z')`
	if _, err := database.Exec(insert, "m1", "Go 1.24", "hash-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(insert, "m2", "Go 1.25.8", "hash-2"); err == nil {
		t.Fatal("duplicate active mutable subject was accepted")
	}
}

func TestOpenMigratesExistingKnowledgeGraphToL1Owner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory-v18.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE kg_nodes (
			id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE,
			type TEXT NOT NULL DEFAULT 'entity', mention_count INTEGER NOT NULL DEFAULT 1,
			first_seen TEXT NOT NULL, last_seen TEXT NOT NULL, confidence REAL NOT NULL DEFAULT 1.0
		);
		CREATE TABLE kg_edges (
			id INTEGER PRIMARY KEY AUTOINCREMENT, source INTEGER NOT NULL, target INTEGER NOT NULL,
			rel_type TEXT NOT NULL, weight REAL NOT NULL DEFAULT 1.0, evidence TEXT NOT NULL DEFAULT '',
			source_hash TEXT NOT NULL DEFAULT '', event_time TEXT NOT NULL, valid_from TEXT NOT NULL DEFAULT '',
			valid_until TEXT, last_reinforced TEXT NOT NULL DEFAULT '', UNIQUE(source, target, rel_type)
		);
		CREATE TABLE kg_aliases (
			id INTEGER PRIMARY KEY AUTOINCREMENT, alias TEXT NOT NULL, canonical TEXT NOT NULL,
			UNIQUE(alias, canonical)
		);
		INSERT INTO kg_nodes VALUES (1, 'SoloQueue', 'project', 1, '2026-01-01', '2026-01-01', 1.0);
		INSERT INTO kg_nodes VALUES (2, 'SQLite', 'tool', 1, '2026-01-01', '2026-01-01', 1.0);
		INSERT INTO kg_edges VALUES (1, 1, 2, 'uses', 1.0, '', 'hash', '2026-01-01', '', NULL, '2026-01-01');
		INSERT INTO kg_aliases VALUES (1, 'SQ', 'SoloQueue');
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	for _, table := range []string{"kg_nodes", "kg_edges", "kg_aliases"} {
		var count int
		query := `SELECT COUNT(*) FROM ` + table + ` WHERE owner_type = 'l1' AND owner_id = ''`
		if err := database.QueryRow(query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 0 {
			t.Fatalf("%s rows were not assigned to L1", table)
		}
	}
}

func TestInsertTokenUsage(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	err := db.InsertTokenUsage(context.Background(), "chat", "team-a", "test-model", 10, 5, 15, 0, 0)
	if err != nil {
		t.Fatalf("InsertTokenUsage: %v", err)
	}

	stats, err := db.GetTokenUsageAggregated(context.Background(), "daily", "team-a", "chat", "", "")
	if err != nil {
		t.Fatalf("GetTokenUsageAggregated: %v", err)
	}
	if len(stats) != 1 {
		t.Fatalf("expected 1 stat row, got %d", len(stats))
	}
	if stats[0].TotalTokens != 15 {
		t.Errorf("TotalTokens = %d, want 15", stats[0].TotalTokens)
	}
	if stats[0].PromptTokens != 10 {
		t.Errorf("PromptTokens = %d, want 10", stats[0].PromptTokens)
	}
	if stats[0].CompletionTokens != 5 {
		t.Errorf("CompletionTokens = %d, want 5", stats[0].CompletionTokens)
	}
	if stats[0].ModelName != "test-model" {
		t.Errorf("ModelName = %q, want test-model", stats[0].ModelName)
	}
}

func TestInsertTokenUsage_FilterByTeam(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	db.InsertTokenUsage(context.Background(), "chat", "team-a", "m1", 10, 5, 15, 0, 0)
	db.InsertTokenUsage(context.Background(), "chat", "team-b", "m1", 20, 10, 30, 0, 0)

	stats, err := db.GetTokenUsageAggregated(context.Background(), "daily", "team-a", "", "", "")
	if err != nil {
		t.Fatalf("GetTokenUsageAggregated: %v", err)
	}
	if len(stats) != 1 {
		t.Fatalf("expected 1 stat row for team-a, got %d", len(stats))
	}
	if stats[0].TeamID != "team-a" {
		t.Errorf("TeamID = %q, want team-a", stats[0].TeamID)
	}
}

func TestInsertTokenUsage_MultipleModels(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	db.InsertTokenUsage(context.Background(), "chat", "team-a", "m1", 10, 5, 15, 0, 0)
	db.InsertTokenUsage(context.Background(), "chat", "team-a", "m1", 5, 3, 8, 0, 0)
	db.InsertTokenUsage(context.Background(), "chat", "team-a", "m2", 100, 50, 150, 0, 0)

	stats, err := db.GetTokenUsageAggregated(context.Background(), "daily", "", "", "", "")
	if err != nil {
		t.Fatalf("GetTokenUsageAggregated: %v", err)
	}
	if len(stats) != 2 {
		t.Fatalf("expected 2 model groups, got %d", len(stats))
	}
	totalTokens := stats[0].TotalTokens + stats[1].TotalTokens
	if totalTokens != 173 {
		t.Errorf("total = %d, want 173 (15+8+150)", totalTokens)
	}
}

func TestInsertTokenUsage_CacheTokens(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	err := db.InsertTokenUsage(context.Background(), "chat", "team-a", "m1", 100, 50, 150, 80, 20)
	if err != nil {
		t.Fatalf("InsertTokenUsage: %v", err)
	}

	stats, err := db.GetTokenUsageAggregated(context.Background(), "daily", "team-a", "", "", "")
	if err != nil {
		t.Fatalf("GetTokenUsageAggregated: %v", err)
	}
	if stats[0].CacheHitTokens != 80 {
		t.Errorf("CacheHitTokens = %d, want 80", stats[0].CacheHitTokens)
	}
	if stats[0].CacheMissTokens != 20 {
		t.Errorf("CacheMissTokens = %d, want 20", stats[0].CacheMissTokens)
	}
}

func TestInsertRouterClassification(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	err := db.InsertRouterClassification(context.Background(), "router", "team-a", "L2-MediumMultiFile", "llm")
	if err != nil {
		t.Fatalf("InsertRouterClassification: %v", err)
	}

	stats, err := db.GetRouterStatsAggregated(context.Background(), "daily", "team-a", "", "")
	if err != nil {
		t.Fatalf("GetRouterStatsAggregated: %v", err)
	}
	if len(stats) != 1 {
		t.Fatalf("expected 1 stat row, got %d", len(stats))
	}
	if stats[0].Count != 1 {
		t.Errorf("Count = %d, want 1", stats[0].Count)
	}
	if stats[0].ClassificationLevel != "L2-MediumMultiFile" {
		t.Errorf("Level = %q, want L2-MediumMultiFile", stats[0].ClassificationLevel)
	}
}

func TestGetDistinctTeams(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	db.InsertTokenUsage(context.Background(), "chat", "team-a", "m1", 1, 1, 2, 0, 0)
	db.InsertTokenUsage(context.Background(), "chat", "team-b", "m1", 1, 1, 2, 0, 0)
	db.InsertTokenUsage(context.Background(), "chat", "team-a", "m1", 1, 1, 2, 0, 0)

	teams, err := db.GetDistinctTeams(context.Background())
	if err != nil {
		t.Fatalf("GetDistinctTeams: %v", err)
	}
	if len(teams) != 2 {
		t.Fatalf("expected 2 teams, got %d: %v", len(teams), teams)
	}
}

func TestGetDistinctTeams_Empty(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	teams, err := db.GetDistinctTeams(context.Background())
	if err != nil {
		t.Fatalf("GetDistinctTeams: %v", err)
	}
	if len(teams) != 0 {
		t.Errorf("expected 0 teams, got %d", len(teams))
	}
}

func TestGetClassifierStatsAggregated_AvgFloat(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	// Two decisions with ft_confidence 50 and 60 => avg = 55.0
	if err := db.InsertClassifierDecision(context.Background(), ClassifierDecision{FTConfidence: 50, LLMInvoked: 0, FinalSource: "fast-track"}); err != nil {
		t.Fatalf("InsertClassifierDecision: %v", err)
	}
	if err := db.InsertClassifierDecision(context.Background(), ClassifierDecision{FTConfidence: 60, LLMInvoked: 0, FinalSource: "fast-track"}); err != nil {
		t.Fatalf("InsertClassifierDecision: %v", err)
	}

	stats, err := db.GetClassifierStatsAggregated(context.Background(), "daily", "", "")
	if err != nil {
		t.Fatalf("GetClassifierStatsAggregated: %v", err)
	}
	if len(stats) != 1 {
		t.Fatalf("expected 1 stat row, got %d", len(stats))
	}
	if stats[0].AvgFTConf != 55.0 {
		t.Errorf("AvgFTConf = %v, want 55.0", stats[0].AvgFTConf)
	}
}

func TestInsertTokenUsage_Concurrent(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	const n = 10
	done := make(chan struct{})
	for i := 0; i < n; i++ {
		go func(id int) {
			db.InsertTokenUsage(context.Background(), "chat", "team-c", "mm", 1, 1, 2, 0, 0)
			done <- struct{}{}
		}(i)
	}
	for i := 0; i < n; i++ {
		<-done
	}

	stats, err := db.GetTokenUsageAggregated(context.Background(), "daily", "team-c", "", "", "")
	if err != nil {
		t.Fatalf("GetTokenUsageAggregated: %v", err)
	}
	if len(stats) != 1 {
		t.Fatalf("expected 1 stat row, got %d", len(stats))
	}
	if stats[0].TotalTokens != n*2 {
		t.Errorf("TotalTokens = %d, want %d", stats[0].TotalTokens, n*2)
	}
}

func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) = %v", err)
	}
	return db
}

func TestOpenAppliesPragmasToEveryConnection(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "pragmas.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c1, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	for _, c := range []*sql.Conn{c1, c2} {
		for _, tc := range []struct {
			name string
			want int
		}{{"busy_timeout", 5000}} {
			var got int
			if err := c.QueryRowContext(context.Background(), "PRAGMA "+tc.name).Scan(&got); err != nil || got != tc.want {
				t.Fatalf("%s = %d, err %v; want %d", tc.name, got, err, tc.want)
			}
		}
		var mode string
		if err := c.QueryRowContext(context.Background(), "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
			t.Fatalf("journal_mode = %q, err %v", mode, err)
		}
	}
}

func TestOpenMigratesErrandsToSplitStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errands-v30.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`
		CREATE TABLE errands (
			id TEXT PRIMARY KEY,
			parent_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL CHECK(length(trim(title)) > 0),
			notes TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'inbox' CHECK(status IN
				('inbox','todo','doing','blocked','waiting_user','takeover','paused','done','cancelled')),
			priority INTEGER NOT NULL DEFAULT 0,
			due_at TEXT,
			project_id TEXT NOT NULL DEFAULT '',
			target_team TEXT NOT NULL DEFAULT '',
			session_id TEXT NOT NULL DEFAULT '',
			base_ref TEXT NOT NULL DEFAULT '',
			base_commit TEXT NOT NULL DEFAULT '',
			branch TEXT NOT NULL DEFAULT '',
			worktree_path TEXT NOT NULL DEFAULT '',
			worktree_state TEXT NOT NULL DEFAULT 'none' CHECK(worktree_state IN ('none','ready','removed')),
			source TEXT NOT NULL DEFAULT 'local',
			external_id TEXT NOT NULL DEFAULT '',
			external_url TEXT NOT NULL DEFAULT '',
			source_state TEXT NOT NULL DEFAULT 'active' CHECK(source_state IN ('active','completed','removed')),
			origin TEXT NOT NULL DEFAULT 'user' CHECK(origin IN ('user','sync','agent')),
			lease_until TEXT,
			stall_count INTEGER NOT NULL DEFAULT 0,
			finished_at TEXT,
			last_synced_at TEXT,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		);
		CREATE UNIQUE INDEX idx_errands_source_ext ON errands(source, external_id) WHERE external_id != '';
		INSERT INTO errands (id, title, status, source, external_id) VALUES ('e1', 'Launch', 'todo', 'gtasks', 't1');
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var status, ext string
	if err := db.QueryRow(`SELECT status, external_id FROM errands WHERE id = 'e1'`).Scan(&status, &ext); err != nil {
		t.Fatal(err)
	}
	if status != "todo" || ext != "t1" {
		t.Fatalf("migrated row = %s / %s", status, ext)
	}
	if _, err := db.Exec(`UPDATE errands SET status = 'split' WHERE id = 'e1'`); err != nil {
		t.Fatalf("split status after migration: %v", err)
	}
	// The source key is still unique.
	if _, err := db.Exec(`INSERT INTO errands (id, title, source, external_id) VALUES ('e2', 'Dup', 'gtasks', 't1')`); err == nil {
		t.Fatal("duplicate source key accepted after migration")
	}
	db.Close()
	// Opening again leaves the rebuilt table alone.
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Close()
}

func TestOpenMigratesScheduledTaskNotify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v31.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// The v31 scheduled_tasks table, before notify existed.
	_, err = raw.Exec(`
		CREATE TABLE scheduled_tasks (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL CHECK(length(trim(title)) > 0),
			provider_id TEXT NOT NULL DEFAULT '',
			model_id TEXT NOT NULL DEFAULT '',
			reasoning_effort TEXT NOT NULL DEFAULT '',
			expression TEXT NOT NULL,
			instruction TEXT NOT NULL,
			target_agent TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','running','completed','failed')),
			last_run_at TEXT,
			next_run_at TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		);
		INSERT INTO scheduled_tasks (id, title, expression, instruction, target_agent, next_run_at)
		VALUES ('recurring', 'Daily', '0 8 * * *', 'do', 'L1', '2099-01-01T08:00:00Z'),
		       ('once', 'Once', '2099-01-01 08:00', 'do', 'L1', '2099-01-01T08:00:00Z');
		PRAGMA user_version = 31;
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	notifyOf := func(id string) int {
		t.Helper()
		var notify int
		if err := database.QueryRow(`SELECT notify FROM scheduled_tasks WHERE id = ?`, id).Scan(&notify); err != nil {
			t.Fatal(err)
		}
		return notify
	}
	if notifyOf("recurring") != 1 || notifyOf("once") != 1 {
		t.Fatal("existing tasks must keep notifying after the migration")
	}
	if _, err := database.Exec(`UPDATE scheduled_tasks SET notify = 0 WHERE id = 'recurring'`); err != nil {
		t.Fatal(err)
	}
	database.Close()

	database, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if notifyOf("recurring") != 0 {
		t.Fatal("reopening the database turned a task's notify back on")
	}
}
