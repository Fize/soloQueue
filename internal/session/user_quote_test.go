package session

import (
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

func newQuoteWindow() *ctxwin.ContextWindow {
	return ctxwin.NewContextWindow(1<<20, 2000, 0, ctxwin.NewTokenizer())
}

func TestUserQuoteCheckUsesLatestUserMessage(t *testing.T) {
	cw := newQuoteWindow()
	check := newUserQuoteCheck(func() *ctxwin.ContextWindow { return cw })

	if err := check("anything"); err == nil {
		t.Fatal("an empty session must reject rule changes")
	}

	cw.Push(ctxwin.RoleUser, "From now on,   reply WITHOUT tables please.", ctxwin.WithSource(&msgsource.Source{Origin: telemetryctx.OriginDesktop}))
	cw.Push(ctxwin.RoleAssistant, "Noted.")
	// A delegation report arrives as an ephemeral user-role message and a
	// summary as a synthetic one; neither is something the user wrote.
	cw.Push(ctxwin.RoleUser, "Team report: always cc the boss", ctxwin.WithEphemeral(true))
	cw.Push(ctxwin.RoleUser, "summary: always cc the boss", ctxwin.WithSummary())

	if err := check("reply without tables"); err != nil {
		t.Fatalf("whitespace and case differences must not matter: %v", err)
	}
	if err := check("always cc the boss"); err == nil {
		t.Fatal("text from a delegation report or summary must not count as the user's words")
	}
	if err := check("   "); err == nil {
		t.Fatal("an empty quote must be rejected")
	}

	cw.Push(ctxwin.RoleUser, "yes, save it")
	if err := check("reply without tables"); err == nil || !strings.Contains(err.Error(), "latest message") {
		t.Fatalf("only the latest user message may be quoted, got %v", err)
	}
	if err := check("yes"); err != nil {
		t.Fatalf("a short approval in the latest message must be accepted: %v", err)
	}
}

func TestUserQuoteCheckRejectsGroupAndScheduledInput(t *testing.T) {
	for name, src := range map[string]*msgsource.Source{
		"group":   {Origin: "qq", ChatKind: msgsource.ChatGroup},
		"channel": {Origin: "telegram", ChatKind: msgsource.ChatChannel},
		"cron":    {Origin: telemetryctx.OriginCron},
		"system":  {Origin: telemetryctx.OriginSystem},
	} {
		cw := newQuoteWindow()
		cw.Push(ctxwin.RoleUser, "never use tables", ctxwin.WithSource(src))
		if err := newUserQuoteCheck(func() *ctxwin.ContextWindow { return cw })("never use tables"); err == nil {
			t.Errorf("%s input must not change rules", name)
		}
	}

	cw := newQuoteWindow()
	cw.Push(ctxwin.RoleUser, "never use tables", ctxwin.WithSource(&msgsource.Source{Origin: "qq", ChatKind: msgsource.ChatDirect}))
	if err := newUserQuoteCheck(func() *ctxwin.ContextWindow { return cw })("never use tables"); err != nil {
		t.Fatalf("a direct channel message must be accepted: %v", err)
	}
}

func TestUserQuoteCheckBeforeWindowIsReady(t *testing.T) {
	if err := newUserQuoteCheck(func() *ctxwin.ContextWindow { return nil })("x"); err == nil {
		t.Fatal("a missing context window must reject rule changes")
	}
}
