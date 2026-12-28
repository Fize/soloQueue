// Package harness runs L2 turns on coding agents installed on this machine
// (Claude Code, Codex, Pi, OpenCode, Antigravity CLI, CodeBuddy Code and others that speak ACP) instead of SoloQueue's own model loop. A harness owns its
// context, tools and compaction; SoloQueue starts the program, sends prompts
// and records what it reports.
//
// The package knows nothing about sessions, agents or the database, so every
// driver stays a plain protocol translation.
package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Harness ids, as used in agent files and settings.yaml.
const (
	Claude    = "claude" // Claude Code
	Codex     = "codex"
	Pi        = "pi"
	OpenCode  = "opencode"
	Agy       = "agy"       // Antigravity CLI
	CodeBuddy = "codebuddy" // CodeBuddy Code
)

// Ref is the harness a team leader selects. An empty ID is the native engine.
// Model and Effort use the harness's own names; empty means its default.
type Ref struct {
	ID     string `yaml:"id" json:"id"`
	Model  string `yaml:"model,omitempty" json:"model,omitempty"`
	Effort string `yaml:"effort,omitempty" json:"effort,omitempty"`
	// WorksWithTeams says whether this team and the other teams see each other
	// and may delegate to each other, in both directions. Unset means yes. The
	// assistant reaches every team regardless.
	WorksWithTeams *bool `yaml:"cross_team,omitempty" json:"cross_team,omitempty"`
}

// CrossTeam reports whether the team and other teams see each other. A team on
// the native engine always takes part.
func (r *Ref) CrossTeam() bool {
	return r == nil || r.WorksWithTeams == nil || *r.WorksWithTeams
}

// Program is where the settings say a harness is found.
type Program struct {
	Path string // executable; empty looks it up
	// Command starts a harness the user added: a program and its arguments that
	// speak the Agent Client Protocol. The built-in harnesses do not use it.
	Command []string
}

// Enabled reports whether r selects a harness.
func (r *Ref) Enabled() bool { return r != nil && strings.TrimSpace(r.ID) != "" }

// Clone returns an independent copy, or nil when r selects nothing.
func (r *Ref) Clone() *Ref {
	if !r.Enabled() {
		return nil
	}
	c := Ref{ID: strings.ToLower(strings.TrimSpace(r.ID)), Model: strings.TrimSpace(r.Model), Effort: strings.TrimSpace(r.Effort)}
	if !r.CrossTeam() {
		off := false
		c.WorksWithTeams = &off
	}
	return &c
}

// DisplayName returns the user-facing name of a harness id.
func DisplayName(id string) string {
	switch id {
	case Claude:
		return "Claude Code"
	case Codex:
		return "Codex"
	case Pi:
		return "Pi"
	case OpenCode:
		return "OpenCode"
	case Agy:
		return "Antigravity CLI"
	case CodeBuddy:
		return "CodeBuddy Code"
	}
	return id
}

// SessionSpec describes the external conversation to open. Two equal specs
// (ignoring ResumeID) may share a running process.
type SessionSpec struct {
	Path         string // executable; empty looks the default name up on PATH
	WorkDir      string
	SystemPrompt string // appended to the harness's own prompt
	Model        string
	Effort       string
	ResumeID     string // external session to continue; empty starts a new one
	// Ephemeral keeps no record of the session, so it can never be resumed.
	Ephemeral bool
	// Tools offers SoloQueue's own tools; the zero value offers none.
	Tools ToolServer
}

// ToolServerName is the MCP server name under which SoloQueue's tools appear.
const ToolServerName = "soloqueue"

// ToolTimeout is how long a harness must wait for one of these tools. Only a
// delegation takes this long; the bridge limits the others itself.
const ToolTimeout = 2 * time.Hour

// ToolServer is the stdio MCP server a harness starts for SoloQueue's tools.
// EnvValue holds a secret and must not appear on a command line.
type ToolServer struct {
	Command, Arg      string
	EnvName, EnvValue string
}

// Enabled reports whether there is a server to start.
func (t ToolServer) Enabled() bool { return t.Command != "" }

func (s SessionSpec) compatible(other SessionSpec) bool {
	s.ResumeID, other.ResumeID = "", ""
	return s == other
}

// Image is one base64-encoded picture attached to a prompt.
type Image struct {
	Data     string
	MimeType string
}

// Input is one user message.
type Input struct {
	Text   string
	Images []Image
}

// Usage is what one model call consumed, as reported by the harness.
type Usage struct {
	InputTokens  int // whole prompt, cached part included
	CachedTokens int
	OutputTokens int
	// CacheUnknown means the harness does not tell CachedTokens.
	CacheUnknown bool
}

// EventKind classifies an Event.
type EventKind int

const (
	// EventSession reports the external session id (Text).
	EventSession EventKind = iota
	// EventStep opens a new model message; what follows is a new step.
	EventStep
	// EventText and EventThinking carry increments of the current message.
	EventText
	EventThinking
	// EventToolStart carries CallID, Name and Args (JSON).
	EventToolStart
	// EventToolEnd carries CallID, Text (the result) and Failed.
	EventToolEnd
	// EventUsage carries the usage of the current step.
	EventUsage
	// EventActivity is progress with nothing to show, e.g. a subagent's work.
	EventActivity
)

// Event is one observation of a running turn.
type Event struct {
	Kind   EventKind
	Text   string
	CallID string
	Name   string
	Args   string
	Failed bool
	Usage  Usage
}

// Result summarizes a finished turn.
type Result struct {
	// ContextWindow is the model's window as reported by the harness, or 0.
	ContextWindow int
}

// Driver starts or resumes conversations of one harness.
type Driver interface {
	// Open starts the program. It returns ErrResumeRejected when ResumeID is
	// definitely unknown to the harness.
	Open(ctx context.Context, spec SessionSpec, procs *Processes) (Conversation, error)
	// Check starts the program at path (see SessionSpec.Path), asks which
	// models it offers and ends it. It sends no prompt and leaves no session. A
	// missing login is a NotLoggedInError.
	Check(ctx context.Context, path string, procs *Processes) ([]Model, error)
}

// Model is one model a harness offers.
type Model struct {
	ID          string   `json:"id"` // as Ref.Model takes it
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Current     bool     `json:"current,omitempty"`
	Efforts     []string `json:"efforts"` // nil until probed, empty when no levels are offered
}

// Conversation is one running harness process holding one external session.
// Prompt calls must not overlap.
type Conversation interface {
	// Prompt runs one turn and blocks until it ends. sink is never called
	// after Prompt returned. When ctx ends, Prompt interrupts the harness; the
	// conversation is then either idle again or no longer Alive.
	Prompt(ctx context.Context, in Input, sink func(Event)) (Result, error)
	// Alive reports whether another Prompt can be sent.
	Alive() bool
	// Close ends the program and everything it started.
	Close()
}

// ErrResumeRejected means the harness does not know the session to resume.
// Network, rate-limit and login failures are never reported this way.
var ErrResumeRejected = errors.New("harness: session to resume was not found")

// NotInstalledError reports a missing executable.
type NotInstalledError struct{ ID, Path string }

func (e *NotInstalledError) Error() string {
	where := "on the PATH of the SoloQueue service"
	if e.Path != "" {
		where = "at " + e.Path
	}
	return fmt.Sprintf("%s was not found %s. Install it, or set its path in Settings > Local Engines.", DisplayName(e.ID), where)
}

// NotLoggedInError reports a harness without a usable login.
type NotLoggedInError struct{ ID, Command, Detail string }

func (e *NotLoggedInError) Error() string {
	if e.Command == "" {
		return fmt.Sprintf("%s is not logged in. Sign in with it in a terminal, then send the message again. (%s)", DisplayName(e.ID), e.Detail)
	}
	return fmt.Sprintf("%s is not logged in. Run `%s` in a terminal, then send the message again. (%s)", DisplayName(e.ID), e.Command, e.Detail)
}

// HistoryMessage is one earlier message shown in the conversation.
type HistoryMessage struct {
	User bool
	Text string
}

// Turn is what the agent asks an Engine to run.
type Turn struct {
	Input Input
	// History is the visible conversation before Input. The harness normally
	// remembers it; it is only sent when a new external session has to
	// continue an existing conversation.
	History []HistoryMessage
}

// Engine runs the turns of one SoloQueue conversation on a harness.
type Engine interface {
	// Name is the user-facing name of the harness.
	Name() string
	// Ref is the harness with the model and effort it was given.
	Ref() Ref
	// RunTurn blocks until the turn ends or ctx is cancelled. After it
	// returned, sink is no longer called.
	RunTurn(ctx context.Context, turn Turn, sink func(Event)) (Result, error)
}
