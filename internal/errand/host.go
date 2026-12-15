package errand

import (
	"context"
	"errors"
)

// ErrHostBusy reports a session that is already running a turn, usually
// because the user is chatting in it. The Runner yields and tries later.
var ErrHostBusy = errors.New("errand session is busy")

// SessionRequest describes the L2 session an errand works in.
type SessionRequest struct {
	SessionID  string
	Team       string
	ProjectID  string
	WorkDir    string // the errand's worktree
	BaseCommit string // fork point; the session's diff baseline
	Title      string
}

// Turn is one message the Runner sends into an errand session.
type Turn struct {
	ErrandID  string
	SessionID string
	Prompt    string
	// Sender is the display name shown above the message.
	Sender string
	// TouchActivity moves the session to the top of the session list. Only
	// the first brief does; continuations are background work.
	TouchActivity bool
	// OnStart runs once the session accepted the turn, before it ends. It is
	// not called when the host returns ErrHostBusy.
	OnStart func()
}

// Host runs errand turns in real sessions. The session layer implements it,
// which keeps this package free of session dependencies and lets tests use a
// scripted host.
type Host interface {
	// OpenSession makes the session live, creating it when it does not exist.
	OpenSession(ctx context.Context, req SessionRequest) error
	// Ask runs one turn and blocks until it ends. Cancellation is explicit
	// through Cancel; ctx only bounds setup.
	Ask(ctx context.Context, turn Turn) error
	// Cancel stops the session's turn in flight, if any.
	Cancel(sessionID string) error
}
