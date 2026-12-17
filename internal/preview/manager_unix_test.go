//go:build !windows

package preview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestHelperServer is not a test: managed-process tests run the test binary
// itself as the dev server, so they need no external tools.
func TestHelperServer(t *testing.T) {
	if os.Getenv("PREVIEW_HELPER") != "serve" {
		t.Skip("helper process")
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("PORT"))
	if err != nil {
		fmt.Println("listen:", err)
		os.Exit(2)
	}
	fmt.Println("helper listening on", l.Addr())
	_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "helper "+os.Getenv("PORT"))
	}))
	os.Exit(0)
}

func helperCommand(t *testing.T) string {
	t.Helper()
	t.Setenv("PREVIEW_HELPER", "serve")
	return fmt.Sprintf("exec %q -test.run='^TestHelperServer$'", os.Args[0])
}

func managedManager(t *testing.T, timeout time.Duration) (*Manager, *atomic.Int32) {
	t.Helper()
	changes := new(atomic.Int32)
	m, err := NewManager(context.Background(), Options{
		LogDir: t.TempDir(), ReadyTimeout: timeout,
		OnChange: func() { changes.Add(1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Shutdown)
	return m, changes
}

func TestStartServesAndStops(t *testing.T) {
	m, changes := managedManager(t, 20*time.Second)
	dir := t.TempDir()
	p, err := m.Start(context.Background(), StartRequest{Command: helperCommand(t), WorkDir: dir, OwnerID: "sess-1"})
	if err != nil {
		logs, _ := m.Logs(p.ID, 0)
		t.Fatalf("start: %v\n%s", err, logs)
	}
	if p.Status != StatusRunning || p.Port == 0 || p.OwnerID != "sess-1" || p.Name != filepath.Base(dir) {
		t.Fatalf("started %+v", p)
	}

	rec := httptest.NewRecorder()
	m.ServePreview(rec, httptest.NewRequest(http.MethodGet, "/", nil), p.ID)
	if want := fmt.Sprintf("helper %d", p.Port); rec.Body.String() != want {
		t.Fatalf("body = %q, want %q ($PORT exported)", rec.Body.String(), want)
	}
	logs, err := m.Logs(p.ID, 0)
	if err != nil || !strings.Contains(logs, "helper listening") {
		t.Fatalf("logs = %q, %v", logs, err)
	}

	if err := m.Stop(context.Background(), p.ID); err != nil {
		t.Fatal(err)
	}
	if dialable(p.Port) {
		t.Fatal("port still accepting after Stop")
	}
	if changes.Load() < 3 { // started, running, stopped
		t.Fatalf("OnChange called %d times", changes.Load())
	}
	if _, ok := m.Get(p.ID); ok {
		t.Fatal("stopped preview still listed")
	}
}

func TestStartReportsEarlyExit(t *testing.T) {
	m, _ := managedManager(t, 20*time.Second)
	p, err := m.Start(context.Background(), StartRequest{Command: "echo boom; exit 3", WorkDir: t.TempDir()})
	if !errors.Is(err, ErrExited) {
		t.Fatalf("err = %v", err)
	}
	got, ok := m.Get(p.ID)
	if !ok || got.Status != StatusExited || got.ExitCode == nil || *got.ExitCode != 3 {
		t.Fatalf("preview = %+v", got)
	}
	logs, _ := m.Logs(p.ID, 0)
	if !strings.Contains(logs, "boom") {
		t.Fatalf("logs = %q", logs)
	}
	rec := httptest.NewRecorder()
	m.ServePreview(rec, httptest.NewRequest(http.MethodGet, "/", nil), p.ID)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("exited preview served %d", rec.Code)
	}
}

func TestStartTimeoutKeepsStarting(t *testing.T) {
	m, _ := managedManager(t, 200*time.Millisecond)
	p, err := m.Start(context.Background(), StartRequest{Command: "sleep 30", WorkDir: t.TempDir()})
	if err != nil || p.Status != StatusStarting {
		t.Fatalf("start = %+v, %v", p, err)
	}
	rec := httptest.NewRecorder()
	m.ServePreview(rec, httptest.NewRequest(http.MethodGet, "/", nil), p.ID)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("starting preview served %d", rec.Code)
	}
	done := make(chan struct{})
	go func() { _ = m.Stop(context.Background(), p.ID); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not end the process")
	}
}

func TestStopUnderAndShutdown(t *testing.T) {
	m, _ := managedManager(t, 20*time.Second)
	root := t.TempDir()
	inside := filepath.Join(root, "wt", "app")
	outside := filepath.Join(root, "wt-other")
	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := helperCommand(t)
	a, err := m.Start(context.Background(), StartRequest{Command: cmd, WorkDir: inside})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Start(context.Background(), StartRequest{Command: cmd, WorkDir: outside})
	if err != nil {
		t.Fatal(err)
	}
	manual, err := m.Register(context.Background(), "manual", 1)
	if err != nil {
		t.Fatal(err)
	}

	m.StopUnder(filepath.Join(root, "wt"))
	if _, ok := m.Get(a.ID); ok || dialable(a.Port) {
		t.Fatal("preview inside the removed directory survived")
	}
	if _, ok := m.Get(b.ID); !ok {
		t.Fatal("sibling directory preview was stopped")
	}

	m.Shutdown()
	if dialable(b.Port) {
		t.Fatal("Shutdown left a process running")
	}
	if _, ok := m.Get(manual.ID); !ok {
		t.Fatal("Shutdown dropped a manual mapping")
	}
	if _, err := m.Start(context.Background(), StartRequest{Command: cmd, WorkDir: outside}); !errors.Is(err, ErrClosed) {
		t.Fatalf("start after shutdown = %v", err)
	}
}

func TestStartValidates(t *testing.T) {
	m, _ := managedManager(t, time.Second)
	for _, req := range []StartRequest{
		{Command: "", WorkDir: t.TempDir()},
		{Command: "true", WorkDir: "relative"},
		{Command: "true", WorkDir: filepath.Join(t.TempDir(), "missing")},
		{Command: "true", WorkDir: t.TempDir(), Port: 70000},
	} {
		if _, err := m.Start(context.Background(), req); !errors.Is(err, ErrInvalid) {
			t.Errorf("Start(%+v) = %v, want ErrInvalid", req, err)
		}
	}
}
