package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func TestLLMCallMetricTTFTRoundTrip(t *testing.T) {
	database, err := Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	now := time.Now()
	err = database.InsertLLMCallMetric(context.Background(), LLMCallMetric{
		CallID: "c1", RequestID: "r1", SessionID: "s1", StartedAt: now, FinishedAt: now,
		CompletionTokens: 100, TTFTMS: 700, GenMS: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	calls, err := database.ObservationCalls(context.Background(), "s1", "r1")
	if err != nil || len(calls) != 1 {
		t.Fatalf("calls=%v err=%v", calls, err)
	}
	if calls[0].TTFTMS != 700 || calls[0].GenMS != 1000 {
		t.Fatalf("ttft/gen = %d/%d", calls[0].TTFTMS, calls[0].GenMS)
	}
}

// A database created before the columns existed must open, keep its rows and
// report zero (unknown) timings for them.
func TestLLMCallMetricTTFTMigratesOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := database.Exec(`INSERT INTO llm_call_metrics (call_id, request_id, session_id, started_at, finished_at) VALUES ('old','r1','s1',?,?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	database.Close()

	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Skipf("raw driver unavailable: %v", err)
	}
	if _, err := raw.Exec(`ALTER TABLE llm_call_metrics DROP COLUMN ttft_ms`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`ALTER TABLE llm_call_metrics DROP COLUMN gen_ms`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 25`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	database, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	calls, err := database.ObservationCalls(context.Background(), "s1", "r1")
	if err != nil || len(calls) != 1 || calls[0].TTFTMS != 0 || calls[0].GenMS != 0 {
		t.Fatalf("calls=%+v err=%v", calls, err)
	}
}
