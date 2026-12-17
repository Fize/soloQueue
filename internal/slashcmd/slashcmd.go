// Package slashcmd is the single place where user slash commands are parsed,
// registered, enabled per channel and executed. Ingress points (Web Console
// WebSocket, QQ, and the shared channel TextBridge) convert a message into a
// Request and act on the Result; they never parse commands themselves.
//
// Interception rules (see docs/zh/slash-commands.md):
//
//	R1 the trimmed text starts with '/'
//	R2 the text is a single line
//	R3 the message has no attachments
//	R4 the command name (up to the first whitespace) is registered
//	R5 the name is followed by nothing or by whitespace and arguments
//
// A message matching R1–R5 is always answered by the system, never forwarded
// to the LLM. "//name ..." (a registered name after a doubled slash) is the
// escape form: one slash is removed and the text goes to the LLM. Everything
// else passes through unchanged, which is how "/skill-name" reaches the LLM.
package slashcmd

import (
	"context"
	"sort"
	"strings"
	"time"
)

// Channel names an interactive ingress.
type Channel string

const (
	ChannelWeb      Channel = "web"
	ChannelQQ       Channel = "qq"
	ChannelWeChat   Channel = "wechat"
	ChannelWeCom    Channel = "wecom"
	ChannelTelegram Channel = "telegram"
)

// Kind tells the ingress what to do with a message.
type Kind int

const (
	// PassThrough sends Result.Text to the LLM (it may be the escape-rewritten text).
	PassThrough Kind = iota
	// Reply sends Result.Text back to the user; nothing reaches the LLM.
	Reply
	// Substitute sends Result.Text to the LLM in place of the command (/init).
	Substitute
	// Control asks the ingress to run Result.Control through the session's
	// control path. Only returned when the Target has no direct handler.
	Control
)

// ControlOp is a session state operation that must be serialized with turns.
type ControlOp string

const (
	ControlClear   ControlOp = "clear"
	ControlCompact ControlOp = "compact"
)

// Result is the outcome of Handle.
type Result struct {
	Kind    Kind
	Text    string
	Command string // canonical command name when the message was intercepted
	Control ControlOp
}

// Request is one inbound user message.
type Request struct {
	Channel        Channel
	Text           string
	HasAttachments bool
	// UserID is the channel-level user identifier, shown by /myid.
	UserID string
	// Scope identifies the caller for /cancel numbering: the same session and
	// owner reuse the most recent listing.
	Scope  string
	Target Target
}

// Target is the session-side capability set bound to one caller. A nil field
// means the capability is unavailable for that caller.
type Target struct {
	Version string
	Clear   func(ctx context.Context) (string, error)
	Compact func(ctx context.Context) (string, error)
	Model   func(arg string) string
	// InitPrompt returns the LLM prompt for /init, or an error explaining why
	// this session cannot run it.
	InitPrompt func() (string, error)
	// Work lists the running work this caller may cancel.
	Work func() Work
	// Cancel cancels one item previously returned by Work.
	Cancel func(ctx context.Context, item WorkItem) error
	// CancelCurrent is the legacy fallback used when Work is unavailable.
	CancelCurrent func() error
}

// WorkKind classifies a cancellable item.
type WorkKind string

const (
	WorkRun      WorkKind = "run"
	WorkDelegate WorkKind = "delegate"
	WorkPeerHelp WorkKind = "peer_help"
)

// WorkItem is one running turn or delegation. Items are listed depth-first:
// a delegation follows its parent with Depth+1.
type WorkItem struct {
	Kind       WorkKind
	ID         string
	RequestID  string
	Depth      int
	Executor   string
	TaskName   string
	Preview    string
	StartedAt  time.Time
	Cancelling bool
}

// Work is the caller's view of running work.
type Work struct {
	Items []WorkItem
	// Others counts running turns that belong to other callers.
	Others int
}

// Spec is a registered command.
type Spec struct {
	Name    string
	Aliases []string
	Usage   string
	Summary string
	run     func(ctx context.Context, d *Dispatcher, req Request, args []string) Result
}

var registry = map[string]*Spec{}
var aliases = map[string]string{}

func register(s *Spec) {
	registry[s.Name] = s
	aliases[s.Name] = s.Name
	for _, a := range s.Aliases {
		aliases[a] = s.Name
	}
}

// Lookup resolves a command name or alias (without the leading slash).
func Lookup(name string) (*Spec, bool) {
	canonical, ok := aliases[strings.ToLower(name)]
	if !ok {
		return nil, false
	}
	return registry[canonical], true
}

// Commands returns the commands enabled on ch, in display order.
func Commands(ch Channel) []Spec {
	out := make([]Spec, 0, len(registry))
	for _, s := range registry {
		if Enabled(s.Name, ch) {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return order(out[i].Name) < order(out[j].Name) })
	return out
}

var displayOrder = []string{"help", "cancel", "clear", "compact", "model", "init", "version", "myid"}

func order(name string) int {
	for i, n := range displayOrder {
		if n == name {
			return i
		}
	}
	return len(displayOrder)
}

// parsed is a message that satisfies R1–R5.
type parsed struct {
	spec *Spec
	args []string
}

// parse applies R1–R5. escaped reports a "//name" message and returns the
// text with one slash removed.
func parse(text string, hasAttachments bool) (p parsed, ok bool, escaped string) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, "\r\n") {
		return parsed{}, false, ""
	}
	if strings.HasPrefix(trimmed, "//") {
		if _, known := commandName(trimmed[2:]); known {
			return parsed{}, false, strings.Replace(text, "//", "/", 1)
		}
		return parsed{}, false, ""
	}
	if hasAttachments {
		return parsed{}, false, ""
	}
	spec, known := commandName(trimmed[1:])
	if !known {
		return parsed{}, false, ""
	}
	fields := strings.Fields(trimmed[1:])
	return parsed{spec: spec, args: fields[1:]}, true, ""
}

func commandName(rest string) (*Spec, bool) {
	name := rest
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		name = rest[:i]
	}
	if name == "" {
		return nil, false
	}
	return Lookup(name)
}

// IsCommand reports whether text would be intercepted as a command when sent
// without attachments. Buffers and queues use it to keep commands immediate.
func IsCommand(text string) bool {
	_, ok, _ := parse(text, false)
	return ok
}

// Handle is the shared entry point.
func Handle(ctx context.Context, req Request) Result { return std.Handle(ctx, req) }

var std = NewDispatcher()

// Dispatcher executes commands and keeps per-caller /cancel listings.
type Dispatcher struct {
	listings *listingCache
}

// NewDispatcher returns an isolated dispatcher (tests use their own).
func NewDispatcher() *Dispatcher {
	return &Dispatcher{listings: newListingCache(listingTTL)}
}

// Handle applies the interception rules and runs a matched command.
func (d *Dispatcher) Handle(ctx context.Context, req Request) Result {
	p, ok, escaped := parse(req.Text, req.HasAttachments)
	if escaped != "" {
		return Result{Kind: PassThrough, Text: escaped}
	}
	if !ok {
		return Result{Kind: PassThrough, Text: req.Text}
	}
	name := "/" + p.spec.Name
	if !Enabled(p.spec.Name, req.Channel) {
		return Result{Kind: Reply, Command: p.spec.Name, Text: name + " is not available on this channel."}
	}
	res := p.spec.run(ctx, d, req, p.args)
	res.Command = p.spec.Name
	return res
}

func reply(text string) Result { return Result{Kind: Reply, Text: text} }

func usage(s *Spec) Result { return reply("Usage: " + s.Usage) }

// Name returns the canonical name of the command text would trigger when sent
// without attachments.
func Name(text string) (string, bool) {
	p, ok, _ := parse(text, false)
	if !ok {
		return "", false
	}
	return p.spec.Name, true
}
