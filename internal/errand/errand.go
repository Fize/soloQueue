// Package errand stores work handed to agents and enforces how its status may
// change. See docs/errands.md for the full design; this package owns the data
// model and the transition table that every caller goes through.
package errand

import (
	"errors"
	"time"
)

// Status is the lifecycle state of an errand. It decides how the system
// works on it.
type Status string

const (
	StatusInbox       Status = "inbox"
	StatusTodo        Status = "todo"
	StatusDoing       Status = "doing"
	StatusBlocked     Status = "blocked"
	StatusWaitingUser Status = "waiting_user"
	StatusTakeover    Status = "takeover"
	StatusPaused      Status = "paused"
	// StatusSplit is an errand the Dispatcher broke into parts. It does no
	// work itself; it closes when all its parts have closed.
	StatusSplit     Status = "split"
	StatusDone      Status = "done"
	StatusCancelled Status = "cancelled"
)

// AllStatuses lists every status in display order.
var AllStatuses = []Status{
	StatusWaitingUser, StatusBlocked, StatusDoing, StatusTakeover, StatusTodo,
	StatusInbox, StatusPaused, StatusSplit, StatusDone, StatusCancelled,
}

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	for _, known := range AllStatuses {
		if s == known {
			return true
		}
	}
	return false
}

// Terminal reports whether no further work happens in s.
func (s Status) Terminal() bool { return s == StatusDone || s == StatusCancelled }

// Actor identifies who asks for a change.
type Actor string

const (
	ActorUser       Actor = "user"
	ActorDispatcher Actor = "dispatcher"
	ActorRunner     Actor = "runner"
	ActorAgent      Actor = "agent"
	ActorSync       Actor = "sync"
)

// Event kinds recorded in an errand's timeline.
const (
	EventStatus   = "status"
	EventComment  = "comment"
	EventProgress = "progress"
	EventQuestion = "question"
	EventAnswer   = "answer"
	EventDispatch = "dispatch"
	EventSync     = "sync"
	EventArtifact = "artifact"
	EventGit      = "git"
	EventEdit     = "edit"
)

// DoneRejectedPrefix starts the event recorded when report_errand refuses a
// "done" because the work is not committed. Such a turn never counts as
// progress.
const DoneRejectedPrefix = "done rejected: "

// Origin records who created an errand.
const (
	OriginUser  = "user"
	OriginSync  = "sync"
	OriginAgent = "agent"
)

// Errand is one unit of work handed to agents.
type Errand struct {
	ID       string     `json:"id"`
	ParentID string     `json:"parent_id,omitempty"`
	Title    string     `json:"title"`
	Notes    string     `json:"notes"`
	Status   Status     `json:"status"`
	Priority int        `json:"priority"`
	DueAt    *time.Time `json:"due_at,omitempty"`

	ProjectID     string `json:"project_id"`
	TargetTeam    string `json:"target_team"`
	SessionID     string `json:"session_id,omitempty"`
	BaseRef       string `json:"base_ref,omitempty"`
	BaseCommit    string `json:"base_commit,omitempty"`
	Branch        string `json:"branch,omitempty"`
	WorktreePath  string `json:"worktree_path,omitempty"`
	WorktreeState string `json:"worktree_state"`

	Source      string `json:"source"`
	ExternalID  string `json:"external_id,omitempty"`
	ExternalURL string `json:"external_url,omitempty"`
	SourceState string `json:"source_state"`
	Origin      string `json:"origin"`

	LeaseUntil   *time.Time `json:"lease_until,omitempty"`
	StallCount   int        `json:"stall_count"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	LastSyncedAt *time.Time `json:"last_synced_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// Assigned reports whether the errand names both a project and a team.
func (e *Errand) Assigned() bool { return e.ProjectID != "" && e.TargetTeam != "" }

// Event is one entry in an errand's timeline.
type Event struct {
	ID       string    `json:"id"`
	ErrandID string    `json:"errand_id"`
	At       time.Time `json:"at"`
	Actor    Actor     `json:"actor"`
	Kind     string    `json:"kind"`
	Body     string    `json:"body"`
	RunID    string    `json:"run_id,omitempty"`
}

var (
	// ErrNotFound reports an unknown errand id.
	ErrNotFound = errors.New("errand not found")
	// ErrInvalid reports invalid input.
	ErrInvalid = errors.New("invalid errand input")
	// ErrTransition reports a status change the transition table rejects.
	ErrTransition = errors.New("errand status change not allowed")
)
