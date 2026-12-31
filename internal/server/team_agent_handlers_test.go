package server

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
)

func TestTeamAgentRebuildWarningLogsToApp(t *testing.T) {
	dir := t.TempDir()
	log, err := logger.System(dir, logger.WithConsole(false))
	if err != nil {
		t.Fatal(err)
	}
	m := Mux{log: log, rebuildPrompt: func() error { return errors.New("session busy") }}
	m.maybeRebuildPrompt(httptest.NewRecorder())
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	files, err := filepath.Glob(filepath.Join(dir, "logs", "system", "app-*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected one app log, got %v, err=%v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var entry map[string]any
	if err := json.Unmarshal(data, &entry); err != nil {
		t.Fatal(err)
	}
	if entry["category"] != "app" || entry["msg"] != "failed to rebuild system prompt after team/agent change" || entry["err"] != "session busy" {
		t.Fatalf("unexpected warning: %v", entry)
	}
}
