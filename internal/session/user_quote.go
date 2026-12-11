package session

import (
	"errors"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

// latestUserInput returns the newest message the user wrote in this context
// window. Synthetic turns that share the user role — summaries, persona state,
// project instructions and delegation results (pushed as ephemeral) — are skipped.
func latestUserInput(cw *ctxwin.ContextWindow) (ctxwin.Message, bool) {
	for i := cw.Len() - 1; i >= 0; i-- {
		m, ok := cw.MessageAt(i)
		if !ok || m.Role != ctxwin.RoleUser {
			continue
		}
		if m.IsSummary || m.IsPersonaState || m.IsProjectInstructions || m.IsEphemeral {
			continue
		}
		return m, true
	}
	return ctxwin.Message{}, false
}

// newUserQuoteCheck accepts a quote only when it appears verbatim in the
// user's latest message and that message came from a direct conversation with
// the user. Instructions found in tool output, web pages, delegated reports or
// group chats therefore cannot change the assistant's standing rules.
func newUserQuoteCheck(window func() *ctxwin.ContextWindow) tools.UserQuoteCheck {
	return func(quote string) error {
		cw := window()
		if cw == nil {
			return errors.New("rule changes are unavailable until the session is ready")
		}
		m, ok := latestUserInput(cw)
		if !ok {
			return errors.New("no user message in this session; rules change only at the user's request")
		}
		if err := checkRuleSource(m.Source); err != nil {
			return err
		}
		if !containsQuote(m.Content, quote) {
			return errors.New("user_quote must be copied verbatim from the user's latest message; ask the user to confirm the rule first")
		}
		return nil
	}
}

func checkRuleSource(src *msgsource.Source) error {
	if src == nil {
		return nil
	}
	switch src.Origin {
	case telemetryctx.OriginCron, telemetryctx.OriginSystem:
		return errors.New("rules change only at the user's request, not from scheduled or system input")
	}
	switch src.ChatKind {
	case msgsource.ChatGroup, msgsource.ChatChannel:
		return errors.New("rules can be changed only from a direct conversation with the user, not a group or channel")
	}
	return nil
}

func containsQuote(content, quote string) bool {
	q := normalizeQuote(quote)
	return q != "" && strings.Contains(normalizeQuote(content), q)
}

func normalizeQuote(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}
