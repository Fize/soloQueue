package runtime

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/config"
	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/preview"
)

func TestSettingsChangeKeepsThePreviewTool(t *testing.T) {
	dir := t.TempDir()
	shared, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	log, err := logger.System(dir, logger.WithConsole(false), logger.WithFile(false))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	previews, err := preview.NewManager(context.Background(), preview.Options{LogDir: dir, Store: preview.NewSQLStore(shared), Logger: log.Slog()})
	if err != nil {
		t.Fatal(err)
	}
	defer previews.Shutdown()

	stack := &Stack{SharedDB: shared, Log: log, MemoryEngine: engine.New(shared.DB, &shared.WMu, nil, nil, log), workDir: dir}
	stack.ToolsCfg.Previews = previews
	stack.ToolsCfg.PreviewConsolePort = 8765
	settings := config.DefaultSettings()
	settings.Embedding.Enabled = false
	if err := stack.OnSettingsChange(settings); err != nil {
		t.Fatal(err)
	}
	if got := stack.ReadToolsCfg(); got.Previews == nil || got.PreviewConsolePort != 8765 {
		t.Errorf("previews after a settings change = %v on port %d", got.Previews, got.PreviewConsolePort)
	}
}
