package server

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
)

func newEvidenceEngine(t *testing.T) *engine.Engine {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "soloqueue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	log, err := logger.System(t.TempDir(), logger.WithConsole(false), logger.WithFile(false))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	return engine.New(database.DB, &database.WMu, nil, nil, log)
}

func remember(t *testing.T, access engine.Access, content, memoryType string) {
	t.Helper()
	if _, err := access.Ingest(context.Background(), engine.MemoryCandidate{
		Content: content, MemoryType: memoryType, SourceType: engine.SourceExplicit, ExplicitUserRequest: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProfileEvidenceFromEngineKeepsOnlyFactsAboutTheUser(t *testing.T) {
	eng := newEvidenceEngine(t)
	l1 := eng.BindL1(engine.ScopeGlobal, "", true)
	remember(t, l1, "The user works as a backend engineer on the billing project", engine.MemoryTypeStableFact)
	remember(t, l1, "The user prefers Go as the main programming language", engine.MemoryTypePreference)
	remember(t, l1, "To fix the billing project build, delete the vendor directory", engine.MemoryTypeReusableSolution)

	// Another owner's memory must never leak into the user's profile.
	group, err := eng.BindL2Group("11111111-1111-4111-8111-111111111111")
	if err != nil {
		t.Fatal(err)
	}
	remember(t, group, "The user is secretly a pirate captain on the billing project", engine.MemoryTypeStableFact)

	items, err := ProfileEvidenceFromEngine(func() *engine.Engine { return eng })(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var joined []string
	for _, it := range items {
		joined = append(joined, it.Content)
	}
	all := strings.Join(joined, "\n")
	if !strings.Contains(all, "backend engineer") || !strings.Contains(all, "prefers Go") {
		t.Fatalf("facts and preferences must be offered as evidence, got %q", all)
	}
	if strings.Contains(all, "vendor directory") {
		t.Error("reusable solutions are about work, not about the user")
	}
	if strings.Contains(all, "pirate") {
		t.Error("another owner's memory must not leak")
	}
}

func TestProfileEvidenceFromEngineDoesNotDependOnKeywords(t *testing.T) {
	eng := newEvidenceEngine(t)
	l1 := eng.BindL1(engine.ScopeGlobal, "", true)
	remember(t, l1, "用户目前是后端技术负责人，主要做计费系统", engine.MemoryTypeStableFact)
	remember(t, l1, "Prefers short answers without headings", engine.MemoryTypePreference)

	items, err := ProfileEvidenceFromEngine(func() *engine.Engine { return eng })(context.Background(), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("non-English and unrelated-wording memories must still be offered, got %+v", items)
	}
}

func TestProfileEvidenceFromEngineSkipsMemoriesOlderThanTheProfile(t *testing.T) {
	eng := newEvidenceEngine(t)
	remember(t, eng.BindL1(engine.ScopeGlobal, "", true), "The user works as a backend engineer", engine.MemoryTypeStableFact)
	evidence := ProfileEvidenceFromEngine(func() *engine.Engine { return eng })

	// The profile was saved after the memory was written: it is already covered.
	items, err := evidence(context.Background(), time.Now().Add(time.Hour))
	if err != nil || len(items) != 0 {
		t.Fatalf("a memory older than the file must be skipped, got %v %v", items, err)
	}
	// The profile predates the memory: it is new information.
	items, err = evidence(context.Background(), time.Now().Add(-time.Hour))
	if err != nil || len(items) != 1 {
		t.Fatalf("a memory newer than the file must be offered, got %v %v", items, err)
	}
	// No profile yet: everything counts.
	items, err = evidence(context.Background(), time.Time{})
	if err != nil || len(items) != 1 {
		t.Fatalf("without a profile every memory counts, got %v %v", items, err)
	}
}

func TestRecordedAfter(t *testing.T) {
	since := time.Date(2026, 11, 20, 8, 30, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		createdAt string
		want      bool
	}{
		"sqlite UTC timestamp, later":    {"2026-11-20 08:30:01", true},
		"sqlite UTC timestamp, same":     {"2026-11-20 08:30:00", false},
		"sqlite UTC timestamp, earlier":  {"2026-11-19 23:59:59", false},
		"RFC3339 in another zone, later": {"2026-11-20T17:00:00+08:00", true},
		"unreadable is kept":             {"yesterday", true},
		"empty is kept":                  {"", true},
	} {
		if got := recordedAfter(engine.MemoryEntry{CreatedAt: tc.createdAt}, since); got != tc.want {
			t.Errorf("%s: recordedAfter(%q) = %v, want %v", name, tc.createdAt, got, tc.want)
		}
	}
	if !recordedAfter(engine.MemoryEntry{CreatedAt: "2000-01-01 00:00:00"}, time.Time{}) {
		t.Error("a zero bound must accept everything")
	}
}

func TestProfileEvidenceFromEngineWithoutMemory(t *testing.T) {
	items, err := ProfileEvidenceFromEngine(func() *engine.Engine { return nil })(context.Background(), time.Time{})
	if err != nil || len(items) != 0 {
		t.Fatalf("disabled memory must yield nothing, got %v %v", items, err)
	}
	empty, err := ProfileEvidenceFromEngine(func() *engine.Engine { return newEvidenceEngine(t) })(context.Background(), time.Time{})
	if err != nil || len(empty) != 0 {
		t.Fatalf("an empty memory must yield nothing, got %v %v", empty, err)
	}
}
