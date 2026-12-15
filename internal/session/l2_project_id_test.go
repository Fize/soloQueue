package session

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A session's project must survive a restart: errand sessions run in
// worktrees outside the project path, so the path cannot recover it.
func TestL2SessionStore_ProjectIDPersistsAcrossRestore(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(t, dir)

	id := "project-session"
	if _, err := store.Create(context.Background(), id, "dev", "proj-1", t.TempDir()); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "logs", "timelines", "l2-"+id), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Any metadata write seeds the creation fields, including the project.
	store.SetName(id, "Named")

	meta, err := LoadMeta(dir, id)
	if err != nil {
		t.Fatalf("LoadMeta: %v", err)
	}
	if meta.ProjectID != "proj-1" {
		t.Fatalf("meta.ProjectID = %q, want proj-1", meta.ProjectID)
	}

	restored := newTestStore(t, dir)
	if err := restored.restoreFromDisk(context.Background(), id); err != nil {
		t.Fatalf("restoreFromDisk: %v", err)
	}
	entry := restored.GetEntry(id)
	if entry == nil || entry.ProjectID != "proj-1" {
		t.Fatalf("restored entry = %+v, want project proj-1", entry)
	}
	for _, info := range restored.List() {
		if info.ID == id && info.ProjectID != "proj-1" {
			t.Fatalf("List ProjectID = %q", info.ProjectID)
		}
	}
}

// An existing project in meta.json is never overwritten by a seed.
func TestApplyEntrySeedKeepsExistingProject(t *testing.T) {
	m := &SessionMeta{Group: "dev", ProjectID: "kept"}
	applyEntrySeed(m, l2EntrySeed{Group: "other", ProjectID: "new"})
	if m.ProjectID != "kept" || m.Group != "dev" {
		t.Fatalf("meta = %+v", m)
	}
}
