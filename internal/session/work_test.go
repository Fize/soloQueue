package session

import (
	"context"
	"strings"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/agent"
	"github.com/xiaobaitu/soloqueue/internal/agent/agenttest"
	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/dispatch"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/slashcmd"
)

// A prompt that looks like a command is ordinary input unless an ingress
// marked it as a control operation: cron, errand and delegation text never
// clears or compacts a session.
func TestAskStreamDoesNotParseCommandText(t *testing.T) {
	for _, prompt := range []string{"/compact", "/clear", "/help", "/init"} {
		t.Run(prompt, func(t *testing.T) {
			var seen []string
			fake := &agenttest.FakeLLM{Responses: []string{"ok"}, Hook: func(req agent.LLMRequest) {
				for _, m := range req.Messages {
					seen = append(seen, m.Content)
				}
			}}
			a := startAgent(t, fake)
			s := NewSession("plain", "default", a, ctxwin.NewContextWindow(100000, 1000, 0, ctxwin.NewTokenizer()), nil, newTestLog(t))
			out, err := s.AskStream(context.Background(), prompt)
			if err != nil {
				t.Fatal(err)
			}
			for range out {
			}
			found := false
			for _, c := range seen {
				if strings.Contains(c, prompt) {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s did not reach the model; saw %q", prompt, seen)
			}
		})
	}
}

func TestWorkListsOnlyOwnedRunsWithDelegationTree(t *testing.T) {
	s := NewSession("work", "default", &agent.Agent{}, ctxwin.NewContextWindow(10000, 1000, 0, ctxwin.NewTokenizer()), nil, newTestLog(t))
	mgr, err := dispatch.NewManager(t.TempDir(), "work")
	if err != nil {
		t.Fatal(err)
	}
	s.dispatchManager = mgr

	mine := channel.ContextWithChatMeta(context.Background(), channel.ChatMeta{Channel: "wechat", UserID: "me"})
	mine = telemetry.WithTelemetryMetadata(mine, telemetry.Metadata{RequestID: "req-mine"})
	theirs := telemetry.WithTelemetryMetadata(context.Background(), telemetry.Metadata{RequestID: "req-web", OwnerID: "browser"})
	var cancelled []string
	s.registerActiveCancel("run-mine", func(error) { cancelled = append(cancelled, "run-mine") })
	s.describeActiveRun(mine, "run-mine", "refactor the login flow\nwith details")
	s.registerActiveCancel("run-web", func(error) {})
	s.describeActiveRun(theirs, "run-web", "web question")
	t.Cleanup(func() {
		s.unregisterActiveCancel("run-mine")
		s.unregisterActiveCancel("run-web")
	})

	parent, err := mgr.Begin(dispatch.BeginInput{RequestID: "req-mine", TaskName: "coding", Task: "t", Requester: "leader", Executor: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := mgr.Begin(dispatch.BeginInput{RequestID: "req-mine", Kind: dispatch.KindPeerHelp, TaskName: "review", Task: "t", Requester: "backend", Executor: "reviewer", RootID: parent.Record.ID, ParentID: parent.Record.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Begin(dispatch.BeginInput{RequestID: "req-web", TaskName: "other", Task: "t", Requester: "leader", Executor: "frontend"}); err != nil {
		t.Fatal(err)
	}

	owner := RunOwner(mine)
	work := s.Work(func(_, runOwner string) bool { return runOwner == owner })
	if work.Others != 1 || len(work.Items) != 3 {
		t.Fatalf("work=%+v", work)
	}
	run, del, help := work.Items[0], work.Items[1], work.Items[2]
	if run.Kind != slashcmd.WorkRun || run.ID != "run-mine" || run.Preview != "refactor the login flow" || run.RequestID != "req-mine" {
		t.Fatalf("run=%+v", run)
	}
	if del.ID != parent.Record.ID || del.Depth != 1 || del.Executor != "backend" {
		t.Fatalf("delegate=%+v", del)
	}
	if help.ID != child.Record.ID || help.Depth != 2 || help.Kind != slashcmd.WorkPeerHelp {
		t.Fatalf("help=%+v", help)
	}

	if err := s.CancelDispatch(help.ID, "test"); err == nil {
		t.Fatal("dispatch without a live cancel boundary must report an error")
	}
	called := false
	if err := mgr.RegisterCancel(child.Record.ID, func(error) { called = true }); err != nil {
		t.Fatal(err)
	}
	if err := s.CancelDispatch(child.Record.ID, "test"); err != nil || !called {
		t.Fatalf("cancel dispatch err=%v called=%v", err, called)
	}
	if got := s.Work(func(_, o string) bool { return o == owner }).Items[2]; !got.Cancelling {
		t.Fatalf("cancelled delegation not marked: %+v", got)
	}
	if len(cancelled) != 0 {
		t.Fatal("cancelling a delegation touched its run")
	}
}
