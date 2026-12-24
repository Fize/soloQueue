package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	workdirutil "github.com/xiaobaitu/soloqueue/internal/infra/workdir"
	"github.com/xiaobaitu/soloqueue/internal/memory/timeline"
	"github.com/xiaobaitu/soloqueue/internal/transcript"
)

// ErrL2SessionNotFound reports a session id the store cannot resolve in memory
// or on disk. Callers map it to their own not-found response.
var ErrL2SessionNotFound = errors.New("L2 session not found")

type l2LifecycleState uint8

const (
	l2StateInactive l2LifecycleState = iota
	l2StateActivating
	l2StateActive
	l2StateDeleting
)

// L2SessionEntry holds a single L2 session with its metadata.
type L2SessionEntry struct {
	TargetID  string    `json:"id"`         // UUID
	Name      string    `json:"name"`       // auto-generated from first exchange
	Group     string    `json:"group"`      // leader template group
	ProjectID string    `json:"project_id"` // optional project ID
	WorkDir   string    `json:"work_dir"`   // working directory for agent (defaults to global)
	Session   *Session  `json:"-"`          // the backing Session (nil if not yet activated)
	CreatedAt time.Time `json:"created_at"` // creation timestamp
	// ActivityAt is the in-memory moment of the last accepted user input. It
	// covers the window before the first timeline write of a turn lands on
	// disk, and is intentionally never persisted: after a restart the timeline
	// file mtime is the authoritative activity timestamp.
	ActivityAt time.Time `json:"-"`
	GitBaseRef string    `json:"-"`               // git HEAD at session start (empty = non-git or not captured)
	Plans      []string  `json:"plans,omitempty"` // list of modified plan files

	// Lifecycle state for single-flight activation and destruction coordination
	state          l2LifecycleState
	activationDone chan struct{}
	activationErr  error
	activationStop context.CancelFunc
}

// L2SessionInfo is the public metadata returned by List().
type L2SessionInfo struct {
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	Group           string       `json:"group"`
	ProjectID       string       `json:"project_id,omitempty"`
	WorkDir         string       `json:"work_dir,omitempty"`
	AgentInstanceID string       `json:"agent_instance_id,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
	LastActiveAt    time.Time    `json:"last_active_at"` // last conversation activity
	CtxwinUsed      int          `json:"ctxwin_used"`
	CtxwinLimit     int          `json:"ctxwin_limit"`
	Usage           SessionUsage `json:"usage"`
	Plans           []string     `json:"plans,omitempty"`
}

// L2SessionStore manages multiple L2 sessions keyed by UUID.
//
// Sessions are explicitly created by the user. Each session has independent
// timeline, context window, and agent. Sessions persist across restarts via
// timeline replay.
type L2SessionStore struct {
	mu                  sync.RWMutex
	sessions            map[string]*L2SessionEntry                                // key: UUID
	channelSenders      map[string]map[string]func(context.Context, string) error // group -> channel type -> sender
	channelMediaSenders map[string]map[string]func(context.Context, []channel.OutboundMedia) error

	builder     *Builder
	buildL2     func(context.Context, string, string, string) (*Session, error)
	logger      *logger.Logger
	metaStore   ChannelMetadataStore
	workDir     string
	transcripts *transcript.Registry
	// reviveWorkDir recreates a session's missing working directory (an
	// errand worktree removed after merge). Nil leaves the error as is.
	reviveWorkDir func(ctx context.Context, id string) error
}

// SetWorkDirReviver installs the hook Activate calls when a session's working
// directory no longer exists. It is set once at startup.
func (s *L2SessionStore) SetWorkDirReviver(fn func(ctx context.Context, id string) error) {
	s.mu.Lock()
	s.reviveWorkDir = fn
	s.mu.Unlock()
}

// NewL2SessionStore creates a new L2SessionStore.
func NewL2SessionStore(builder *Builder, workDir string, log *logger.Logger) *L2SessionStore {
	store := &L2SessionStore{
		sessions:            make(map[string]*L2SessionEntry),
		channelSenders:      make(map[string]map[string]func(context.Context, string) error),
		channelMediaSenders: make(map[string]map[string]func(context.Context, []channel.OutboundMedia) error),
		builder:             builder,
		logger:              log,
		workDir:             workDir,
	}
	if builder != nil {
		store.buildL2 = builder.BuildL2
	}
	return store
}

func (s *L2SessionStore) SetChannelMediaSenderForGroup(group, channelType string, fn func(context.Context, []channel.OutboundMedia) error) {
	if group == "" || channelType == "" || fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.channelMediaSenders[group] == nil {
		s.channelMediaSenders[group] = make(map[string]func(context.Context, []channel.OutboundMedia) error)
	}
	s.channelMediaSenders[group][channelType] = fn
}

// SetChannelSenderForGroup registers a sender from an L2 channel bridge. Cron
// sessions are short-lived, so they copy this sender when they are built.
func (s *L2SessionStore) SetChannelSenderForGroup(group, channelType string, fn func(context.Context, string) error) {
	if group == "" || channelType == "" || fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.channelSenders[group] == nil {
		s.channelSenders[group] = make(map[string]func(context.Context, string) error)
	}
	s.channelSenders[group][channelType] = fn
}

// SetChannelMetadataStore configures the DB store for channel metadata.
// SetTranscriptRegistry selects the registry that carries the live transcript
// of every L2 session. It applies to active sessions and to sessions activated
// later.
func (s *L2SessionStore) SetTranscriptRegistry(r *transcript.Registry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transcripts = r
	for _, entry := range s.sessions {
		if entry.Session != nil {
			entry.Session.SetTranscriptRegistry(r)
		}
	}
}

func (s *L2SessionStore) SetChannelMetadataStore(store ChannelMetadataStore) {
	s.metaStore = store
}

// SetChannelSenderDataForGroup saves the sender closure and persists its metadata to the DB if a store is configured.
func (s *L2SessionStore) SetChannelSenderDataForGroup(group, channelType string, metadata []byte, fn func(context.Context, string) error) {
	s.SetChannelSenderForGroup(group, channelType, fn)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.metaStore != nil {
		if err := s.metaStore.SaveChannelSenderData(group, channelType, string(metadata)); err != nil {
			s.logger.WarnContext(context.Background(), logger.CatApp, "l2 store: failed to save channel metadata",
				"group", group,
				"channel_type", channelType,
				"err", err.Error(),
			)
		}
	}
}

// ApplyChannelSendersTo copies the latest registered L2 channel senders to a
// temporary session. It never activates or mutates an interactive L2 session.
func (s *L2SessionStore) ApplyChannelSendersTo(group string, target *Session) {
	if group == "" || target == nil {
		return
	}
	target.notificationTargetID = group
	target.metaStore = s.metaStore
	s.mu.RLock()
	senders := s.channelSenders[group]
	mediaSenders := s.channelMediaSenders[group]
	copySenders := make(map[string]func(context.Context, string) error, len(senders))
	for channelType, fn := range senders {
		copySenders[channelType] = fn
	}
	copyMediaSenders := make(map[string]func(context.Context, []channel.OutboundMedia) error, len(mediaSenders))
	for channelType, fn := range mediaSenders {
		copyMediaSenders[channelType] = fn
	}
	s.mu.RUnlock()
	for channelType, fn := range copySenders {
		target.SetChannelSender(channelType, fn)
	}
	for channelType, fn := range copyMediaSenders {
		target.SetChannelMediaSender(channelType, fn)
	}
}

// WorkDir returns the store's working directory (for baseline file paths).
func (s *L2SessionStore) WorkDir() string {
	return s.workDir
}

// Create creates a new L2 session entry (metadata only, agent is lazily built).
// The session is NOT activated until the first message is sent via GetOrActivate.
func (s *L2SessionStore) Create(ctx context.Context, id, group, projectID, workDir string) (*L2SessionInfo, error) {
	if workDir != "" {
		normalized, err := workdirutil.NormalizeExistingDir(workDir)
		if err != nil {
			return nil, err
		}
		workDir = normalized
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.sessions[id]; exists {
		return nil, fmt.Errorf("L2 session %q already exists", id)
	}

	now := time.Now().UTC()
	entry := &L2SessionEntry{
		TargetID:   id,
		Name:       "", // auto-generated after first exchange
		Group:      group,
		ProjectID:  projectID,
		WorkDir:    workDir,
		Session:    nil, // built lazily on first use
		CreatedAt:  now,
		ActivityAt: now,
	}
	s.sessions[id] = entry

	if s.logger != nil {
		s.logger.InfoContext(ctx, logger.CatApp, "L2 session created",
			"id", id,
			"group", group,
			"work_dir", workDir,
		)
	}

	return &L2SessionInfo{
		ID:           entry.TargetID,
		Name:         entry.Name,
		Group:        entry.Group,
		ProjectID:    entry.ProjectID,
		WorkDir:      entry.WorkDir,
		CreatedAt:    entry.CreatedAt,
		LastActiveAt: entry.ActivityAt,
	}, nil
}

// restoreFromDisk attempts to recover an L2 session from its persisted timeline
// metadata on disk. This handles server restarts where in-memory sessions are lost.
func (s *L2SessionStore) restoreFromDisk(ctx context.Context, id string) error {
	if _, err := os.Stat(filepath.Join(s.workDir, "logs", "timelines", "l2-"+id)); err != nil {
		return fmt.Errorf("L2 session %q timeline directory not found", id)
	}

	// LoadMeta migrates any legacy meta/level/baseline/group files into the
	// unified meta.json on first read and removes the originals.
	meta, err := LoadMeta(s.workDir, id)
	if err != nil {
		return fmt.Errorf("L2 session %q: cannot determine group from disk: %w", id, err)
	}
	if meta.WorkDir != "" {
		if normalized, normalizeErr := workdirutil.NormalizeExistingDir(meta.WorkDir); normalizeErr == nil {
			if normalized != meta.WorkDir {
				meta.WorkDir = normalized
				if saveErr := MergeAndSave(s.workDir, id, func(m *SessionMeta) {
					m.WorkDir = normalized
				}); saveErr != nil && s.logger != nil {
					s.logger.WarnContext(ctx, logger.CatApp, "L2 session work directory backfill failed",
						"id", id, "err", saveErr.Error())
				}
			}
		} else if s.logger != nil {
			s.logger.WarnContext(ctx, logger.CatApp, "L2 session has invalid work directory",
				"id", id, "work_dir", meta.WorkDir, "err", normalizeErr.Error())
		}
	}

	// If name is empty, try to resolve it from the timeline.
	// We scan files oldest-first and pick the first non-ephemeral real user message
	// (skipping [Delegation Completed] and other ephemeral messages that carry role=user).
	if meta.Name == "" {
		if resolved := ResolveSessionNameFromTimeline(s.workDir, id); resolved != "" {
			resolvedName := resolved
			if err := MergeAndSave(s.workDir, id, func(m *SessionMeta) {
				m.Name = resolvedName
			}); err != nil && s.logger != nil {
				s.logger.WarnContext(ctx, logger.CatApp, "L2 session name backfill to meta.json failed",
					"id", id, "err", err.Error())
			}
			meta.Name = resolvedName
		}
	}

	// Resolve the creation timestamp from disk instead of stamping "now": a
	// restore is not a creation, and using the restore time made an untouched
	// historical session jump to the top of the list every time it was opened.
	// The value is backfilled into meta.json so later restores are exact.
	tlDir := timelineDirFor(s.workDir, id)
	createdAt := meta.CreatedAt
	if createdAt.IsZero() {
		createdAt = FirstEventTime(tlDir)
		if createdAt.IsZero() {
			createdAt = LatestTimelineWrite(tlDir)
		}
		if !createdAt.IsZero() {
			meta.CreatedAt = createdAt
			if err := MergeAndSave(s.workDir, id, func(m *SessionMeta) {
				if m.CreatedAt.IsZero() {
					m.CreatedAt = createdAt
				}
			}); err != nil && s.logger != nil {
				s.logger.WarnContext(ctx, logger.CatApp, "L2 session created_at backfill to meta.json failed",
					"id", id, "err", err.Error())
			}
		}
	}

	// Create in-memory entry under write lock.
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.sessions[id]; exists {
		return nil // race: someone else created or restored it already
	}
	var plans []string
	if len(meta.Plans) > 0 {
		plans = append(plans, meta.Plans...)
	}
	s.sessions[id] = &L2SessionEntry{
		TargetID:   id,
		Name:       meta.Name,
		Group:      meta.Group,
		ProjectID:  meta.ProjectID,
		WorkDir:    meta.WorkDir,
		Session:    nil, // will be built lazily by Activate
		CreatedAt:  createdAt,
		ActivityAt: meta.LastInputAt,
		GitBaseRef: meta.GitBaseRef,
		Plans:      plans,
	}

	if s.logger != nil {
		s.logger.InfoContext(ctx, logger.CatApp, "L2 session restored from disk",
			"id", id,
			"group", meta.Group,
		)
	}

	return nil
}

// ResolveSessionNameFromTimeline scans the timeline for the first user-authored
// message and returns a short display name derived from it. Exported so
// the session list handler can reuse the same logic when backfilling names.
func ResolveSessionNameFromTimeline(workDir, id string) string {
	tlDir := filepath.Join(workDir, "logs", "timelines", "l2-"+id)
	files, _ := timeline.ListTimelineFiles(tlDir, "timeline")
	for _, f := range files {
		events, err := timeline.ReadFileEvents(f)
		if err != nil {
			continue
		}
		for _, evt := range events {
			if evt.EventType != timeline.EventMessage || evt.Message == nil {
				continue
			}
			msg := evt.Message
			if msg.Role != "user" || msg.Content == "" {
				continue
			}
			if msg.IsEphemeral || timeline.IsInjectedProjectInstructions(msg) {
				continue
			}
			if strings.HasPrefix(msg.Content, "[Delegation Completed]") {
				continue
			}
			name := msg.Content
			if idx := strings.Index(name, "\n"); idx != -1 {
				name = name[:idx]
			}
			name = strings.TrimSpace(name)
			if len([]rune(name)) > 30 {
				name = string([]rune(name)[:27]) + "..."
			}
			if name != "" {
				return name
			}
		}
	}
	return ""
}

// Activate builds the backing Session for an L2 session entry using single-flight coordination.
// Concurrent callers wait for the same builder execution or receive the same error.
func (s *L2SessionStore) Activate(ctx context.Context, id string) (*Session, error) {
	for {
		s.mu.Lock()
		entry, ok := s.sessions[id]
		if !ok {
			s.mu.Unlock()
			return nil, fmt.Errorf("L2 session %q not found", id)
		}

		if entry.state == l2StateDeleting {
			s.mu.Unlock()
			return nil, fmt.Errorf("L2 session %q is being deleted", id)
		}

		if entry.state == l2StateActive && entry.Session != nil {
			sess := entry.Session
			s.mu.Unlock()
			return sess, nil
		}

		if entry.state == l2StateActivating {
			doneCh := entry.activationDone
			s.mu.Unlock()

			select {
			case <-doneCh:
				// Activation attempt finished — loop to check state or retry
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		// Transition from inactive (or failed previous attempt) to activating
		entry.state = l2StateActivating
		doneCh := make(chan struct{})
		entry.activationDone = doneCh
		entry.activationErr = nil

		buildCtx, cancel := context.WithCancel(context.Background())
		entry.activationStop = cancel
		group := entry.Group
		workDir := entry.WorkDir
		revive := s.reviveWorkDir
		s.mu.Unlock()

		// Build session outside store lock
		var (
			sess *Session
			err  error
		)
		func() {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("panic during BuildL2: %v", r)
				}
			}()
			if workDir != "" {
				normalized, nerr := workdirutil.NormalizeExistingDir(workDir)
				if nerr != nil && revive != nil {
					if rerr := revive(buildCtx, id); rerr != nil {
						err = fmt.Errorf("%w; recreating it failed: %v", nerr, rerr)
						return
					}
					normalized, nerr = workdirutil.NormalizeExistingDir(workDir)
				}
				if nerr != nil {
					err = nerr
					return
				}
				workDir = normalized
			}
			if s.buildL2 == nil {
				err = errors.New("L2 session builder is unavailable")
				return
			}
			sess, err = s.buildL2(buildCtx, id, group, workDir)
		}()

		s.mu.Lock()
		if err != nil || entry.state == l2StateDeleting {
			// Keep the entry activating/deleting until cleanup completes. The
			// activationDone signal is also DestroyL2's cleanup barrier.
			deleting := entry.state == l2StateDeleting
			s.mu.Unlock()
			if sess != nil {
				// Never run external cleanup while holding the store lock.
				sess.DisposeGeneration(5 * time.Second)
			}
			s.mu.Lock()
			if !deleting && entry.state != l2StateDeleting {
				entry.state = l2StateInactive
			}
			entry.activationErr = err
			close(doneCh)
			s.mu.Unlock()
			if err != nil {
				return nil, fmt.Errorf("activate L2 session %q: %w", id, err)
			}
			return nil, fmt.Errorf("activate L2 session %q cancelled by deletion", id)
		}

		sess.SetTranscriptRegistry(s.transcripts)
		entry.Session = sess
		entry.state = l2StateActive
		if entry.GitBaseRef == "" {
			entry.GitBaseRef = sess.gitBaseRef
		}
		seed := newL2EntrySeed(entry)
		close(doneCh)
		s.mu.Unlock()

		// BuildL2 writes the initial meta.json without knowing the project;
		// record it so a restart keeps the session under its project.
		if seed.ProjectID != "" {
			if err := MergeAndSave(s.workDir, id, func(m *SessionMeta) {
				applyEntrySeed(m, seed)
			}); err != nil && s.logger != nil {
				s.logger.WarnContext(ctx, logger.CatApp, "L2 session project_id persist failed",
					"id", id, "err", err.Error())
			}
		}

		if s.logger != nil {
			s.logger.InfoContext(ctx, logger.CatApp, "L2 session activated",
				"id", id,
				"group", group,
			)
		}

		return sess, nil
	}
}

// Get returns an active L2 session by ID. If the session exists but is not yet
// activated, it activates it automatically.
func (s *L2SessionStore) Get(ctx context.Context, id string) (*Session, error) {
	s.mu.RLock()
	_, ok := s.sessions[id]
	s.mu.RUnlock()

	if !ok {
		// Session not in memory — try restoring from disk timeline metadata.
		// This handles server restarts where in-memory sessions are lost.
		if err := s.restoreFromDisk(ctx, id); err != nil {
			return nil, fmt.Errorf("L2 session %q not found", id)
		}
		// Entry should now exist after restoration.
		s.mu.RLock()
		_, ok = s.sessions[id]
		s.mu.RUnlock()
		if !ok {
			return nil, fmt.Errorf("L2 session %q not found", id)
		}
	}

	return s.Activate(ctx, id)
}

// TouchActivity records the moment a user turn started for an L2 session. The
// value is the session-list ordering key and is persisted to meta.json, so
// agent output (timeline writes) never reorders the list.
func (s *L2SessionStore) TouchActivity(id string, at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	at = at.UTC()
	s.mu.Lock()
	entry, ok := s.sessions[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	if !at.After(entry.ActivityAt) {
		s.mu.Unlock()
		return
	}
	entry.ActivityAt = at
	s.mu.Unlock()
	// Persist so the order survives restarts; failure only costs the fallback.
	_ = MergeAndSave(s.workDir, id, func(m *SessionMeta) {
		if at.After(m.LastInputAt) {
			m.LastInputAt = at
		}
	})
}

// LastActive returns the most recent known activity of an L2 session: the
// latest timeline write, or the last accepted input when that is newer.
func (s *L2SessionStore) LastActive(id string) time.Time {
	s.mu.RLock()
	entry, ok := s.sessions[id]
	if !ok {
		s.mu.RUnlock()
		return time.Time{}
	}
	activityAt := entry.ActivityAt
	s.mu.RUnlock()
	return orderingActivity(activityAt, timelineDirFor(s.workDir, id))
}

// SetName updates the display name of an L2 session.
func (s *L2SessionStore) SetName(id, name string) {
	s.mu.Lock()
	entry, ok := s.sessions[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	entry.Name = name
	if s.logger != nil {
		s.logger.DebugContext(context.Background(), logger.CatApp, "L2 session renamed",
			"id", id,
			"name", name,
		)
	}

	// Snapshot the in-memory fields we want to durably seed the merge with.
	// This protects against a missing meta.json on disk (e.g. the test that
	// calls SetName before BuildL2 has run) — without these, MergeAndSave
	// would start from a zero-value SessionMeta whose Group is empty, and
	// the next LoadMeta would refuse to restore the session.
	workDir := s.workDir
	seed := newL2EntrySeed(entry)
	s.mu.Unlock()

	if err := MergeAndSave(workDir, id, func(m *SessionMeta) {
		applyEntrySeed(m, seed)
		m.Name = name
	}); err != nil && s.logger != nil {
		s.logger.WarnContext(context.Background(), logger.CatApp, "L2 session rename to meta.json failed",
			"id", id, "err", err.Error())
	}
}

// ModelSelection reports the session's model override. An activated session
// holds the live copy, an inactive one reads meta.json, and a session that was
// created but never started has no metadata yet — it reports auto. The bool
// reports whether the session exists at all.
func (s *L2SessionStore) ModelSelection(id string) (ModelSelection, bool) {
	s.mu.RLock()
	entry, ok := s.sessions[id]
	var sess *Session
	if ok {
		sess = entry.Session
	}
	s.mu.RUnlock()

	if sess != nil {
		return sess.ModelSelection(), true
	}
	// A session restored from disk after a restart is not in memory yet.
	if meta, err := LoadMeta(s.workDir, id); err == nil {
		return meta.Model, true
	}
	return ModelSelection{}, ok
}

// SetModelSelection stores an already validated override. An activated session
// owns its live copy; an inactive one persists into meta.json so activation
// hydrates it. The write seeds the entry's creation fields, because a session
// that was never started has no meta.json yet and the next LoadMeta must still
// be able to restore it.
func (s *L2SessionStore) SetModelSelection(id string, sel ModelSelection) error {
	s.mu.RLock()
	entry, ok := s.sessions[id]
	var sess *Session
	seed := l2EntrySeed{}
	if ok {
		sess = entry.Session
		seed = newL2EntrySeed(entry)
	}
	workDir := s.workDir
	s.mu.RUnlock()

	if sess != nil {
		return sess.SetModelSelection(sel)
	}
	if meta, err := LoadMeta(workDir, id); err == nil && meta.Harness != nil {
		return fmt.Errorf("model selection: %s manages this itself: %w", harness.DisplayName(meta.Harness.ID), ErrHarnessSession)
	}
	if !ok {
		// Only a session that already exists on disk may be updated: a stale id
		// must not create metadata for a session nobody can open.
		if _, err := LoadMeta(workDir, id); err != nil {
			return fmt.Errorf("%w: %q", ErrL2SessionNotFound, id)
		}
	}

	if err := MergeAndSave(workDir, id, func(m *SessionMeta) {
		applyEntrySeed(m, seed)
		m.Model = sel
	}); err != nil {
		return fmt.Errorf("persist model selection for L2 session %q: %w", id, err)
	}
	return nil
}

// l2EntrySeed captures the in-memory fields that must be present on disk for
// the session to be restorable. It is a value type so the caller can pass it
// outside the L2SessionStore mutex before invoking MergeAndSave.
type l2EntrySeed struct {
	Group      string
	ProjectID  string
	WorkDir    string
	GitBaseRef string
	CreatedAt  time.Time
}

func newL2EntrySeed(e *L2SessionEntry) l2EntrySeed {
	return l2EntrySeed{Group: e.Group, ProjectID: e.ProjectID, WorkDir: e.WorkDir, GitBaseRef: e.GitBaseRef, CreatedAt: e.CreatedAt}
}

// applyEntrySeed fills in any field that the caller is about to mutate but
// the disk meta.json is missing. Fields that the meta.json already has are
// left alone.
func applyEntrySeed(m *SessionMeta, s l2EntrySeed) {
	if m.Group == "" {
		m.Group = s.Group
	}
	if m.ProjectID == "" {
		m.ProjectID = s.ProjectID
	}
	if m.WorkDir == "" {
		m.WorkDir = s.WorkDir
	}
	if m.GitBaseRef == "" {
		m.GitBaseRef = s.GitBaseRef
	}
	// Persist the creation moment on the first metadata write so a later
	// restore never has to guess it from the timeline.
	if m.CreatedAt.IsZero() && !s.CreatedAt.IsZero() {
		m.CreatedAt = s.CreatedAt
	}
}

// GetName returns the current display name of an L2 session.
func (s *L2SessionStore) GetName(id string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if entry, ok := s.sessions[id]; ok {
		return entry.Name
	}
	return ""
}

// GetEntry returns a copy of the L2 session entry metadata (without the Session pointer).
// Returns nil if the session is not found (including after disk restore attempt).
func (s *L2SessionStore) GetEntry(id string) *L2SessionEntry {
	s.mu.RLock()
	entry, ok := s.sessions[id]
	s.mu.RUnlock()
	if !ok {
		// Try restoring from disk.
		if err := s.restoreFromDisk(context.Background(), id); err != nil {
			return nil
		}
		s.mu.RLock()
		entry, ok = s.sessions[id]
		s.mu.RUnlock()
		if !ok {
			return nil
		}
	}
	// Return a copy without the Session pointer.
	return &L2SessionEntry{
		TargetID:   entry.TargetID,
		Name:       entry.Name,
		Group:      entry.Group,
		ProjectID:  entry.ProjectID,
		WorkDir:    entry.WorkDir,
		CreatedAt:  entry.CreatedAt,
		GitBaseRef: entry.GitBaseRef,
		Plans:      append([]string(nil), entry.Plans...),
	}
}

// DestroyL2 performs complete L2 destruction per §5.3 of the repair plan:
// 1. Mark entry deleting
// 2. Cancel current request tree
// 3. Reap supervisor children
// 4. Stop leader agent
// 5. Unregister leader agent from AgentRegistry
// 6. Close session resources (timeline writer, logger)
// 7. Remove store entry
// 8. Remove timeline directory if deletePersistentData is true
func (s *L2SessionStore) DestroyL2(ctx context.Context, id string, deletePersistentData bool) error {
	s.mu.Lock()
	entry, ok := s.sessions[id]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("L2 session %q not found", id)
	}

	entry.state = l2StateDeleting
	activationDone := entry.activationDone
	if entry.activationStop != nil {
		entry.activationStop()
	}
	s.mu.Unlock()

	var errs []string

	if activationDone != nil {
		select {
		case <-activationDone:
		case <-ctx.Done():
			return fmt.Errorf("wait for L2 session %q activation cleanup: %w", id, ctx.Err())
		}
	}

	s.mu.Lock()
	if current, exists := s.sessions[id]; !exists || current != entry {
		s.mu.Unlock()
		return nil
	}
	delete(s.sessions, id)
	sess := entry.Session
	s.mu.Unlock()

	if sess != nil {
		// L2SessionStore owns the persistent generation lifecycle. Ordinary
		// Session.Close intentionally remains resource-only.
		sess.DisposeGeneration(5 * time.Second)
	}

	if deletePersistentData {
		tlDir := filepath.Join(s.workDir, "logs", "timelines", "l2-"+id)
		if err := os.RemoveAll(tlDir); err != nil {
			errs = append(errs, fmt.Sprintf("failed to remove timeline dir: %v", err))
			if s.logger != nil {
				s.logger.WarnContext(ctx, logger.CatApp, "L2 session: failed to remove timeline dir",
					"id", id,
					"dir", tlDir,
					"err", err.Error(),
				)
			}
		}
	}

	if s.logger != nil {
		s.logger.InfoContext(ctx, logger.CatApp, "L2 session destroyed",
			"id", id,
			"deletePersistentData", deletePersistentData,
		)
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// Remove destroys an L2 session and removes its timeline directory from disk.
func (s *L2SessionStore) Remove(ctx context.Context, id string) error {
	return s.DestroyL2(ctx, id, true)
}

// DefaultContextLimit resolves the default model context window limit.
func (s *L2SessionStore) DefaultContextLimit() int {
	if s.builder != nil && s.builder.RT != nil {
		dm := s.builder.RT.ReadDefaultModel()
		if dm != nil && dm.ContextWindow > 0 {
			return dm.ContextWindow
		}
	}
	return 1048576 // fallback default
}

// List returns metadata for all L2 sessions, most recently active first.
//
// The order is a total order (activity, then creation, then id) so repeated
// calls are deterministic: the entries come from a Go map, whose iteration
// order is randomized, and sort.Slice alone would leave ties in that order.
func (s *L2SessionStore) List() []L2SessionInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]L2SessionInfo, 0, len(s.sessions))
	for _, entry := range s.sessions {
		agentInstanceID := ""
		if entry.Session != nil {
			if a := entry.Session.CurrentAgent(); a != nil {
				agentInstanceID = a.InstanceID
			}
		}
		ctxwinUsed, ctxwinLimit := 0, 0
		if entry.Session != nil && entry.Session.CW() != nil {
			ctxwinUsed, ctxwinLimit, _ = entry.Session.CW().TokenUsage()
		} else {
			ctxwinLimit = s.DefaultContextLimit()
		}
		// Skip sessions that have never been activated (no timeline directory on disk).
		// These are "phantom" sessions created but never used — they should not
		// reappear after the window is closed and reopened while the server is still running.
		tlDir := timelineDirFor(s.workDir, entry.TargetID)
		if _, err := os.Stat(tlDir); err != nil {
			continue
		}
		// Activity is derived from the timeline files, never from the directory
		// mtime, which moves on every metadata write.
		lastActiveAt := orderingActivity(entry.ActivityAt, tlDir)
		usage := SessionUsage{}
		if meta, err := LoadMeta(s.workDir, entry.TargetID); err == nil {
			usage = meta.Usage
			if ctxwinUsed == 0 && entry.Session == nil && meta.CtxwinLimit > 0 {
				ctxwinUsed, ctxwinLimit = meta.CtxwinUsed, meta.CtxwinLimit
			}
		}
		result = append(result, L2SessionInfo{
			ID:              entry.TargetID,
			Name:            entry.Name,
			Group:           entry.Group,
			ProjectID:       entry.ProjectID,
			WorkDir:         entry.WorkDir,
			AgentInstanceID: agentInstanceID,
			CreatedAt:       entry.CreatedAt,
			LastActiveAt:    lastActiveAt,
			CtxwinUsed:      ctxwinUsed,
			CtxwinLimit:     ctxwinLimit,
			Usage:           usage,
			Plans:           append([]string(nil), entry.Plans...),
		})
	}

	sort.SliceStable(result, func(i, j int) bool {
		if !result[i].LastActiveAt.Equal(result[j].LastActiveAt) {
			return result[i].LastActiveAt.After(result[j].LastActiveAt)
		}
		if !result[i].CreatedAt.Equal(result[j].CreatedAt) {
			return result[i].CreatedAt.After(result[j].CreatedAt)
		}
		return result[i].ID < result[j].ID
	})

	return result
}

// Shutdown stops all L2 sessions and closes their resources without deleting persistent files.
func (s *L2SessionStore) Shutdown() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.sessions))
	for id := range s.sessions {
		ids = append(ids, id)
	}
	s.mu.Unlock()

	for _, id := range ids {
		_ = s.DestroyL2(context.Background(), id, false)
	}
}

// UpdatePlanStatus adds a path to the session's Plans list if it doesn't already exist.
func (s *L2SessionStore) UpdatePlanStatus(id, path string) {
	s.mu.Lock()
	entry, ok := s.sessions[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	for _, p := range entry.Plans {
		if p == path {
			s.mu.Unlock()
			return // already exists
		}
	}
	entry.Plans = append(entry.Plans, path)
	if s.logger != nil {
		s.logger.DebugContext(context.Background(), logger.CatApp, "L2 session plan updated",
			"id", id,
			"path", path,
		)
	}

	// Persist the updated Plans list through metastore.MergeAndSave so the
	// other fields (name, group, level, baseline) are preserved untouched.
	// Seed the merge with the in-memory entry's identifying fields in case
	// meta.json doesn't exist yet (e.g. when a tool fires before BuildL2 has
	// had a chance to write the initial meta.json).
	workDir := s.workDir
	seed := newL2EntrySeed(entry)
	s.mu.Unlock()

	if err := MergeAndSave(workDir, id, func(m *SessionMeta) {
		applyEntrySeed(m, seed)
		for _, p := range m.Plans {
			if p == path {
				return
			}
		}
		m.Plans = append(m.Plans, path)
	}); err != nil && s.logger != nil {
		s.logger.WarnContext(context.Background(), logger.CatApp, "L2 session plan status to meta.json failed",
			"id", id, "err", err.Error())
	}
}

// FindByAgentInstanceID searches all active L2 sessions for one whose leader agent InstanceID matches.
func (s *L2SessionStore) FindByAgentInstanceID(instanceID string) *Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, entry := range s.sessions {
		if entry.Session != nil {
			if a := entry.Session.CurrentAgent(); a != nil && a.InstanceID == instanceID {
				return entry.Session
			}
		}
	}
	return nil
}

// GetActivated returns the active Session if it has already been activated, or nil.
// It is pure-read and never triggers lazy activation.
func (s *L2SessionStore) GetActivated(id string) *Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if entry, ok := s.sessions[id]; ok && entry.state == l2StateActive {
		return entry.Session
	}
	return nil
}

// Builder returns the underlying Builder instance.
func (s *L2SessionStore) Builder() *Builder {
	return s.builder
}
