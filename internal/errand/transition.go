package errand

import "fmt"

// transitions is the single transition table: from → to → actors allowed to
// make that change. Guards that depend on the errand itself live in
// checkGuards.
var transitions = map[Status]map[Status][]Actor{
	StatusInbox: {
		StatusTodo:        {ActorUser, ActorDispatcher},
		StatusWaitingUser: {ActorDispatcher},
		StatusPaused:      {ActorUser},
		StatusDone:        {ActorUser},
		StatusCancelled:   {ActorUser, ActorSync},
		// Only Store.Decompose makes this change, writing the parts in the
		// same transaction.
		StatusSplit: {ActorDispatcher},
	},
	StatusTodo: {
		StatusInbox:     {ActorUser},
		StatusDoing:     {ActorRunner},
		StatusPaused:    {ActorUser},
		StatusDone:      {ActorUser},
		StatusCancelled: {ActorUser, ActorSync},
	},
	StatusDoing: {
		StatusBlocked: {ActorRunner, ActorAgent},
		// Lost work (the branch is gone) needs the user, not the Dispatcher.
		StatusWaitingUser: {ActorRunner},
		StatusDone:        {ActorAgent, ActorUser},
		StatusTakeover:    {ActorUser},
		StatusPaused:      {ActorUser},
		StatusCancelled:   {ActorUser},
	},
	StatusBlocked: {
		// The user may answer a blocked errand directly; the Dispatcher
		// normally does it first.
		StatusDoing:       {ActorDispatcher, ActorUser},
		StatusWaitingUser: {ActorDispatcher},
		StatusTakeover:    {ActorUser},
		StatusPaused:      {ActorUser},
		StatusDone:        {ActorUser},
		StatusCancelled:   {ActorUser},
	},
	StatusWaitingUser: {
		StatusDoing:     {ActorUser},
		StatusInbox:     {ActorUser},
		StatusTakeover:  {ActorUser},
		StatusPaused:    {ActorUser},
		StatusDone:      {ActorUser},
		StatusCancelled: {ActorUser},
	},
	StatusTakeover: {
		StatusDoing:     {ActorUser},
		StatusPaused:    {ActorUser},
		StatusDone:      {ActorUser},
		StatusCancelled: {ActorUser},
	},
	StatusPaused: {
		StatusTodo:      {ActorUser},
		StatusDoing:     {ActorUser},
		StatusDone:      {ActorUser},
		StatusCancelled: {ActorUser},
	},
	// A split errand follows its parts (Store.rollUp): it is done once they
	// have all closed and one of them is done, cancelled once they were all
	// cancelled. Whoever closed the last part closes it. The user may cancel
	// it outright, which cancels the parts still open.
	StatusSplit: {
		StatusDone:      {ActorUser, ActorAgent, ActorRunner, ActorDispatcher, ActorSync},
		StatusCancelled: {ActorUser, ActorAgent, ActorRunner, ActorDispatcher, ActorSync},
	},
	StatusDone: {
		StatusTodo: {ActorUser},
		// Reopening a part reopens the errand it was split from.
		StatusSplit: {ActorUser},
	},
	StatusCancelled: {
		StatusSplit: {ActorUser},
	},
}

// CanTransition reports whether actor may move e to the target status.
func CanTransition(e *Errand, to Status, actor Actor) error {
	if !to.Valid() {
		return fmt.Errorf("%w: unknown status %q", ErrInvalid, to)
	}
	if e.Status == to {
		return fmt.Errorf("%w: errand is already %s", ErrTransition, to)
	}
	allowed := false
	for _, a := range transitions[e.Status][to] {
		if a == actor {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("%w: %s cannot move an errand from %s to %s", ErrTransition, actor, e.Status, to)
	}
	return checkGuards(e, to)
}

// checkGuards enforces the conditions a transition needs beyond the table.
func checkGuards(e *Errand, to Status) error {
	switch to {
	case StatusTodo:
		// No project, no work: every route into the queue needs an owner.
		if !e.Assigned() {
			return fmt.Errorf("%w: assign a project and a team before queueing the errand", ErrTransition)
		}
	case StatusDoing:
		// Users only resume work that already has a session; starting a
		// session is the Runner's job.
		if e.Status != StatusTodo && e.SessionID == "" {
			return fmt.Errorf("%w: the errand has not started yet; move it to todo instead", ErrTransition)
		}
	case StatusInbox:
		if e.Status == StatusWaitingUser && e.SessionID != "" {
			return fmt.Errorf("%w: the errand has already started; resume it instead", ErrTransition)
		}
	}
	return nil
}

// ReplyTarget is where a user reply to a waiting_user errand sends it: back
// to work when it has a session, otherwise back to triage.
func ReplyTarget(e *Errand) Status {
	if e.SessionID != "" {
		return StatusDoing
	}
	return StatusInbox
}

// ResumeTarget is where resuming a paused errand sends it.
func ResumeTarget(e *Errand) Status {
	if e.SessionID != "" {
		return StatusDoing
	}
	return StatusTodo
}
