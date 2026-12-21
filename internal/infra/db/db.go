// Package sqlitedb provides a shared SQLite database connection with
// centralized schema migrations. All subsystems (memory, config, cron,
// team store, telemetry) share the same physical file (soloqueue.db),
// so opening it from multiple places causes DDL races and fragmented
// migrations. This package exposes a single *sql.DB and a shared write
// mutex that callers use to serialize writes across stores.
package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

// schemaVersion is written to PRAGMA user_version as a marker that the
// snapshot migration has completed.
const schemaVersion = 32

// DB wraps a shared *sql.DB together with a write mutex used to serialize
// writes across all logical stores that share the same underlying SQLite
// file (SQLite allows only a single writer at a time).
type DB struct {
	*sql.DB
	// WMu must be acquired by any store performing a write operation that
	// needs to be serialized with writes from other stores on the same
	// database file. Reads do not need to acquire it (WAL allows concurrent
	// readers).
	WMu sync.Mutex
}

// Open opens (or creates) the shared SQLite database at the given path and
// runs all pending migrations. It should be called exactly once per process.
// The caller owns the returned *DB and is responsible for calling Close.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("sqlitedb: mkdir: %w", err)
	}

	// WAL for concurrent readers + busy_timeout so competing writers wait
	// rather than returning SQLITE_BUSY immediately. The legacy foreign-key
	// setting remains unchanged; this driver does not apply it as a pragma.
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_foreign_keys=ON&_pragma=synchronous(normal)&_txlock=immediate"
	raw, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sqlitedb: open: %w", err)
	}
	// Optimize pool settings: allow up to 100 conns, keep up to 10 idle conns warm.
	raw.SetMaxOpenConns(100)
	raw.SetMaxIdleConns(10)
	raw.SetConnMaxLifetime(0)

	db := &DB{DB: raw}
	if err := db.migrate(); err != nil {
		raw.Close()
		return nil, fmt.Errorf("sqlitedb: migrate: %w", err)
	}
	return db, nil
}

// SaveChannelSenderData persists channel metadata for a given target.
func (d *DB) SaveChannelSenderData(targetID, channelType, metadata string) error {
	d.WMu.Lock()
	defer d.WMu.Unlock()
	_, err := d.Exec(`
		INSERT INTO channel_senders (target_id, channel_type, metadata, updated_at)
		VALUES (?, ?, ?, datetime('now'))
		ON CONFLICT(target_id, channel_type) DO UPDATE SET
			metadata = excluded.metadata,
			updated_at = excluded.updated_at
	`, targetID, channelType, metadata)
	return err
}

// GetChannelSenderData retrieves channel metadata for a given target.
func (d *DB) GetChannelSenderData(targetID, channelType string) (string, error) {
	var metadata string
	err := d.QueryRow(`
		SELECT metadata FROM channel_senders
		WHERE target_id = ? AND channel_type = ?
	`, targetID, channelType).Scan(&metadata)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	return metadata, nil
}

// snapshot contains the full idempotent DDL for all live tables.
const snapshot = `
-- scheduled_tasks
CREATE TABLE IF NOT EXISTS scheduled_tasks (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL CHECK(length(trim(title)) > 0),
	provider_id TEXT NOT NULL DEFAULT '',
	model_id TEXT NOT NULL DEFAULT '',
	reasoning_effort TEXT NOT NULL DEFAULT '',
	expression TEXT NOT NULL,
	instruction TEXT NOT NULL,
	target_agent TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','running','completed','failed')),
	notify INTEGER NOT NULL DEFAULT 0,
	last_run_at TEXT,
	next_run_at TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_next_run ON scheduled_tasks(next_run_at) WHERE status = 'active';

-- llm_providers
CREATE TABLE IF NOT EXISTS llm_providers (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	base_url TEXT NOT NULL,
	api_key TEXT NOT NULL DEFAULT '',
	api_key_env TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	is_default INTEGER NOT NULL DEFAULT 0,
	timeout_ms INTEGER NOT NULL DEFAULT 0,
	max_retries INTEGER NOT NULL DEFAULT 0,
	initial_delay_ms INTEGER NOT NULL DEFAULT 0,
	max_delay_ms INTEGER NOT NULL DEFAULT 0,
	backoff_multiplier REAL NOT NULL DEFAULT 0.0,
	headers TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

-- llm_models
CREATE TABLE IF NOT EXISTS llm_models (
	id TEXT PRIMARY KEY,
	provider_id TEXT NOT NULL REFERENCES llm_providers(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	api_model TEXT NOT NULL DEFAULT '',
	context_window INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 1,
	temperature REAL NOT NULL DEFAULT 0.0,
	max_tokens INTEGER NOT NULL DEFAULT 0,
	thinking_enabled INTEGER NOT NULL DEFAULT 0,
	reasoning_effort TEXT NOT NULL DEFAULT '',
	vision INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_llm_models_provider ON llm_models(provider_id);

-- system_settings
CREATE TABLE IF NOT EXISTS system_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

-- projects
CREATE TABLE IF NOT EXISTS projects (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL UNIQUE,
	path TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	worktree_setup TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

-- authoritative server-owned mapping for L2 group memory identities
CREATE TABLE IF NOT EXISTS team_memory_owners (
	team_name TEXT PRIMARY KEY COLLATE NOCASE,
	owner_id TEXT NOT NULL UNIQUE,
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

-- mem_entries (BM25 memory store)
CREATE TABLE IF NOT EXISTS mem_entries (
	id TEXT PRIMARY KEY,
	content TEXT NOT NULL,
	content_hash TEXT NOT NULL UNIQUE,
	date TEXT NOT NULL,
	tags TEXT NOT NULL DEFAULT '',
	event_time TEXT NOT NULL,
	salience REAL NOT NULL DEFAULT 1.0,
	last_recalled_at TEXT NOT NULL DEFAULT '',
	memory_type TEXT NOT NULL DEFAULT 'legacy',
	scope_type TEXT NOT NULL DEFAULT 'global',
	scope_id TEXT NOT NULL DEFAULT '',
	source_type TEXT NOT NULL DEFAULT 'legacy',
	source_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'active',
	confidence REAL NOT NULL DEFAULT 1.0,
	expires_at TEXT NOT NULL DEFAULT '',
	supersedes_hash TEXT NOT NULL DEFAULT '',
	canonical_hash TEXT NOT NULL DEFAULT '',
	recall_count INTEGER NOT NULL DEFAULT 0,
	used_count INTEGER NOT NULL DEFAULT 0,
	last_used_at TEXT NOT NULL DEFAULT '',
	owner_type TEXT NOT NULL DEFAULT 'l1',
	owner_id TEXT NOT NULL DEFAULT '',
	subject_key TEXT NOT NULL DEFAULT '',
	valid_from TEXT NOT NULL DEFAULT '',
	valid_until TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT (datetime('now')),
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_mem_entries_date ON mem_entries(date);
CREATE INDEX IF NOT EXISTS idx_mem_entries_event_time ON mem_entries(event_time);

-- mem_fts (FTS5 virtual table over mem_entries)
CREATE VIRTUAL TABLE IF NOT EXISTS mem_fts USING fts5(
	content, date,
	content='mem_entries', content_rowid='rowid',
	tokenize='unicode61'
);
CREATE TRIGGER IF NOT EXISTS mem_fts_ai AFTER INSERT ON mem_entries BEGIN
	INSERT INTO mem_fts(rowid, content, date) VALUES (new.rowid, new.content, new.date);
END;
CREATE TRIGGER IF NOT EXISTS mem_fts_ad AFTER DELETE ON mem_entries BEGIN
	INSERT INTO mem_fts(mem_fts, rowid, content, date) VALUES('delete', old.rowid, old.content, old.date);
END;
CREATE TRIGGER IF NOT EXISTS mem_fts_au AFTER UPDATE ON mem_entries BEGIN
	INSERT INTO mem_fts(mem_fts, rowid, content, date) VALUES('delete', old.rowid, old.content, old.date);
	INSERT INTO mem_fts(rowid, content, date) VALUES (new.rowid, new.content, new.date);
END;

-- kg_nodes (knowledge graph nodes)
CREATE TABLE IF NOT EXISTS kg_nodes (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	type TEXT NOT NULL DEFAULT 'entity',
	mention_count INTEGER NOT NULL DEFAULT 1,
	first_seen TEXT NOT NULL,
	last_seen TEXT NOT NULL,
	confidence REAL NOT NULL DEFAULT 1.0,
	owner_type TEXT NOT NULL DEFAULT 'l1',
	owner_id TEXT NOT NULL DEFAULT '',
	UNIQUE(owner_type, owner_id, name COLLATE NOCASE)
);
CREATE INDEX IF NOT EXISTS idx_kg_nodes_type ON kg_nodes(type);
CREATE INDEX IF NOT EXISTS idx_kg_nodes_mention_count ON kg_nodes(mention_count DESC);

-- kg_edges (knowledge graph edges with temporal validity windows)
CREATE TABLE IF NOT EXISTS kg_edges (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	source INTEGER NOT NULL REFERENCES kg_nodes(id),
	target INTEGER NOT NULL REFERENCES kg_nodes(id),
	rel_type TEXT NOT NULL,
	weight REAL NOT NULL DEFAULT 1.0,
	evidence TEXT NOT NULL DEFAULT '',
	source_hash TEXT NOT NULL DEFAULT '',
	event_time TEXT NOT NULL,
	valid_from TEXT NOT NULL DEFAULT '',
	valid_until TEXT,
	last_reinforced TEXT NOT NULL DEFAULT '',
	owner_type TEXT NOT NULL DEFAULT 'l1',
	owner_id TEXT NOT NULL DEFAULT '',
	UNIQUE(source, target, rel_type)
);
CREATE INDEX IF NOT EXISTS idx_kg_edges_source ON kg_edges(source);
CREATE INDEX IF NOT EXISTS idx_kg_edges_target ON kg_edges(target);
CREATE INDEX IF NOT EXISTS idx_kg_edges_valid_until ON kg_edges(valid_until);
CREATE INDEX IF NOT EXISTS idx_kg_edges_source_hash ON kg_edges(source_hash);

-- kg_aliases (entity name aliases)
CREATE TABLE IF NOT EXISTS kg_aliases (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	alias TEXT NOT NULL,
	canonical TEXT NOT NULL,
	owner_type TEXT NOT NULL DEFAULT 'l1',
	owner_id TEXT NOT NULL DEFAULT '',
	UNIQUE(owner_type, owner_id, alias, canonical)
);

-- usage_metrics (token usage and router stats)
CREATE TABLE IF NOT EXISTS usage_metrics (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
	metric_category TEXT NOT NULL,
	usage_type TEXT NOT NULL DEFAULT '',
	team_id TEXT NOT NULL DEFAULT '',
	model_name TEXT NOT NULL DEFAULT '',
	prompt_tokens INTEGER NOT NULL DEFAULT 0,
	completion_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	cache_hit_tokens INTEGER NOT NULL DEFAULT 0,
	cache_miss_tokens INTEGER NOT NULL DEFAULT 0,
	classification_level TEXT NOT NULL DEFAULT '',
	classification_source TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_usage_metrics_timestamp ON usage_metrics(timestamp);
CREATE INDEX IF NOT EXISTS idx_usage_metrics_team ON usage_metrics(team_id, usage_type);

-- llm_call_metrics (request-level telemetry; legacy usage_metrics remains readable)
CREATE TABLE IF NOT EXISTS llm_call_metrics (
	call_id TEXT PRIMARY KEY,
	request_id TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL DEFAULT '',
	segment_id TEXT NOT NULL DEFAULT '',
	run_id TEXT NOT NULL DEFAULT '',
	agent_id TEXT NOT NULL DEFAULT '',
	team_id TEXT NOT NULL DEFAULT '',
	origin TEXT NOT NULL DEFAULT 'unknown',
	usage_type TEXT NOT NULL DEFAULT 'unknown',
	task_type TEXT NOT NULL DEFAULT 'unknown',
	provider_id TEXT NOT NULL DEFAULT '',
	model_id TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	finished_at TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'unknown',
	finish_reason TEXT NOT NULL DEFAULT '',
	error_code TEXT NOT NULL DEFAULT '',
	retry_count INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	prompt_tokens INTEGER NOT NULL DEFAULT 0,
	completion_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	cache_hit_tokens INTEGER NOT NULL DEFAULT 0,
	cache_miss_tokens INTEGER NOT NULL DEFAULT 0,
	reasoning_details_reported INTEGER NOT NULL DEFAULT 0,
	cache_details_reported INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_llm_call_metrics_finished ON llm_call_metrics(finished_at DESC, call_id DESC);
CREATE INDEX IF NOT EXISTS idx_llm_call_metrics_dimensions ON llm_call_metrics(team_id, origin, usage_type, task_type, status);
CREATE INDEX IF NOT EXISTS idx_llm_call_metrics_model ON llm_call_metrics(provider_id, model_id);

-- route_decisions_v2 keeps routing diagnostics separate from token telemetry.
CREATE TABLE IF NOT EXISTS route_decisions_v2 (
	decision_id TEXT PRIMARY KEY,
	request_id TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL DEFAULT '',
	run_id TEXT NOT NULL DEFAULT '',
	team_id TEXT NOT NULL DEFAULT '',
	task_type TEXT NOT NULL DEFAULT 'unknown',
	provider_id TEXT NOT NULL DEFAULT '',
	model_id TEXT NOT NULL DEFAULT '',
	classification_source TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'success',
	decided_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_route_decisions_v2_decided ON route_decisions_v2(decided_at DESC);
CREATE INDEX IF NOT EXISTS idx_route_decisions_v2_dimensions ON route_decisions_v2(team_id, task_type, classification_source, status);

-- classifier_decisions (fast-track vs LLM comparison for optimization)
CREATE TABLE IF NOT EXISTS classifier_decisions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
	prompt_trunc TEXT NOT NULL DEFAULT '',
	ft_level TEXT NOT NULL DEFAULT '',
	ft_confidence INTEGER NOT NULL DEFAULT 0,
	llm_invoked INTEGER NOT NULL DEFAULT 0,
	llm_level TEXT NOT NULL DEFAULT '',
	llm_confidence INTEGER NOT NULL DEFAULT 0,
	llm_error TEXT NOT NULL DEFAULT '',
	final_level TEXT NOT NULL DEFAULT '',
	final_source TEXT NOT NULL DEFAULT '',
	hybrid_applied INTEGER NOT NULL DEFAULT 0,
	prior_level TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_classifier_decisions_ts ON classifier_decisions(timestamp);

-- cron_execution_history
CREATE TABLE IF NOT EXISTS cron_execution_history (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	executed_at TEXT NOT NULL,
	completed_at TEXT NOT NULL,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'success' CHECK(status IN ('success','failed','panic')),
	result_summary TEXT NOT NULL DEFAULT '',
	error_message TEXT NOT NULL DEFAULT '',
	target_agent TEXT NOT NULL DEFAULT '',
	model_id TEXT NOT NULL DEFAULT '',
	provider_id TEXT NOT NULL DEFAULT '',
	reasoning_effort TEXT NOT NULL DEFAULT '',
	timeline_dir TEXT NOT NULL DEFAULT '',
	terminal_code TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_cron_history_task_id ON cron_execution_history(task_id);
CREATE INDEX IF NOT EXISTS idx_cron_history_executed_at ON cron_execution_history(executed_at);

-- skill_invocations: Skill tool call telemetry for listing ordering and
-- governance reporting.
CREATE TABLE IF NOT EXISTS skill_invocations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	agent_id TEXT NOT NULL DEFAULT '',
	skill_id TEXT NOT NULL,
	args TEXT NOT NULL DEFAULT '',
	result TEXT NOT NULL DEFAULT 'ok' CHECK(result IN ('ok','not_found','fork','error')),
	duration_ms INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_skill_invocations_skill ON skill_invocations(skill_id, created_at);

CREATE TABLE IF NOT EXISTS channel_senders (
	target_id TEXT NOT NULL,
	channel_type TEXT NOT NULL,
	metadata TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT (datetime('now')),
	PRIMARY KEY (target_id, channel_type)
);

-- errands: work handed to agents (docs/errands.md). Status changes go through
-- the transition table in internal/errand; events are removed by the store
-- because foreign keys are not enforced by this driver configuration.
CREATE TABLE IF NOT EXISTS errands (
	id TEXT PRIMARY KEY,
	parent_id TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL CHECK(length(trim(title)) > 0),
	notes TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'inbox' CHECK(status IN
		('inbox','todo','doing','blocked','waiting_user','takeover','paused','split','done','cancelled')),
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
CREATE UNIQUE INDEX IF NOT EXISTS idx_errands_source_ext ON errands(source, external_id) WHERE external_id != '';
CREATE INDEX IF NOT EXISTS idx_errands_status ON errands(status, priority DESC, due_at, created_at);
CREATE INDEX IF NOT EXISTS idx_errands_parent ON errands(parent_id) WHERE parent_id != '';

CREATE TABLE IF NOT EXISTS errand_events (
	id TEXT PRIMARY KEY,
	errand_id TEXT NOT NULL,
	at TEXT NOT NULL DEFAULT (datetime('now')),
	actor TEXT NOT NULL,
	kind TEXT NOT NULL,
	body TEXT NOT NULL DEFAULT '',
	run_id TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_errand_events_errand ON errand_events(errand_id, at);

-- previews: local ports the user mapped to p-<id> hostnames by hand
-- (internal/preview). Previews started by agents own a process and are not
-- stored: the process ends with SoloQueue.
CREATE TABLE IF NOT EXISTS previews (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	port INTEGER NOT NULL CHECK(port BETWEEN 1 AND 65535),
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
`

// migrate applies the schema snapshot on every startup.
// All DDL uses IF NOT EXISTS / IF EXISTS, so it is idempotent and safe
// regardless of the current database state.
func (d *DB) migrate() error {
	tx, err := d.Begin()
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	var priorVersion int
	if err := tx.QueryRow(`PRAGMA user_version`).Scan(&priorVersion); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("read user_version: %w", err)
	}
	if priorVersion < 22 {
		if _, err := tx.Exec(`DROP TABLE IF EXISTS mcp_policies`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("remove obsolete MCP table: %w", err)
		}
	}
	if _, err := tx.Exec(snapshot); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("apply snapshot: %w", err)
	}

	// Default model roles are now stored in settings as model_routes. The old
	// table was only a v1 cache and must not survive as an alternate source.
	if _, err := tx.Exec(`DROP TABLE IF EXISTS llm_default_models`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("remove legacy default models table: %w", err)
	}

	// v3: scheduled tasks require a user-facing title and an explicit task
	// level. CREATE TABLE IF NOT EXISTS does not alter existing databases, so
	// rebuild the table transactionally when either column is absent.
	hasTitle, err := tableHasColumn(tx, "scheduled_tasks", "title")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect scheduled_tasks title column: %w", err)
	}
	hasTaskLevel, err := tableHasColumn(tx, "scheduled_tasks", "task_level")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect scheduled_tasks task_level column: %w", err)
	}
	if !hasTitle {
		if _, err := tx.Exec(`
			DROP INDEX IF EXISTS idx_scheduled_tasks_next_run;
			ALTER TABLE scheduled_tasks RENAME TO scheduled_tasks_v2;
			CREATE TABLE scheduled_tasks (
				id TEXT PRIMARY KEY,
				title TEXT NOT NULL CHECK(length(trim(title)) > 0),
				task_level TEXT NOT NULL CHECK(task_level IN ('L0','L1','L2','L3','L4')),
				expression TEXT NOT NULL,
				instruction TEXT NOT NULL,
				target_agent TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','running','completed','failed')),
				last_run_at TEXT,
				next_run_at TEXT NOT NULL,
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		);
		INSERT INTO scheduled_tasks (
			id, title, task_level, expression, instruction, target_agent,
			status, last_run_at, next_run_at, created_at, updated_at
		)
		SELECT
			id,
			CASE
				WHEN length(trim(instruction)) > 0 THEN substr(trim(
					CASE WHEN instr(trim(instruction), char(10)) > 0
					THEN substr(trim(instruction), 1, instr(trim(instruction), char(10)) - 1)
					ELSE trim(instruction) END
				), 1, 100)
				ELSE 'Scheduled task ' || substr(id, 1, 8)
			END,
			CASE WHEN trim(target_agent) = '' OR upper(trim(target_agent)) = 'L1' THEN 'L1' ELSE 'L2' END,
			expression, instruction, target_agent, status, last_run_at,
			next_run_at, created_at, updated_at
		FROM scheduled_tasks_v2;
			DROP TABLE scheduled_tasks_v2;
			CREATE INDEX idx_scheduled_tasks_next_run ON scheduled_tasks(next_run_at) WHERE status = 'active';
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate scheduled_tasks v3: %w", err)
		}
	}

	// v4: add L4 to the scheduled_tasks task_level CHECK constraint. SQLite
	// cannot alter CHECK constraints in place, so rebuild existing v3 tables.
	var scheduledTasksSQL string
	if err := tx.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'scheduled_tasks'`).Scan(&scheduledTasksSQL); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect scheduled_tasks schema: %w", err)
	}
	if hasTaskLevel && !strings.Contains(scheduledTasksSQL, "'L4'") {
		if _, err := tx.Exec(`
			DROP INDEX IF EXISTS idx_scheduled_tasks_next_run;
			ALTER TABLE scheduled_tasks RENAME TO scheduled_tasks_v3;
			CREATE TABLE scheduled_tasks (
				id TEXT PRIMARY KEY,
				title TEXT NOT NULL CHECK(length(trim(title)) > 0),
				task_level TEXT NOT NULL CHECK(task_level IN ('L0','L1','L2','L3','L4')),
				expression TEXT NOT NULL,
				instruction TEXT NOT NULL,
				target_agent TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','running','completed','failed')),
				last_run_at TEXT,
				next_run_at TEXT NOT NULL,
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		);
		INSERT INTO scheduled_tasks (
			id, title, task_level, expression, instruction, target_agent,
			status, last_run_at, next_run_at, created_at, updated_at
		)
		SELECT
			id, title, task_level, expression, instruction, target_agent,
			status, last_run_at, next_run_at, created_at, updated_at
		FROM scheduled_tasks_v3;
			DROP TABLE scheduled_tasks_v3;
			CREATE INDEX idx_scheduled_tasks_next_run ON scheduled_tasks(next_run_at) WHERE status = 'active';
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate scheduled_tasks v4: %w", err)
		}
	}

	// v10: replace obsolete L0-L4 cron levels with the three task types used by
	// routing. Existing task data is retained: conversational levels become
	// general; implementation-oriented levels become engineering.
	// The v27 schema has neither column, so the presence of task_level is what
	// identifies a pre-v10 table.
	hasLegacyTaskLevel, err := tableHasColumn(tx, "scheduled_tasks", "task_level")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect scheduled_tasks task_level column: %w", err)
	}
	if hasLegacyTaskLevel {
		if _, err := tx.Exec(`
			DROP INDEX IF EXISTS idx_scheduled_tasks_next_run;
			ALTER TABLE scheduled_tasks RENAME TO scheduled_tasks_legacy_router;
			CREATE TABLE scheduled_tasks (
				id TEXT PRIMARY KEY,
				title TEXT NOT NULL CHECK(length(trim(title)) > 0),
				task_type TEXT NOT NULL CHECK(task_type IN ('general','engineering','research')),
				expression TEXT NOT NULL,
				instruction TEXT NOT NULL,
				target_agent TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','paused','running','completed','failed')),
				last_run_at TEXT,
				next_run_at TEXT NOT NULL,
				created_at TEXT NOT NULL DEFAULT (datetime('now')),
				updated_at TEXT NOT NULL DEFAULT (datetime('now'))
			);
			INSERT INTO scheduled_tasks (id, title, task_type, expression, instruction, target_agent, status, last_run_at, next_run_at, created_at, updated_at)
			SELECT id, title,
				CASE WHEN task_level IN ('L0', 'L1') THEN 'general' ELSE 'engineering' END,
				expression, instruction, target_agent, status, last_run_at, next_run_at, created_at, updated_at
			FROM scheduled_tasks_legacy_router;
			DROP TABLE scheduled_tasks_legacy_router;
			CREATE INDEX idx_scheduled_tasks_next_run ON scheduled_tasks(next_run_at) WHERE status = 'active';
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate scheduled_tasks to task types: %w", err)
		}
	}

	hasHistoryTaskLevel, err := tableHasColumn(tx, "cron_execution_history", "task_level")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect cron history task_level column: %w", err)
	}
	if hasHistoryTaskLevel {
		if _, err := tx.Exec(`
			ALTER TABLE cron_execution_history RENAME TO cron_execution_history_legacy_router;
			CREATE TABLE cron_execution_history (
				id TEXT PRIMARY KEY, task_id TEXT NOT NULL, executed_at TEXT NOT NULL, completed_at TEXT NOT NULL,
				duration_ms INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'success' CHECK(status IN ('success','failed','panic')),
				result_summary TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', task_type TEXT NOT NULL DEFAULT '',
				target_agent TEXT NOT NULL DEFAULT '', model_id TEXT NOT NULL DEFAULT '', provider_id TEXT NOT NULL DEFAULT '', timeline_dir TEXT NOT NULL DEFAULT ''
			);
			INSERT INTO cron_execution_history (id, task_id, executed_at, completed_at, duration_ms, status, result_summary, error_message, task_type, target_agent, model_id, provider_id, timeline_dir)
			SELECT id, task_id, executed_at, completed_at, duration_ms, status, result_summary, error_message,
				CASE WHEN task_level IN ('L0', 'L1') THEN 'general' ELSE 'engineering' END,
				target_agent, model_id, provider_id, timeline_dir
			FROM cron_execution_history_legacy_router;
			DROP TABLE cron_execution_history_legacy_router;
			CREATE INDEX IF NOT EXISTS idx_cron_history_task_id ON cron_execution_history(task_id);
			CREATE INDEX IF NOT EXISTS idx_cron_history_executed_at ON cron_execution_history(executed_at);
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate cron history to task types: %w", err)
		}
	}

	// v27: scheduled tasks no longer carry a task type. Each task stores an
	// optional model selection instead; empty means "use the default model",
	// which is what every task type resolved to before. SQLite cannot drop a
	// column named in a CHECK constraint, so rebuild the table.
	hasTaskType, err := tableHasColumn(tx, "scheduled_tasks", "task_type")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect scheduled_tasks task_type column: %w", err)
	}
	if hasTaskType {
		if _, err := tx.Exec(`
			DROP INDEX IF EXISTS idx_scheduled_tasks_next_run;
			ALTER TABLE scheduled_tasks RENAME TO scheduled_tasks_v26;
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
			INSERT INTO scheduled_tasks (id, title, expression, instruction, target_agent, status, last_run_at, next_run_at, created_at, updated_at)
			SELECT id, title, expression, instruction, target_agent, status, last_run_at, next_run_at, created_at, updated_at
			FROM scheduled_tasks_v26;
			DROP TABLE scheduled_tasks_v26;
			CREATE INDEX idx_scheduled_tasks_next_run ON scheduled_tasks(next_run_at) WHERE status = 'active';
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate scheduled_tasks to model selection: %w", err)
		}
	}

	// v6: change llm_models PRIMARY KEY from id to (provider_id, id) composite
	// so model IDs only need to be unique within each provider.
	{
		var pkSQL string
		if err := tx.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'llm_models'`).Scan(&pkSQL); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("inspect llm_models schema: %w", err)
		}
		if !strings.Contains(pkSQL, "PRIMARY KEY (provider_id, id)") {
			if _, err := tx.Exec(`
				CREATE TABLE llm_models_v6 (
					provider_id TEXT NOT NULL REFERENCES llm_providers(id) ON DELETE CASCADE,
					id TEXT NOT NULL,
					name TEXT NOT NULL,
					api_model TEXT NOT NULL DEFAULT '',
					context_window INTEGER NOT NULL DEFAULT 0,
					enabled INTEGER NOT NULL DEFAULT 1,
					temperature REAL NOT NULL DEFAULT 0.0,
					max_tokens INTEGER NOT NULL DEFAULT 0,
					thinking_enabled INTEGER NOT NULL DEFAULT 0,
					reasoning_effort TEXT NOT NULL DEFAULT '',
					vision INTEGER NOT NULL DEFAULT 0,
					created_at TEXT NOT NULL DEFAULT (datetime('now')),
					updated_at TEXT NOT NULL DEFAULT (datetime('now')),
					PRIMARY KEY (provider_id, id)
				);
				INSERT INTO llm_models_v6 SELECT * FROM llm_models;
				DROP TABLE llm_models;
				ALTER TABLE llm_models_v6 RENAME TO llm_models;
				CREATE INDEX IF NOT EXISTS idx_llm_models_provider ON llm_models(provider_id);
			`); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migrate llm_models v6: %w", err)
			}
		}
	}

	// Drop legacy tables no longer in use.
	// NOTE: memories is NOT dropped — it is used by the vector store.
	tx.Exec(`
		DROP TABLE IF EXISTS issue_comments;
		DROP TABLE IF EXISTS todo_dependencies;
		DROP TABLE IF EXISTS todo_items;
		DROP TABLE IF EXISTS issue;
		DROP TABLE IF EXISTS old_plans;
		DROP TABLE IF EXISTS plans;
		DROP TABLE IF EXISTS teams;
		DROP TABLE IF EXISTS agents;
	`)

	// Migrate legacy memories data into mem_entries if the old table still has
	// entries that were created before the vector store took over the table.
	// Error is ignored — the table may not exist or contain no legacy rows.
	tx.Exec(`
		INSERT OR IGNORE INTO mem_entries (id, content, content_hash, date, tags, event_time, salience, created_at)
		SELECT
			id,
			content,
			'legacy:' || id,
			COALESCE(substr(timestamp, 1, 10), date('now')),
			COALESCE(NULLIF(source, ''), 'legacy'),
			COALESCE(NULLIF(timestamp, ''), datetime('now')),
			0.5,
			COALESCE(NULLIF(timestamp, ''), datetime('now'))
		FROM memories
		WHERE content IS NOT NULL AND content != ''
	`)

	// v8: add typed, scoped lifecycle metadata to long-term memories. Columns
	// are added individually so existing local databases keep their rowids and
	// FTS external-content links intact.
	memoryColumns := []struct {
		name string
		ddl  string
	}{
		{"memory_type", `ALTER TABLE mem_entries ADD COLUMN memory_type TEXT NOT NULL DEFAULT 'legacy'`},
		{"scope_type", `ALTER TABLE mem_entries ADD COLUMN scope_type TEXT NOT NULL DEFAULT 'global'`},
		{"scope_id", `ALTER TABLE mem_entries ADD COLUMN scope_id TEXT NOT NULL DEFAULT ''`},
		{"source_type", `ALTER TABLE mem_entries ADD COLUMN source_type TEXT NOT NULL DEFAULT 'legacy'`},
		{"source_id", `ALTER TABLE mem_entries ADD COLUMN source_id TEXT NOT NULL DEFAULT ''`},
		{"status", `ALTER TABLE mem_entries ADD COLUMN status TEXT NOT NULL DEFAULT 'active'`},
		{"confidence", `ALTER TABLE mem_entries ADD COLUMN confidence REAL NOT NULL DEFAULT 1.0`},
		{"expires_at", `ALTER TABLE mem_entries ADD COLUMN expires_at TEXT NOT NULL DEFAULT ''`},
		{"supersedes_hash", `ALTER TABLE mem_entries ADD COLUMN supersedes_hash TEXT NOT NULL DEFAULT ''`},
		{"canonical_hash", `ALTER TABLE mem_entries ADD COLUMN canonical_hash TEXT NOT NULL DEFAULT ''`},
		{"recall_count", `ALTER TABLE mem_entries ADD COLUMN recall_count INTEGER NOT NULL DEFAULT 0`},
		{"used_count", `ALTER TABLE mem_entries ADD COLUMN used_count INTEGER NOT NULL DEFAULT 0`},
		{"last_used_at", `ALTER TABLE mem_entries ADD COLUMN last_used_at TEXT NOT NULL DEFAULT ''`},
		{"updated_at", `ALTER TABLE mem_entries ADD COLUMN updated_at TEXT NOT NULL DEFAULT ''`},
		{"owner_type", `ALTER TABLE mem_entries ADD COLUMN owner_type TEXT NOT NULL DEFAULT 'l1'`},
		{"owner_id", `ALTER TABLE mem_entries ADD COLUMN owner_id TEXT NOT NULL DEFAULT ''`},
	}
	memorySchemaChanged := false
	for _, column := range memoryColumns {
		hasColumn, err := tableHasColumn(tx, "mem_entries", column.name)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("inspect mem_entries %s column: %w", column.name, err)
		}
		if !hasColumn {
			if _, err := tx.Exec(column.ddl); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migrate mem_entries v8 add %s: %w", column.name, err)
			}
			memorySchemaChanged = true
		}
	}
	if memorySchemaChanged {
		if _, err := tx.Exec(`
			INSERT INTO mem_fts(mem_fts) VALUES('rebuild');
			UPDATE mem_entries SET updated_at = created_at WHERE updated_at = '';
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate mem_entries v8 data: %w", err)
		}
	}
	if _, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_mem_entries_scope_status
			ON mem_entries(scope_type, scope_id, status);
		CREATE INDEX IF NOT EXISTS idx_mem_entries_canonical
			ON mem_entries(canonical_hash);
		CREATE INDEX IF NOT EXISTS idx_mem_entries_owner_scope_status
			ON mem_entries(owner_type, owner_id, scope_type, scope_id, status);
	`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate mem_entries v8 indexes: %w", err)
	}

	// v19: memory authorization is owner-first. Existing main-database rows
	// are explicitly L1; no ownership is inferred from legacy scopes.
	hasKGOwner, err := tableHasColumn(tx, "kg_nodes", "owner_type")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect kg_nodes owner_type column: %w", err)
	}
	if !hasKGOwner {
		if _, err := tx.Exec(`
			CREATE TABLE kg_nodes_v19 (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				name TEXT NOT NULL,
				type TEXT NOT NULL DEFAULT 'entity',
				mention_count INTEGER NOT NULL DEFAULT 1,
				first_seen TEXT NOT NULL,
				last_seen TEXT NOT NULL,
				confidence REAL NOT NULL DEFAULT 1.0,
				owner_type TEXT NOT NULL DEFAULT 'l1',
				owner_id TEXT NOT NULL DEFAULT '',
				UNIQUE(owner_type, owner_id, name COLLATE NOCASE)
			);
			INSERT INTO kg_nodes_v19 (id, name, type, mention_count, first_seen, last_seen, confidence, owner_type, owner_id)
			SELECT id, name, type, mention_count, first_seen, last_seen, confidence, 'l1', '' FROM kg_nodes;

			CREATE TABLE kg_edges_v19 (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				source INTEGER NOT NULL REFERENCES kg_nodes_v19(id),
				target INTEGER NOT NULL REFERENCES kg_nodes_v19(id),
				rel_type TEXT NOT NULL,
				weight REAL NOT NULL DEFAULT 1.0,
				evidence TEXT NOT NULL DEFAULT '',
				source_hash TEXT NOT NULL DEFAULT '',
				event_time TEXT NOT NULL,
				valid_from TEXT NOT NULL DEFAULT '',
				valid_until TEXT,
				last_reinforced TEXT NOT NULL DEFAULT '',
				owner_type TEXT NOT NULL DEFAULT 'l1',
				owner_id TEXT NOT NULL DEFAULT '',
				UNIQUE(source, target, rel_type)
			);
			INSERT INTO kg_edges_v19 (id, source, target, rel_type, weight, evidence, source_hash, event_time, valid_from, valid_until, last_reinforced, owner_type, owner_id)
			SELECT id, source, target, rel_type, weight, evidence, source_hash, event_time, valid_from, valid_until, last_reinforced, 'l1', '' FROM kg_edges;

			CREATE TABLE kg_aliases_v19 (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				alias TEXT NOT NULL,
				canonical TEXT NOT NULL,
				owner_type TEXT NOT NULL DEFAULT 'l1',
				owner_id TEXT NOT NULL DEFAULT '',
				UNIQUE(owner_type, owner_id, alias, canonical)
			);
			INSERT INTO kg_aliases_v19 (id, alias, canonical, owner_type, owner_id)
			SELECT id, alias, canonical, 'l1', '' FROM kg_aliases;

			DROP TABLE kg_aliases;
			DROP TABLE kg_edges;
			DROP TABLE kg_nodes;
			ALTER TABLE kg_nodes_v19 RENAME TO kg_nodes;
			ALTER TABLE kg_edges_v19 RENAME TO kg_edges;
			ALTER TABLE kg_aliases_v19 RENAME TO kg_aliases;
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate memory graph ownership v19: %w", err)
		}
	}
	if _, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_kg_nodes_owner_name ON kg_nodes(owner_type, owner_id, name);
		CREATE INDEX IF NOT EXISTS idx_kg_nodes_type ON kg_nodes(type);
		CREATE INDEX IF NOT EXISTS idx_kg_nodes_mention_count ON kg_nodes(mention_count DESC);
		CREATE INDEX IF NOT EXISTS idx_kg_edges_owner_source ON kg_edges(owner_type, owner_id, source);
		CREATE INDEX IF NOT EXISTS idx_kg_edges_owner_target ON kg_edges(owner_type, owner_id, target);
		CREATE INDEX IF NOT EXISTS idx_kg_edges_valid_until ON kg_edges(valid_until);
		CREATE INDEX IF NOT EXISTS idx_kg_edges_source_hash ON kg_edges(source_hash);
	`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("create memory owner indexes v19: %w", err)
	}

	// v20: memory revisions use explicit subject identity and validity intervals
	// so current recall and historical recall share one durable source of truth.
	memoryRevisionColumns := []struct {
		name string
		ddl  string
	}{
		{"subject_key", `ALTER TABLE mem_entries ADD COLUMN subject_key TEXT NOT NULL DEFAULT ''`},
		{"valid_from", `ALTER TABLE mem_entries ADD COLUMN valid_from TEXT NOT NULL DEFAULT ''`},
		{"valid_until", `ALTER TABLE mem_entries ADD COLUMN valid_until TEXT NOT NULL DEFAULT ''`},
	}
	memoryRevisionSchemaChanged := false
	for _, column := range memoryRevisionColumns {
		hasColumn, err := tableHasColumn(tx, "mem_entries", column.name)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("inspect mem_entries %s column: %w", column.name, err)
		}
		if !hasColumn {
			if _, err := tx.Exec(column.ddl); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migrate mem_entries v20 add %s: %w", column.name, err)
			}
			memoryRevisionSchemaChanged = true
		}
	}
	if memoryRevisionSchemaChanged {
		// Existing external-content FTS indexes may not contain legacy rows yet;
		// rebuild before UPDATE triggers attempt to delete their old terms.
		if _, err := tx.Exec(`INSERT INTO mem_fts(mem_fts) VALUES('rebuild')`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate mem_entries v20 rebuild fts: %w", err)
		}
	}
	if _, err := tx.Exec(`
		UPDATE mem_entries
		SET valid_from = COALESCE(NULLIF(event_time, ''), created_at)
		WHERE valid_from = '';
		UPDATE mem_entries
		SET valid_until = updated_at
		WHERE status = 'superseded' AND valid_until = '';
	`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate mem_entries v20 data: %w", err)
	}
	if _, err := tx.Exec(`
		CREATE UNIQUE INDEX IF NOT EXISTS idx_mem_entries_active_subject
		ON mem_entries(owner_type, owner_id, scope_type, scope_id, memory_type, subject_key)
		WHERE status = 'active'
		  AND subject_key != ''
		  AND memory_type IN ('preference', 'decision', 'stable_fact');
	`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate mem_entries v20 subject index: %w", err)
	}

	// Fix corrupted llm_models rows where the "vision" column accidentally holds
	// a timestamp string (caused by a column-offset bug when the vision column was
	// first introduced). In affected rows the data is shifted: vision has the
	// original created_at, created_at has the original updated_at, and updated_at
	// has the original vision 0/1 value. We swap them back into place.
	tx.Exec(`
		UPDATE llm_models
		SET created_at = vision,
		    updated_at = created_at,
		    vision = CAST(updated_at AS INTEGER)
		WHERE typeof(vision) != 'integer'
	`)

	// v17: usage analytics intentionally excludes pricing. Rebuild databases
	// created by v16 so future telemetry cannot retain cost information.
	hasEstimatedCost, err := tableHasColumn(tx, "llm_call_metrics", "estimated_cost_microusd")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect llm_call_metrics estimated cost column: %w", err)
	}
	if hasEstimatedCost {
		if _, err := tx.Exec(`
			DROP INDEX IF EXISTS idx_llm_call_metrics_finished;
			DROP INDEX IF EXISTS idx_llm_call_metrics_dimensions;
			DROP INDEX IF EXISTS idx_llm_call_metrics_model;
			ALTER TABLE llm_call_metrics RENAME TO llm_call_metrics_v16;
			CREATE TABLE llm_call_metrics (
				call_id TEXT PRIMARY KEY,
				request_id TEXT NOT NULL DEFAULT '',
				session_id TEXT NOT NULL DEFAULT '',
				run_id TEXT NOT NULL DEFAULT '',
				agent_id TEXT NOT NULL DEFAULT '',
				team_id TEXT NOT NULL DEFAULT '',
				origin TEXT NOT NULL DEFAULT 'unknown',
				usage_type TEXT NOT NULL DEFAULT 'unknown',
				task_type TEXT NOT NULL DEFAULT 'unknown',
				provider_id TEXT NOT NULL DEFAULT '',
				model_id TEXT NOT NULL DEFAULT '',
				started_at TEXT NOT NULL,
				finished_at TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'unknown',
				finish_reason TEXT NOT NULL DEFAULT '',
				error_code TEXT NOT NULL DEFAULT '',
				retry_count INTEGER NOT NULL DEFAULT 0,
				duration_ms INTEGER NOT NULL DEFAULT 0,
				prompt_tokens INTEGER NOT NULL DEFAULT 0,
				completion_tokens INTEGER NOT NULL DEFAULT 0,
				reasoning_tokens INTEGER NOT NULL DEFAULT 0,
				total_tokens INTEGER NOT NULL DEFAULT 0,
				cache_hit_tokens INTEGER NOT NULL DEFAULT 0,
				cache_miss_tokens INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL DEFAULT (datetime('now'))
			);
			INSERT INTO llm_call_metrics (
				call_id, request_id, session_id, run_id, agent_id, team_id,
				origin, usage_type, task_type, provider_id, model_id,
				started_at, finished_at, status, finish_reason, error_code,
				retry_count, duration_ms, prompt_tokens, completion_tokens,
				reasoning_tokens, total_tokens, cache_hit_tokens, cache_miss_tokens,
				created_at
			)
			SELECT
				call_id, request_id, session_id, run_id, agent_id, team_id,
				origin, usage_type, task_type, provider_id, model_id,
				started_at, finished_at, status, finish_reason, error_code,
				retry_count, duration_ms, prompt_tokens, completion_tokens,
				reasoning_tokens, total_tokens, cache_hit_tokens, cache_miss_tokens,
				created_at
			FROM llm_call_metrics_v16;
			DROP TABLE llm_call_metrics_v16;
			CREATE INDEX idx_llm_call_metrics_finished ON llm_call_metrics(finished_at DESC, call_id DESC);
			CREATE INDEX idx_llm_call_metrics_dimensions ON llm_call_metrics(team_id, origin, usage_type, task_type, status);
			CREATE INDEX idx_llm_call_metrics_model ON llm_call_metrics(provider_id, model_id);
		`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("remove llm_call_metrics estimated cost column: %w", err)
		}
	}

	// v18: zero token details and absent provider details have different
	// meanings, so coverage needs explicit provider-reported markers.
	metricCoverageColumns := []struct {
		name string
		ddl  string
	}{
		{"reasoning_details_reported", `ALTER TABLE llm_call_metrics ADD COLUMN reasoning_details_reported INTEGER NOT NULL DEFAULT 0`},
		{"cache_details_reported", `ALTER TABLE llm_call_metrics ADD COLUMN cache_details_reported INTEGER NOT NULL DEFAULT 0`},
	}
	segmentColumnPresent, err := tableHasColumn(tx, "llm_call_metrics", "segment_id")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect llm_call_metrics segment_id column: %w", err)
	}
	if !segmentColumnPresent {
		if _, err := tx.Exec(`ALTER TABLE llm_call_metrics ADD COLUMN segment_id TEXT NOT NULL DEFAULT ''`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate llm_call_metrics add segment_id: %w", err)
		}
	}
	for _, column := range metricCoverageColumns {
		hasColumn, err := tableHasColumn(tx, "llm_call_metrics", column.name)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("inspect llm_call_metrics %s column: %w", column.name, err)
		}
		if !hasColumn {
			if _, err := tx.Exec(column.ddl); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migrate llm_call_metrics add %s: %w", column.name, err)
			}
		}
	}

	cronHistoryColumns := []struct {
		table string
		name  string
		ddl   string
	}{
		{"cron_execution_history", "details_expired", `ALTER TABLE cron_execution_history ADD COLUMN details_expired INTEGER NOT NULL DEFAULT 0`},
		{"llm_call_metrics", "attempt_count", `ALTER TABLE llm_call_metrics ADD COLUMN attempt_count INTEGER NOT NULL DEFAULT 0`},
		{"llm_call_metrics", "attempts_reported", `ALTER TABLE llm_call_metrics ADD COLUMN attempts_reported INTEGER NOT NULL DEFAULT 0`},
		{"llm_call_metrics", "ttft_ms", `ALTER TABLE llm_call_metrics ADD COLUMN ttft_ms INTEGER NOT NULL DEFAULT 0`},
		{"llm_call_metrics", "gen_ms", `ALTER TABLE llm_call_metrics ADD COLUMN gen_ms INTEGER NOT NULL DEFAULT 0`},
		{"cron_execution_history", "terminal_code", `ALTER TABLE cron_execution_history ADD COLUMN terminal_code TEXT NOT NULL DEFAULT ''`},
		{"cron_execution_history", "reasoning_effort", `ALTER TABLE cron_execution_history ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT ''`},
		// v29: command run in a new errand worktree (docs/errands.md).
		{"projects", "worktree_setup", `ALTER TABLE projects ADD COLUMN worktree_setup TEXT NOT NULL DEFAULT ''`},
	}
	for _, column := range cronHistoryColumns {
		hasColumn, err := tableHasColumn(tx, column.table, column.name)
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("inspect %s %s column: %w", column.table, column.name, err)
		}
		if !hasColumn {
			if _, err := tx.Exec(column.ddl); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("migrate %s add %s: %w", column.table, column.name, err)
			}
		}
	}

	// v27: cron history no longer records a task type.
	hasHistoryTaskType, err := tableHasColumn(tx, "cron_execution_history", "task_type")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("inspect cron history task_type column: %w", err)
	}
	if hasHistoryTaskType {
		if _, err := tx.Exec(`ALTER TABLE cron_execution_history DROP COLUMN task_type`); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("drop cron history task_type: %w", err)
		}
	}

	if err := migrateScheduledTaskNotify(tx); err != nil {
		_ = tx.Rollback()
		return err
	}

	if err := migrateErrandSplitStatus(tx); err != nil {
		_ = tx.Rollback()
		return err
	}

	if err := migrateL1MemoryToGlobal(tx); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate L1 memory to global scope: %w", err)
	}

	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("bump user_version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	return nil
}

func tableHasColumn(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, dataType string
		var notNull, pk int
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// migrateScheduledTaskNotify adds scheduled_tasks.notify (v32). Tasks that
// existed before the column keep delivering to the notification channel, as
// they always did; new tasks get an explicit value from the cron store.
func migrateScheduledTaskNotify(tx *sql.Tx) error {
	hasNotify, err := tableHasColumn(tx, "scheduled_tasks", "notify")
	if err != nil {
		return fmt.Errorf("inspect scheduled_tasks notify column: %w", err)
	}
	if hasNotify {
		return nil
	}
	if _, err := tx.Exec(`ALTER TABLE scheduled_tasks ADD COLUMN notify INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("migrate scheduled_tasks add notify: %w", err)
	}
	if _, err := tx.Exec(`UPDATE scheduled_tasks SET notify = 1`); err != nil {
		return fmt.Errorf("migrate scheduled_tasks notify for existing tasks: %w", err)
	}
	return nil
}

// migrateErrandSplitStatus adds 'split' to the errands status CHECK (v31).
// SQLite cannot alter a CHECK constraint in place, so an older table is
// rebuilt with its rows and indexes.
func migrateErrandSplitStatus(tx *sql.Tx) error {
	var errandsSQL string
	if err := tx.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'errands'`).Scan(&errandsSQL); err != nil {
		return fmt.Errorf("inspect errands schema: %w", err)
	}
	if strings.Contains(errandsSQL, "'split'") {
		return nil
	}
	columns := `id, parent_id, title, notes, status, priority, due_at, project_id, target_team, session_id,
		base_ref, base_commit, branch, worktree_path, worktree_state, source, external_id, external_url,
		source_state, origin, lease_until, stall_count, finished_at, last_synced_at, created_at, updated_at`
	if _, err := tx.Exec(`
		DROP INDEX IF EXISTS idx_errands_source_ext;
		DROP INDEX IF EXISTS idx_errands_status;
		DROP INDEX IF EXISTS idx_errands_parent;
		ALTER TABLE errands RENAME TO errands_v30;
		CREATE TABLE errands (
			id TEXT PRIMARY KEY,
			parent_id TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL CHECK(length(trim(title)) > 0),
			notes TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'inbox' CHECK(status IN
				('inbox','todo','doing','blocked','waiting_user','takeover','paused','split','done','cancelled')),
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
		INSERT INTO errands (` + columns + `) SELECT ` + columns + ` FROM errands_v30;
		DROP TABLE errands_v30;
		CREATE UNIQUE INDEX idx_errands_source_ext ON errands(source, external_id) WHERE external_id != '';
		CREATE INDEX idx_errands_status ON errands(status, priority DESC, due_at, created_at);
		CREATE INDEX idx_errands_parent ON errands(parent_id) WHERE parent_id != '';
	`); err != nil {
		return fmt.Errorf("migrate errands v31: %w", err)
	}
	return nil
}
