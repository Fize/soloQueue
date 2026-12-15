package session

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/errand"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

type skipActivityTouchKey struct{}

// WithoutActivityTouch marks background input (an errand continuation) that
// must not move its session to the top of the session list.
func WithoutActivityTouch(ctx context.Context) context.Context {
	return context.WithValue(ctx, skipActivityTouchKey{}, true)
}

// TouchesActivity reports whether accepting the input carried by ctx should
// mark its session as recently active.
func TouchesActivity(ctx context.Context) bool {
	skip, _ := ctx.Value(skipActivityTouchKey{}).(bool)
	return !skip
}

// ErrandHost runs errand turns in ordinary L2 sessions (errand.Host). The
// sessions are the same ones the Web Console lists, so an open page shows the
// work live and the user can step in at any time.
type ErrandHost struct {
	store *L2SessionStore
}

// NewErrandHost returns a host backed by the L2 session store.
func NewErrandHost(store *L2SessionStore) *ErrandHost {
	return &ErrandHost{store: store}
}

var _ errand.Host = (*ErrandHost)(nil)

// OpenSession makes the errand's session live: an existing one is restored
// from disk when needed, a new one is created, seeded and activated.
func (h *ErrandHost) OpenSession(ctx context.Context, req errand.SessionRequest) error {
	if req.SessionID == "" {
		return fmt.Errorf("%w: session id is required", errand.ErrInvalid)
	}
	if h.store.GetEntry(req.SessionID) != nil {
		_, err := h.store.Activate(ctx, req.SessionID)
		return err
	}
	if _, err := LoadMeta(h.store.WorkDir(), req.SessionID); err == nil {
		_, err := h.store.Get(ctx, req.SessionID)
		return err
	}
	if _, err := h.store.Create(ctx, req.SessionID, req.Team, req.ProjectID, req.WorkDir); err != nil {
		return err
	}
	// Seed meta before activation: BuildL2 keeps an existing group, so the
	// baseline is the errand's fork point rather than whatever HEAD the
	// worktree has when the session is first built.
	if err := MergeAndSave(h.store.WorkDir(), req.SessionID, func(m *SessionMeta) {
		m.Group = req.Team
		m.WorkDir = req.WorkDir
		m.ProjectID = req.ProjectID
		if req.BaseCommit != "" {
			m.GitBaseRef = req.BaseCommit
		}
		if req.Title != "" {
			m.Name = req.Title
		}
	}); err != nil {
		_ = h.store.DestroyL2(ctx, req.SessionID, true)
		return fmt.Errorf("seed errand session meta: %w", err)
	}
	if req.Title != "" {
		h.store.SetName(req.SessionID, req.Title)
	}
	if _, err := h.store.Activate(ctx, req.SessionID); err != nil {
		_ = h.store.DestroyL2(ctx, req.SessionID, true)
		return err
	}
	return nil
}

// Ask runs one turn and blocks until it ends. A busy session (the user is
// chatting) returns errand.ErrHostBusy without queueing the prompt.
func (h *ErrandHost) Ask(ctx context.Context, turn errand.Turn) error {
	sess, err := h.store.Get(ctx, turn.SessionID)
	if err != nil {
		return err
	}
	requestID := uuid.NewString()
	ctx = telemetry.WithTelemetryMetadata(ctx, telemetry.Metadata{
		RequestID: requestID,
		RunID:     requestID,
		Origin:    telemetry.OriginErrand,
		OwnerID:   "errand:" + turn.ErrandID,
	})
	ctx = msgsource.WithContext(ctx, msgsource.Source{Origin: telemetry.OriginErrand, SenderName: turn.Sender})
	ctx = WithRejectBusyQueue(ctx)
	if !turn.TouchActivity {
		ctx = WithoutActivityTouch(ctx)
	}
	events, err := sess.AskStream(ctx, turn.Prompt)
	if err != nil {
		if errors.Is(err, ErrQueued) || errors.Is(err, ErrSessionBusy) || isBusyReservation(err) {
			return errand.ErrHostBusy
		}
		return err
	}
	if turn.OnStart != nil {
		turn.OnStart()
	}
	var turnErr error
	for ev := range events {
		if e, ok := ev.(agent.ErrorEvent); ok && e.Err != nil {
			turnErr = e.Err
		}
	}
	return turnErr
}

// isBusyReservation recognizes the request registry refusing a second request
// for a single-flight session; the server package cannot be imported here.
func isBusyReservation(err error) bool {
	return strings.Contains(err.Error(), "already has an active request")
}

// Cancel stops the turn in flight, if any.
func (h *ErrandHost) Cancel(sessionID string) error {
	sess := h.store.GetActivated(sessionID)
	if sess == nil {
		return nil
	}
	err := sess.CancelCurrent("errand stopped")
	if errors.Is(err, ErrNoActiveTask) {
		return nil
	}
	return err
}
