package preview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/process"
	"github.com/xiaobaitu/soloqueue/internal/infra/shell"
)

// Source says who created a preview.
type Source string

const (
	// SourceSession previews run a command started by an agent session.
	SourceSession Source = "session"
	// SourceManual previews map a port the user registered by hand.
	SourceManual Source = "manual"
)

// Status of a preview.
type Status string

const (
	StatusStarting Status = "starting" // process started, port not accepting yet
	StatusRunning  Status = "running"  // port accepting (or a manual mapping)
	StatusExited   Status = "exited"   // the managed process ended on its own
)

// Errors returned by Manager.
var (
	ErrNotFound     = errors.New("preview: not found")
	ErrInvalid      = errors.New("preview: invalid request")
	ErrExited       = errors.New("preview: process exited before its port accepted connections")
	ErrClosed       = errors.New("preview: manager is shut down")
	ErrPortInUse    = errors.New("preview: port is already used by another preview")
	ErrPortReserved = errors.New("preview: port is reserved for SoloQueue itself")
	ErrUnavailable  = errors.New("preview: manager unavailable")
)

// Preview is the public view of one preview.
type Preview struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Source    Source    `json:"source"`
	OwnerID   string    `json:"owner_id,omitempty"`
	WorkDir   string    `json:"work_dir,omitempty"`
	Command   string    `json:"command,omitempty"`
	Port      int       `json:"port"`
	Status    Status    `json:"status"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// Manual is the persisted form of a manually registered preview.
type Manual struct {
	ID        string
	Name      string
	Port      int
	CreatedAt time.Time
}

// Store persists manual previews. Managed previews live only in memory: their
// processes end with SoloQueue.
type Store interface {
	ListManual(ctx context.Context) ([]Manual, error)
	SaveManual(ctx context.Context, m Manual) error
	DeleteManual(ctx context.Context, id string) error
}

// Options configure a Manager.
type Options struct {
	// LogDir receives <id>.log for each managed process.
	LogDir string
	// Store persists manual previews; nil keeps them in memory only.
	Store Store
	// ReadyTimeout bounds how long Start waits for the port (default 60s).
	// A slower server keeps starting in the background.
	ReadyTimeout time.Duration
	// ReservedPorts cannot be previewed: SoloQueue's own port would expose the
	// console on a preview origin, where its writes are rejected.
	ReservedPorts []int
	// OnChange is called after any preview is added, removed or changes state.
	OnChange func()
	Logger   *slog.Logger
}

// StartRequest starts a managed dev server.
type StartRequest struct {
	Name    string
	Command string
	WorkDir string
	// Port is the port the command listens on. Zero allocates a free port;
	// either way it is exported to the command as $PORT.
	Port    int
	OwnerID string
}

type entry struct {
	Preview
	cmd     *exec.Cmd
	done    chan struct{} // closed when the process has been waited for
	stopped bool
	proxy   *httputil.ReverseProxy
}

// Manager owns the id → port table and the managed processes.
type Manager struct {
	opts     Options
	mu       sync.Mutex
	entries  map[string]*entry
	closed   bool
	onChange func()
}

// NewManager loads persisted manual previews and returns a Manager.
func NewManager(ctx context.Context, opts Options) (*Manager, error) {
	if opts.ReadyTimeout <= 0 {
		opts.ReadyTimeout = 60 * time.Second
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	m := &Manager{opts: opts, entries: map[string]*entry{}, onChange: opts.OnChange}
	if opts.Store != nil {
		manual, err := opts.Store.ListManual(ctx)
		if err != nil {
			return nil, fmt.Errorf("load manual previews: %w", err)
		}
		for _, mp := range manual {
			e := &entry{Preview: Preview{
				ID: mp.ID, Name: mp.Name, Source: SourceManual,
				Port: mp.Port, Status: StatusRunning, StartedAt: mp.CreatedAt,
			}}
			e.proxy = newProxy(e.Port)
			m.entries[e.ID] = e
		}
	}
	return m, nil
}

// List returns every preview, newest first.
func (m *Manager) List() []Preview {
	m.mu.Lock()
	out := make([]Preview, 0, len(m.entries))
	for _, e := range m.entries {
		out = append(out, e.Preview)
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// Get returns one preview.
func (m *Manager) Get(id string) (Preview, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return Preview{}, false
	}
	return e.Preview, true
}

// Register maps an already running local port.
func (m *Manager) Register(ctx context.Context, name string, port int) (Preview, error) {
	if port < 1 || port > 65535 {
		return Preview{}, fmt.Errorf("%w: port must be 1-65535", ErrInvalid)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = "port " + strconv.Itoa(port)
	}
	e := &entry{Preview: Preview{
		Name: name, Source: SourceManual, Port: port,
		Status: StatusRunning, StartedAt: time.Now().UTC(),
	}}
	e.proxy = newProxy(port)
	if err := m.add(e); err != nil {
		return Preview{}, err
	}
	if m.opts.Store != nil {
		if err := m.opts.Store.SaveManual(ctx, Manual{ID: e.ID, Name: e.Name, Port: e.Port, CreatedAt: e.StartedAt}); err != nil {
			m.remove(e.ID)
			return Preview{}, fmt.Errorf("save manual preview: %w", err)
		}
	}
	m.changed()
	return e.Preview, nil
}

// Start launches req.Command and waits until its port accepts connections,
// the process exits, ctx ends or ReadyTimeout passes. On timeout the preview
// is returned with StatusStarting and keeps being probed in the background.
func (m *Manager) Start(ctx context.Context, req StartRequest) (Preview, error) {
	req.Command = strings.TrimSpace(req.Command)
	if req.Command == "" {
		return Preview{}, fmt.Errorf("%w: command is required", ErrInvalid)
	}
	if req.WorkDir == "" || !filepath.IsAbs(req.WorkDir) {
		return Preview{}, fmt.Errorf("%w: working directory must be absolute", ErrInvalid)
	}
	if st, err := os.Stat(req.WorkDir); err != nil || !st.IsDir() {
		return Preview{}, fmt.Errorf("%w: working directory %s does not exist", ErrInvalid, req.WorkDir)
	}
	port := req.Port
	if port == 0 {
		p, err := freePort()
		if err != nil {
			return Preview{}, fmt.Errorf("allocate port: %w", err)
		}
		port = p
	} else if port < 1 || port > 65535 {
		return Preview{}, fmt.Errorf("%w: port must be 1-65535", ErrInvalid)
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(req.WorkDir)
	}

	e := &entry{
		Preview: Preview{
			Name: name, Source: SourceSession, OwnerID: req.OwnerID,
			WorkDir: filepath.Clean(req.WorkDir), Command: req.Command, Port: port,
			Status: StatusStarting, StartedAt: time.Now().UTC(),
		},
		done: make(chan struct{}),
	}
	e.proxy = newProxy(port)
	if err := m.add(e); err != nil {
		return Preview{}, err
	}

	if err := m.launch(e); err != nil {
		m.remove(e.ID)
		return Preview{}, err
	}
	m.changed()

	ready := make(chan bool, 1)
	go m.probe(e, ready)

	timer := time.NewTimer(m.opts.ReadyTimeout)
	defer timer.Stop()
	select {
	case ok := <-ready:
		if !ok {
			return m.snapshot(e), fmt.Errorf("%w; see the log", ErrExited)
		}
	case <-timer.C:
	case <-ctx.Done():
	}
	return m.snapshot(e), nil
}

func (m *Manager) launch(e *entry) error {
	if err := os.MkdirAll(m.opts.LogDir, 0o755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}
	logFile, err := os.OpenFile(m.logPath(e.ID), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	// The process outlives the request that started it: no request context.
	cmd := shell.CommandContext(context.Background(), e.Command)
	cmd.Dir = e.WorkDir
	cmd.Env = append(os.Environ(), "PORT="+strconv.Itoa(e.Port))
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	process.Configure(cmd)
	fmt.Fprintf(logFile, "--- %s start (port %d): %s\n", time.Now().Format(time.RFC3339), e.Port, e.Command)
	if err := process.Start(cmd); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start command: %w", err)
	}
	e.cmd = cmd
	go func() {
		err := cmd.Wait()
		process.Close(cmd)
		code := exitCode(cmd, err)
		fmt.Fprintf(logFile, "--- %s exit %d\n", time.Now().Format(time.RFC3339), code)
		_ = logFile.Close()
		m.mu.Lock()
		if !e.stopped {
			// The shell may hand the port to a child that outlives it
			// (`npm run dev` and friends): keep serving while it listens.
			if !dialable(e.Port) {
				e.Status = StatusExited
				e.ExitCode = &code
			}
		}
		m.mu.Unlock()
		close(e.done)
		m.changed()
	}()
	return nil
}

// probe waits for the port, reporting the first outcome on ready.
func (m *Manager) probe(e *entry, ready chan<- bool) {
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		if dialable(e.Port) {
			m.mu.Lock()
			if e.Status == StatusStarting {
				e.Status = StatusRunning
			}
			m.mu.Unlock()
			m.changed()
			ready <- true
			return
		}
		select {
		case <-e.done:
			m.mu.Lock()
			running := e.Status == StatusRunning
			m.mu.Unlock()
			ready <- running
			return
		case <-tick.C:
		}
	}
}

// Stop ends a preview: managed processes are killed with their whole process
// group, manual mappings are forgotten.
func (m *Manager) Stop(ctx context.Context, id string) error {
	m.mu.Lock()
	e, ok := m.entries[id]
	if ok {
		e.stopped = true
		delete(m.entries, id)
	}
	m.mu.Unlock()
	if !ok {
		return ErrNotFound
	}
	m.kill(e)
	if e.Source == SourceManual && m.opts.Store != nil {
		if err := m.opts.Store.DeleteManual(ctx, id); err != nil {
			m.changed()
			return fmt.Errorf("delete manual preview: %w", err)
		}
	}
	m.changed()
	return nil
}

// StopUnder stops managed previews whose working directory is dir or inside
// it. Used when a directory (an errand worktree) is removed.
func (m *Manager) StopUnder(dir string) {
	if dir == "" {
		return
	}
	dir = filepath.Clean(dir)
	m.mu.Lock()
	var ids []string
	for id, e := range m.entries {
		if e.Source == SourceSession && within(e.WorkDir, dir) {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Stop(context.Background(), id)
	}
}

// Shutdown kills every managed process. Manual mappings stay persisted.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	var managed []*entry
	for _, e := range m.entries {
		if e.cmd != nil {
			e.stopped = true
			managed = append(managed, e)
		}
	}
	m.mu.Unlock()
	for _, e := range managed {
		m.kill(e)
	}
}

// Logs returns up to tailBytes from the end of a managed preview's log.
func (m *Manager) Logs(id string, tailBytes int) (string, error) {
	m.mu.Lock()
	e, ok := m.entries[id]
	m.mu.Unlock()
	if !ok {
		return "", ErrNotFound
	}
	if e.Source != SourceSession {
		return "", nil
	}
	return tailFile(m.logPath(id), tailBytes)
}

func (m *Manager) kill(e *entry) {
	if e.cmd == nil {
		return
	}
	// The group may outlive the shell, so kill even after the shell exited.
	if err := process.Kill(e.cmd); err != nil {
		m.opts.Logger.Warn("preview: kill process group", "id", e.ID, "err", err)
	}
	select {
	case <-e.done:
	case <-time.After(5 * time.Second):
		m.opts.Logger.Warn("preview: process did not exit after kill", "id", e.ID)
	}
}

func (m *Manager) add(e *entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrClosed
	}
	for _, p := range m.opts.ReservedPorts {
		if p == e.Port {
			return fmt.Errorf("%w: %d", ErrPortReserved, e.Port)
		}
	}
	for _, other := range m.entries {
		if other.Port == e.Port && other.Status != StatusExited {
			return fmt.Errorf("%w: %d (p-%s)", ErrPortInUse, e.Port, other.ID)
		}
	}
	for {
		e.ID = newID()
		if _, dup := m.entries[e.ID]; !dup {
			break
		}
	}
	m.entries[e.ID] = e
	return nil
}

func (m *Manager) remove(id string) {
	m.mu.Lock()
	delete(m.entries, id)
	m.mu.Unlock()
}

func (m *Manager) snapshot(e *entry) Preview {
	m.mu.Lock()
	defer m.mu.Unlock()
	return e.Preview
}

func (m *Manager) lookup(id string) (*entry, Status, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[id]
	if !ok {
		return nil, "", false
	}
	return e, e.Status, true
}

// SetOnChange replaces the change callback (for wiring built after the Manager).
func (m *Manager) SetOnChange(fn func()) {
	m.mu.Lock()
	m.onChange = fn
	m.mu.Unlock()
}

func (m *Manager) changed() {
	m.mu.Lock()
	fn := m.onChange
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (m *Manager) logPath(id string) string { return filepath.Join(m.opts.LogDir, id+".log") }

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// dialable reports whether something accepts connections on localhost:port,
// over IPv4 or IPv6 (Vite on macOS listens on ::1 only).
func dialable(port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("localhost", strconv.Itoa(port)), 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func within(path, dir string) bool {
	if path == dir {
		return true
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

func tailFile(path string, n int) (string, error) {
	if n <= 0 {
		n = 8 << 10
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := st.Size() - int64(n)
	if off < 0 {
		off = 0
	}
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return string(buf), nil
}
