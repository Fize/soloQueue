// Package harnesstest provides scripted stand-ins for the harness CLIs, so
// tests exercise the real process and protocol handling without an account.
package harnesstest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
)

// Fake is a built fake CLI and the directory it keeps its sessions in.
type Fake struct {
	Path  string
	State string
}

// IDs are the harnesses with a fake CLI.
var IDs = []string{harness.Claude, harness.Codex, harness.Pi, harness.OpenCode, harness.Agy, harness.CodeBuddy}

// New builds the fake CLI of a harness. Its behaviour is chosen by keywords in
// the prompt; see fakecli/main.go. It keeps its state beside the executable.
func New(t testing.TB, id string) *Fake {
	t.Helper()
	dir := t.TempDir()
	f := &Fake{Path: filepath.Join(dir, id), State: filepath.Join(dir, "state")}
	if runtime.GOOS == "windows" {
		f.Path += ".exe"
	}
	if err := os.MkdirAll(f.State, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "build", "-o", f.Path, "github.com/xiaobaitu/soloqueue/internal/harness/harnesstest/fakecli").CombinedOutput()
	if err != nil {
		t.Fatalf("build fake %s: %v\n%s", id, err, out)
	}
	t.Cleanup(f.KillLeftovers)
	return f
}

// Pretend makes the CLI "old" (it lacks the needed mode) or "loggedout".
func (f *Fake) Pretend(t testing.TB, what string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.State, what), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// Starts returns, oldest first, what every opened session was given: the
// arguments, and for Codex the thread parameters.
func (f *Fake) Starts() []string {
	data, _ := os.ReadFile(filepath.Join(f.State, "starts.log"))
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
}

// ChildPID waits for the command a hanging prompt started.
func (f *Fake) ChildPID(t testing.TB) int {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		data, err := os.ReadFile(filepath.Join(f.State, "child.pid"))
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && convErr == nil {
			return pid
		}
	}
	t.Fatal("the fake CLI started no command")
	return 0
}

// Forget deletes every stored session, as if the CLI had lost them.
func (f *Fake) Forget(t testing.TB) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(f.State, "*.session"))
	for _, file := range files {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
}

// WaitGone fails the test when pid is still running after a while.
func WaitGone(t testing.TB, pid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for Running(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// KillLeftovers ends the command of a failed test.
func (f *Fake) KillLeftovers() {
	data, _ := os.ReadFile(filepath.Join(f.State, "child.pid"))
	if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && Running(pid) {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill()
		}
	}
}
