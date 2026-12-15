package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
)

func newSyncFixture(t *testing.T) (Tool, *errand.Store) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "errands.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	st := errand.NewStore(d)
	return NewSyncErrandsTool(st), st
}

func runSync(t *testing.T, tool Tool, args map[string]any) (map[string]any, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	out, err := tool.Execute(context.Background(), string(raw))
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("decode %s: %v", out, err)
	}
	return m, nil
}

func TestSyncErrandsUpsertReconcileList(t *testing.T) {
	tool, st := newSyncFixture(t)
	items := []map[string]any{
		{"id": "a", "title": "Renew passport", "due": "2027-01-05"},
		{"id": "b", "title": "Fix the gate"},
		{"id": "c", "title": "Old", "completed": true},
		{"id": "d", "title": "Bad date", "due": "soon"},
	}
	res, err := runSync(t, tool, map[string]any{"action": "upsert", "source": "google_tasks", "items": items})
	if err != nil {
		t.Fatal(err)
	}
	if res["created"] != float64(2) || res["skipped_completed"] != float64(1) || len(res["failed"].([]any)) != 1 {
		t.Fatalf("first sync = %v", res)
	}
	// Ten more syncs create nothing.
	for i := 0; i < 10; i++ {
		res, _ = runSync(t, tool, map[string]any{"action": "upsert", "source": "google_tasks", "items": items[:3]})
		if res["created"] != float64(0) || res["unchanged"] != float64(2) {
			t.Fatalf("repeat %d = %v", i, res)
		}
	}
	all, _ := st.List(context.Background(), errand.ListFilter{})
	if len(all) != 2 {
		t.Fatalf("errands = %d", len(all))
	}

	if _, err := runSync(t, tool, map[string]any{"action": "reconcile", "source": "google_tasks", "seen_ids": []string{}}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("empty reconcile err = %v", err)
	}
	res, err = runSync(t, tool, map[string]any{"action": "reconcile", "source": "google_tasks", "seen_ids": []string{"a"}})
	if err != nil || len(res["removed"].([]any)) != 1 {
		t.Fatalf("reconcile = %v, %v", res, err)
	}
	res, _ = runSync(t, tool, map[string]any{"action": "list", "source": "google_tasks"})
	if len(res["errands"].([]any)) != 2 {
		t.Fatalf("list = %v", res)
	}
	if _, err := runSync(t, tool, map[string]any{"action": "list", "source": "local"}); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("reserved source err = %v", err)
	}
}
