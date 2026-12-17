package preview

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/db"
)

func TestSQLStoreRoundTrip(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := NewSQLStore(d)
	ctx := context.Background()
	at := time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)
	if err := s.SaveManual(ctx, Manual{ID: "abcd2345", Name: "api", Port: 8080, CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveManual(ctx, Manual{ID: "bad", Name: "x", Port: 0, CreatedAt: at}); err == nil {
		t.Fatal("port 0 stored")
	}
	got, err := s.ListManual(ctx)
	if err != nil || len(got) != 1 || got[0] != (Manual{ID: "abcd2345", Name: "api", Port: 8080, CreatedAt: at}) {
		t.Fatalf("list = %+v, %v", got, err)
	}
	if err := s.DeleteManual(ctx, "abcd2345"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.ListManual(ctx); len(got) != 0 {
		t.Fatalf("after delete = %+v", got)
	}
}
