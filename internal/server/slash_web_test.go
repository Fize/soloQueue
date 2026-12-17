package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/memory/timeline"
	"github.com/xiaobaitu/soloqueue/internal/runwatch"
	"github.com/xiaobaitu/soloqueue/internal/session"
	"github.com/xiaobaitu/soloqueue/internal/transcript"
)

func drainCommandResults(t *testing.T, c *Client) []string {
	t.Helper()
	var out []string
	for len(c.send) > 0 {
		var msg WSMessage
		if err := json.Unmarshal(<-c.send, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.Type == "command_result" {
			out = append(out, msg.Content)
		}
	}
	return out
}

func TestWebSlashCancelListsAndCancelsOwnRunOnly(t *testing.T) {
	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false), logger.WithFile(false))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	compactor := &serverBlockingCompactor{started: make(chan struct{})}
	cw := ctxwin.NewContextWindow(1048576, 2000, 0, ctxwin.NewTokenizer(), ctxwin.WithCompactor(compactor))
	cw.Push(ctxwin.RoleSystem, "system")
	cw.Push(ctxwin.RoleUser, "old")
	a := agent.NewAgent(agent.Definition{Name: "test-agent"}, &agenttest.FakeLLM{}, log, agent.WithAgentWorkDir(workDir))
	if err := a.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	factory := func(context.Context, string) (*agent.Agent, *ctxwin.ContextWindow, *timeline.Writer, error) {
		return a, cw, nil, nil
	}
	mgr := session.NewSessionManager(factory, log)
	watchdog := runwatch.NewManager(runwatch.Policy{ScanInterval: time.Hour, RootIdle: time.Hour})
	defer watchdog.Close()
	mgr.SetRunWatch(watchdog)
	if _, err := mgr.Init(context.Background(), "default"); err != nil {
		t.Fatal(err)
	}
	defer mgr.Shutdown(time.Second)
	mux := NewMux(workDir, log, WithSessionManager(mgr), WithRuntimeMetrics(&RuntimeMetrics{}))
	defer mux.Close()
	hub := NewHub(mux)
	owner := newClient(hub, nil)
	other := newClient(hub, nil)
	if owner.ownerID == other.ownerID {
		t.Skip("clients share an owner identity")
	}
	mark := transcriptMark(t, mgr.Session())

	hub.handleChatSend(owner, &ClientMessage{Type: "chat_send", RequestID: "compact-request", SessionID: "l1", Prompt: "/compact"})
	select {
	case <-compactor.started:
	case <-time.After(time.Second):
		t.Fatal("web compact did not start")
	}
	drainCommandResults(t, owner)

	hub.handleChatSend(other, &ClientMessage{Type: "chat_send", RequestID: "other-list", SessionID: "l1", Prompt: "/cancel"})
	got := drainCommandResults(t, other)
	if len(got) != 1 || !strings.Contains(got[0], "No running tasks") || !strings.Contains(got[0], "1 task(s) started elsewhere") {
		t.Fatalf("other client listing = %q", got)
	}
	hub.handleChatSend(other, &ClientMessage{Type: "chat_send", RequestID: "other-cancel", SessionID: "l1", Prompt: "/cancel all"})
	drainCommandResults(t, other)

	hub.handleChatSend(owner, &ClientMessage{Type: "chat_send", RequestID: "owner-list", SessionID: "l1", Prompt: "/cancel"})
	got = drainCommandResults(t, owner)
	if len(got) != 1 || !strings.Contains(got[0], "1. [r-") || !strings.Contains(got[0], `"/compact"`) {
		t.Fatalf("owner listing = %q", got)
	}
	hub.handleChatSend(owner, &ClientMessage{Type: "chat_send", RequestID: "owner-cancel", SessionID: "l1", Prompt: "/cancel 1"})
	got = drainCommandResults(t, owner)
	if len(got) != 1 || !strings.Contains(got[0], "cancellation requested") {
		t.Fatalf("owner cancel = %q", got)
	}
	waitSessionFrame(t, mgr.Session(), mark, transcript.KindRequestEnd, "compact-request", 2*time.Second)
	if _, err := hub.requests.Validate("l1", "compact-request"); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("compact request remained active after cancellation: %v", err)
	}
}

func TestWebSlashInitRequiresL2ProjectSession(t *testing.T) {
	workDir := t.TempDir()
	log, err := logger.System(workDir, logger.WithConsole(false), logger.WithFile(false))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	mux := NewMux(workDir, log)
	defer mux.Close()
	hub := NewHub(mux)
	client := newClient(hub, nil)
	sess := &session.Session{}
	target := hub.webSlashTarget(client, "l1", sess)
	if _, err := target.InitPrompt(); err == nil {
		t.Fatal("/init must be refused outside an L2 project session")
	}
}
