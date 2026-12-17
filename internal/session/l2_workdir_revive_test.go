package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActivateRevivesMissingWorkDir(t *testing.T) {
	dir := t.TempDir()
	wt := filepath.Join(t.TempDir(), "worktree")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	store := NewL2SessionStore(&Builder{WorkDir: dir}, dir, nil)
	if _, err := store.Create(context.Background(), "s1", "dev", "proj", wt); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}

	errBuilt := errors.New("built")
	var builtIn string
	store.buildL2 = func(_ context.Context, _, _, workDir string) (*Session, error) {
		builtIn = workDir
		return nil, errBuilt
	}
	var revived []string
	store.SetWorkDirReviver(func(_ context.Context, id string) error {
		revived = append(revived, id)
		return os.MkdirAll(wt, 0o755)
	})

	if _, err := store.Activate(context.Background(), "s1"); !errors.Is(err, errBuilt) {
		t.Fatalf("Activate err = %v, want the builder to run", err)
	}
	if len(revived) != 1 || revived[0] != "s1" {
		t.Fatalf("revived = %v", revived)
	}
	if want, _ := filepath.EvalSymlinks(wt); builtIn != wt && builtIn != want {
		t.Fatalf("built in %q, want %q", builtIn, wt)
	}
}

func TestActivateReportsFailedRevival(t *testing.T) {
	dir := t.TempDir()
	wt := filepath.Join(t.TempDir(), "worktree")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	store := NewL2SessionStore(&Builder{WorkDir: dir}, dir, nil)
	if _, err := store.Create(context.Background(), "s2", "dev", "proj", wt); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	store.buildL2 = func(context.Context, string, string, string) (*Session, error) {
		t.Fatal("builder must not run without a working directory")
		return nil, nil
	}
	store.SetWorkDirReviver(func(context.Context, string) error { return errors.New("branch gone") })

	_, err := store.Activate(context.Background(), "s2")
	if err == nil || !strings.Contains(err.Error(), "branch gone") || strings.Contains(err.Error(), "not found") {
		t.Fatalf("Activate err = %v", err)
	}
}
