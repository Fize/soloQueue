package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/process"
)

const (
	// exitGrace is how long a harness may take to end its own commands after
	// it was asked to exit.
	exitGrace = 5 * time.Second
	// childSettle is the delay between a tool start and the look at the
	// process table: the command is spawned slightly after the event.
	childSettle = 250 * time.Millisecond
	stderrTail  = 8 << 10
)

// procID identifies a process beyond PID reuse.
type procID struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

type procInfo struct {
	procID
	ppid int
}

// procRecord is the on-disk note about one running harness, so the next
// SoloQueue process can end what a crash left behind.
type procRecord struct {
	Owner   procID   `json:"owner"`
	Members []procID `json:"members"` // the harness first, then its descendants
}

// Processes starts harness programs and remembers what they spawned.
type Processes struct {
	dir string // record directory; "" keeps no records
}

// NewProcesses returns a process launcher that keeps its records in dir and
// ends leftovers recorded by SoloQueue processes that no longer exist.
func NewProcesses(dir string) *Processes {
	p := &Processes{dir: dir}
	p.sweep()
	return p
}

// Dir is an existing directory outside every project.
func (p *Processes) Dir() string {
	if p.dir != "" && os.MkdirAll(p.dir, 0o700) == nil {
		return p.dir
	}
	return os.TempDir()
}

// File keeps data in a file a harness has to read at start, and returns its
// path. The same data always gives the same file.
func (p *Processes) File(ext string, data []byte) (string, error) {
	dir := p.Dir()
	sum := sha256.Sum256(data)
	path := filepath.Join(dir, "soloqueue-"+hex.EncodeToString(sum[:8])+ext)
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, data) {
		return path, nil
	}
	tmp, err := os.CreateTemp(dir, "soloqueue-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	return path, err
}

func (p *Processes) sweep() {
	if p.dir == "" {
		return
	}
	files, _ := filepath.Glob(filepath.Join(p.dir, "*.json"))
	if len(files) == 0 {
		return
	}
	table, err := listProcesses()
	if err != nil {
		return
	}
	for _, file := range files {
		var rec procRecord
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		if json.Unmarshal(data, &rec) != nil {
			_ = os.Remove(file)
			continue
		}
		if running(table, rec.Owner) {
			continue // another SoloQueue still runs it
		}
		if len(rec.Members) > 0 {
			terminate(rec.Members)
		}
		_ = os.Remove(file)
	}
}

// Process is one running harness program.
type Process struct {
	Stdin  io.WriteCloser
	Stdout io.Reader

	cmd    *exec.Cmd
	stderr *tailBuffer
	record string
	done   chan struct{} // closed once the program itself exited

	mu       sync.Mutex
	members  []procID
	stopping sync.Once
	stopped  chan struct{}
}

// Start launches path in its own process group.
func (p *Processes) Start(path string, args []string, workDir string, env []string) (*Process, error) {
	cmd, err := process.Command(context.Background(), path, args, workDir)
	if err != nil {
		return nil, err
	}
	cmd.Dir = workDir
	cmd.Env = env
	process.Configure(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// A plain pipe instead of StdoutPipe: Wait must not close it under a
	// reader that still has the final messages to read.
	stdout, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	tail := &tailBuffer{}
	cmd.Stdout, cmd.Stderr = stdoutW, tail
	// A background command may hold stderr open after the harness exited.
	cmd.WaitDelay = time.Second
	if err := process.Start(cmd); err != nil {
		_ = stdout.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	_ = stdoutW.Close()
	proc := &Process{Stdin: stdin, Stdout: stdout, cmd: cmd, stderr: tail, done: make(chan struct{}), stopped: make(chan struct{})}
	if p.dir != "" && os.MkdirAll(p.dir, 0o700) == nil {
		proc.record = filepath.Join(p.dir, strconv.Itoa(os.Getpid())+"-"+strconv.Itoa(cmd.Process.Pid)+".json")
	}
	proc.Track()
	go func() {
		_ = cmd.Wait()
		close(proc.done)
		// A leftover command holding the pipe must not keep the reader waiting.
		time.AfterFunc(2*time.Second, func() { _ = stdout.Close() })
	}()
	return proc, nil
}

// Done is closed when the program itself has exited.
func (p *Process) Done() <-chan struct{} { return p.done }

// Stderr returns the end of what the program wrote to stderr.
func (p *Process) Stderr() string { return p.stderr.String() }

// ExitState describes how the program ended.
func (p *Process) ExitState() string {
	select {
	case <-p.done:
	default:
		return "still running"
	}
	if p.cmd.ProcessState == nil {
		return "unknown"
	}
	return p.cmd.ProcessState.String()
}

// TrackSoon records descendants once a command that is just starting exists.
func (p *Process) TrackSoon() {
	time.AfterFunc(childSettle, p.Track)
}

// Track records the current descendants. It has to run while they are alive:
// once a parent exits, nothing links its children to the harness any more.
func (p *Process) Track() {
	table, err := listProcesses()
	if err != nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.stopped:
		return
	default:
	}
	known := make(map[int]bool, len(p.members)+1)
	kept := p.members[:0:0]
	if len(p.members) == 0 {
		if info, ok := table[p.cmd.Process.Pid]; ok {
			kept = append(kept, info.procID)
			known[info.PID] = true
		}
	}
	for _, m := range p.members {
		if running(table, m) {
			kept = append(kept, m)
			known[m.PID] = true
		}
	}
	for grew := true; grew; {
		grew = false
		for pid, info := range table {
			if !known[pid] && known[info.ppid] {
				known[pid] = true
				kept = append(kept, info.procID)
				grew = true
			}
		}
	}
	p.members = kept
	p.saveLocked(table)
}

func (p *Process) saveLocked(table map[int]procInfo) {
	if p.record == "" {
		return
	}
	owner, ok := table[os.Getpid()]
	if !ok {
		return
	}
	data, err := json.Marshal(procRecord{Owner: owner.procID, Members: p.members})
	if err != nil {
		return
	}
	tmp := p.record + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, p.record)
	}
}

// Stop ends the program and everything it started, and returns when that is
// done. The harness is asked first: a hard kill would orphan its commands,
// which run in process groups of their own.
func (p *Process) Stop() {
	p.stopping.Do(func() {
		p.Track()
		p.mu.Lock()
		members := append([]procID(nil), p.members...)
		p.mu.Unlock()
		_ = p.Stdin.Close()
		interruptProcess(p.cmd)
		select {
		case <-p.done:
		case <-time.After(exitGrace):
		}
		terminate(members)
		select {
		case <-p.done:
			if runtime.GOOS == "windows" {
				_ = process.Kill(p.cmd) // the job outlives the program
			}
		default:
			_ = process.Kill(p.cmd)
		}
		<-p.done
		process.Close(p.cmd)
		p.mu.Lock()
		close(p.stopped)
		if p.record != "" {
			_ = os.Remove(p.record)
		}
		p.mu.Unlock()
	})
	<-p.stopped
}

func running(table map[int]procInfo, id procID) bool {
	info, ok := table[id.PID]
	return ok && info.Start == id.Start
}

type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - stderrTail; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}

// Lookup resolves the executable of a harness: the configured path, or name on
// the service's PATH.
func Lookup(id, configured, name string) (string, error) {
	target := configured
	if target == "" {
		target = name
	}
	path, err := exec.LookPath(target)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return "", fmt.Errorf("%s at %s is not executable", DisplayName(id), target)
		}
		return "", &NotInstalledError{ID: id, Path: configured}
	}
	return path, nil
}

// Environ returns the service environment without the variables listed in drop.
func Environ(drop ...string) []string {
	out := make([]string, 0, len(os.Environ()))
next:
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		for _, d := range drop {
			if name == d {
				continue next
			}
		}
		out = append(out, kv)
	}
	return out
}
