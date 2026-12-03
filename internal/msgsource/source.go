// Package msgsource describes where a user message came from (Web Console,
// a messaging channel, a scheduled task, ...). It is presentation metadata:
// it is persisted with the message and shown in the UI, but never sent to the
// LLM. The package is a leaf so every layer can carry the value.
package msgsource

import "context"

// ChatKind is the conversation shape on the originating platform.
type ChatKind string

const (
	ChatDirect  ChatKind = "direct"
	ChatGroup   ChatKind = "group"
	ChatChannel ChatKind = "channel"
)

// Source identifies the origin of one user message. Origin uses the telemetry
// origin vocabulary (desktop, api, cron, system, qq, wechat, wecom, telegram).
// Platform user and chat identifiers are deliberately absent: only display
// names are kept.
type Source struct {
	Origin     string   `json:"origin"`
	ChatKind   ChatKind `json:"chat_kind,omitempty"`
	ChatTitle  string   `json:"chat_title,omitempty"`
	SenderName string   `json:"sender_name,omitempty"`
}

// Clone returns an independent copy (nil-safe).
func (s *Source) Clone() *Source {
	if s == nil {
		return nil
	}
	c := *s
	return &c
}

type ctxKey struct{}

// WithContext attaches src to ctx.
func WithContext(ctx context.Context, src Source) context.Context {
	return context.WithValue(ctx, ctxKey{}, src)
}

// FromContext returns the source attached by WithContext.
func FromContext(ctx context.Context) (Source, bool) {
	src, ok := ctx.Value(ctxKey{}).(Source)
	return src, ok
}
