package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
	"github.com/xiaobaitu/soloqueue/internal/preview"
)

type fakePreviews struct {
	started  []preview.StartRequest
	stopped  []string
	startErr error
	status   preview.Status
	items    map[string]preview.Preview
}

func (f *fakePreviews) Start(_ context.Context, req preview.StartRequest) (preview.Preview, error) {
	f.started = append(f.started, req)
	if f.startErr != nil && errors.Is(f.startErr, preview.ErrInvalid) {
		return preview.Preview{}, f.startErr
	}
	p := preview.Preview{ID: "abcd2345", Name: req.Name, Port: 41234, Status: f.status, OwnerID: req.OwnerID, WorkDir: req.WorkDir}
	f.items[p.ID] = p
	return p, f.startErr
}
func (f *fakePreviews) Stop(_ context.Context, id string) error {
	if _, ok := f.items[id]; !ok {
		return preview.ErrNotFound
	}
	delete(f.items, id)
	f.stopped = append(f.stopped, id)
	return nil
}
func (f *fakePreviews) List() []preview.Preview {
	var out []preview.Preview
	for _, p := range f.items {
		out = append(out, p)
	}
	return out
}
func (f *fakePreviews) Get(id string) (preview.Preview, bool) { p, ok := f.items[id]; return p, ok }
func (f *fakePreviews) Logs(string, int) (string, error)      { return "compiling...", nil }

func newPreviewToolForTest(f *fakePreviews, workDir string) *previewTool {
	return newPreviewTool(Config{Previews: f, WorkDir: workDir, PreviewConsolePort: 57647})
}

func TestPreviewToolStart(t *testing.T) {
	f := &fakePreviews{status: preview.StatusRunning, items: map[string]preview.Preview{}}
	wd := t.TempDir()
	tool := newPreviewToolForTest(f, wd)
	ctx := telemetryctx.WithMetadata(context.Background(), telemetryctx.Metadata{SessionID: "l2-abc"})

	out, err := tool.Execute(ctx, `{"action":"start","command":"pnpm dev --port $PORT","working_directory":"web","name":"site"}`)
	if err != nil {
		t.Fatal(err)
	}
	req := f.started[0]
	if req.WorkDir != filepath.Join(wd, "web") || req.OwnerID != "l2-abc" || req.Name != "site" {
		t.Fatalf("start request = %+v", req)
	}
	var got struct {
		Preview previewView
		LogTail string `json:"log_tail"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Preview.HostLabel != "p-abcd2345" || got.Preview.LocalURL != "http://p-abcd2345.localhost:57647/" ||
		!got.Preview.Mine || got.LogTail != "" {
		t.Fatalf("result = %s", out)
	}

	// Without a working directory the session directory is used.
	if _, err := tool.Execute(ctx, `{"action":"start","command":"x"}`); err != nil {
		t.Fatal(err)
	}
	if f.started[1].WorkDir != wd {
		t.Fatalf("default work dir = %q", f.started[1].WorkDir)
	}
}

func TestPreviewToolStartFailureCarriesLog(t *testing.T) {
	f := &fakePreviews{status: preview.StatusExited, startErr: preview.ErrExited, items: map[string]preview.Preview{}}
	out, err := newPreviewToolForTest(f, t.TempDir()).Execute(context.Background(), `{"action":"start","command":"x"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"log_tail":"compiling..."`) || !strings.Contains(out, `"error"`) {
		t.Fatalf("result = %s", out)
	}

	f.startErr = preview.ErrInvalid
	if _, err := newPreviewToolForTest(f, t.TempDir()).Execute(context.Background(), `{"action":"start"}`); !errors.Is(err, ErrInvalidArgs) {
		t.Fatalf("invalid start err = %v", err)
	}
}

func TestPreviewToolRefusesCronRuns(t *testing.T) {
	f := &fakePreviews{items: map[string]preview.Preview{}}
	ctx := iface.ContextWithCronExecution(context.Background())
	if _, err := newPreviewToolForTest(f, t.TempDir()).Execute(ctx, `{"action":"start","command":"x"}`); err == nil {
		t.Fatal("cron run started a preview")
	}
	if len(f.started) != 0 {
		t.Fatal("service was called")
	}
}

func TestPreviewToolStopListLogs(t *testing.T) {
	f := &fakePreviews{items: map[string]preview.Preview{"abcd2345": {ID: "abcd2345", Name: "site", Status: preview.StatusRunning, OwnerID: "other"}}}
	tool := newPreviewToolForTest(f, t.TempDir())
	ctx := context.Background()

	out, err := tool.Execute(ctx, `{"action":"list"}`)
	if err != nil || !strings.Contains(out, `"host_label":"p-abcd2345"`) || strings.Contains(out, "started_by_this_session") {
		t.Fatalf("list = %s, %v", out, err)
	}
	out, err = tool.Execute(ctx, `{"action":"logs","id":"p-abcd2345"}`)
	if err != nil || !strings.Contains(out, "compiling...") {
		t.Fatalf("logs = %s, %v", out, err)
	}
	if _, err := tool.Execute(ctx, `{"action":"stop","id":"P-ABCD2345"}`); err != nil {
		t.Fatal(err)
	}
	if len(f.stopped) != 1 || f.stopped[0] != "abcd2345" {
		t.Fatalf("stopped = %v", f.stopped)
	}
	if _, err := tool.Execute(ctx, `{"action":"stop","id":"abcd2345"}`); !errors.Is(err, preview.ErrNotFound) {
		t.Fatalf("second stop = %v", err)
	}
	for _, raw := range []string{`{"action":"stop"}`, `{"action":"logs"}`, `{"action":"nope"}`, `not json`} {
		if _, err := tool.Execute(ctx, raw); !errors.Is(err, ErrInvalidArgs) && !errors.Is(err, preview.ErrNotFound) {
			t.Errorf("%s: err = %v", raw, err)
		}
	}
}

func TestBuildBaseRegistersPreviewOnlyWithService(t *testing.T) {
	has := func(ts []Tool) bool {
		for _, t := range ts {
			if t.Name() == "Preview" {
				return true
			}
		}
		return false
	}
	if has(BuildBase(Config{})) {
		t.Fatal("Preview registered without a service")
	}
	if !has(BuildBase(Config{Previews: &fakePreviews{}})) {
		t.Fatal("Preview not registered with a service")
	}
}
