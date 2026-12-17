package slashcmd

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParseRules(t *testing.T) {
	for _, tc := range []struct {
		name, text  string
		attachments bool
		wantKind    Kind
		wantText    string
	}{
		{"plain command", "/version", false, Reply, ""},
		{"surrounding space and case", "  /VERSION  ", false, Reply, ""},
		{"alias", "/?", false, Reply, ""},
		{"multi-line", "/version\nplease", false, PassThrough, "/version\nplease"},
		{"text before slash", "please /version", false, PassThrough, "please /version"},
		{"attachments", "/version", true, PassThrough, "/version"},
		{"unknown command (skill)", "/brand-identity-design make a logo", false, PassThrough, "/brand-identity-design make a logo"},
		{"name prefix is not a command", "/versionx", false, PassThrough, "/versionx"},
		{"escape", "//clear what does it do?", false, PassThrough, "/clear what does it do?"},
		{"escape with attachments", "//version", true, PassThrough, "/version"},
		{"code comment is untouched", "// TODO fix", false, PassThrough, "// TODO fix"},
		{"double slash unknown is untouched", "//foo", false, PassThrough, "//foo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := NewDispatcher().Handle(context.Background(), Request{Channel: ChannelQQ, Text: tc.text, HasAttachments: tc.attachments})
			if res.Kind != tc.wantKind {
				t.Fatalf("kind=%v want %v (%+v)", res.Kind, tc.wantKind, res)
			}
			if tc.wantKind == PassThrough && res.Text != tc.wantText {
				t.Fatalf("text=%q want %q", res.Text, tc.wantText)
			}
		})
	}
}

func TestIsCommand(t *testing.T) {
	if !IsCommand("/model p:m high") || !IsCommand("/cancel 1") || IsCommand("/skill-x") || IsCommand("//clear") {
		t.Fatal("IsCommand disagrees with parse rules")
	}
}

func TestDisabledCommandIsRepliedNotForwarded(t *testing.T) {
	res := NewDispatcher().Handle(context.Background(), Request{Channel: ChannelWeb, Text: "/myid", UserID: "u"})
	if res.Kind != Reply || !strings.Contains(res.Text, "not available") {
		t.Fatalf("res=%+v", res)
	}
	res = NewDispatcher().Handle(context.Background(), Request{Channel: ChannelWeChat, Text: "/openid", UserID: "u1"})
	if res.Kind != Reply || !strings.Contains(res.Text, "u1") || res.Command != "myid" {
		t.Fatalf("res=%+v", res)
	}
}

func TestHelpMatchesPolicy(t *testing.T) {
	for _, ch := range []Channel{ChannelWeb, ChannelQQ, ChannelWeChat, ChannelWeCom, ChannelTelegram} {
		help := HelpText(ch)
		for name := range registry {
			listed := strings.Contains(help, "`/"+name+"`")
			if listed != Enabled(name, ch) {
				t.Fatalf("%s on %s: listed=%v enabled=%v", name, ch, listed, Enabled(name, ch))
			}
		}
		if strings.Contains(help, "/l0") {
			t.Fatal("removed routing-level commands still listed")
		}
	}
}

func TestControlFallsBackToIngressWhenNoHandler(t *testing.T) {
	res := NewDispatcher().Handle(context.Background(), Request{Channel: ChannelWeb, Text: "/compact"})
	if res.Kind != Control || res.Control != ControlCompact {
		t.Fatalf("res=%+v", res)
	}
	called := false
	res = NewDispatcher().Handle(context.Background(), Request{Channel: ChannelQQ, Text: "/clear", Target: Target{
		Clear: func(context.Context) (string, error) { called = true; return "cleared", nil },
	}})
	if !called || res.Kind != Reply || res.Text != "cleared" {
		t.Fatalf("res=%+v", res)
	}
	res = NewDispatcher().Handle(context.Background(), Request{Channel: ChannelQQ, Text: "/clear now"})
	if res.Kind != Reply || !strings.HasPrefix(res.Text, "Usage:") {
		t.Fatalf("bad args res=%+v", res)
	}
}

func TestInitAndModel(t *testing.T) {
	d := NewDispatcher()
	res := d.Handle(context.Background(), Request{Channel: ChannelQQ, Text: "/init"})
	if res.Kind != Reply {
		t.Fatalf("init without capability: %+v", res)
	}
	res = d.Handle(context.Background(), Request{Channel: ChannelQQ, Text: "/init", Target: Target{InitPrompt: func() (string, error) { return "explore", nil }}})
	if res.Kind != Substitute || res.Text != "explore" {
		t.Fatalf("init: %+v", res)
	}
	res = d.Handle(context.Background(), Request{Channel: ChannelQQ, Text: "/init", Target: Target{InitPrompt: func() (string, error) { return "", errors.New("no project directory") }}})
	if res.Kind != Reply || res.Text != "no project directory" {
		t.Fatalf("init err: %+v", res)
	}
	var got string
	res = d.Handle(context.Background(), Request{Channel: ChannelWeb, Text: "/model  p:m   high --yes", Target: Target{Model: func(arg string) string { got = arg; return "ok" }}})
	if res.Kind != Reply || got != "p:m high --yes" {
		t.Fatalf("model arg=%q res=%+v", got, res)
	}
}

type fakeWork struct {
	work      Work
	cancelled []string
}

func (f *fakeWork) target() Target {
	return Target{
		Work: func() Work { return f.work },
		Cancel: func(_ context.Context, item WorkItem) error {
			f.cancelled = append(f.cancelled, item.ID)
			return nil
		},
	}
}

func TestCancelListThenCancelByNumberAndPrefix(t *testing.T) {
	f := &fakeWork{work: Work{Items: []WorkItem{
		{Kind: WorkRun, ID: "run-aaaa1111", Preview: "refactor login"},
		{Kind: WorkDelegate, ID: "d7f3e1", Depth: 1, Executor: "backend", TaskName: "coding"},
		{Kind: WorkDelegate, ID: "5b22ff", Depth: 1, Executor: "frontend", TaskName: "ui", Cancelling: true},
	}, Others: 1}}
	d := NewDispatcher()
	req := Request{Channel: ChannelQQ, Scope: "s\x00u", Target: f.target()}

	req.Text = "/cancel"
	res := d.Handle(context.Background(), req)
	if res.Kind != Reply || !strings.Contains(res.Text, "1. [r-run-aa]") || !strings.Contains(res.Text, "   2. [d-d7f3e1] Delegate → backend") || !strings.Contains(res.Text, "1 task(s) started elsewhere") {
		t.Fatalf("listing:\n%s", res.Text)
	}
	if len(f.cancelled) != 0 {
		t.Fatal("listing cancelled something")
	}

	req.Text = "/cancel 2"
	d.Handle(context.Background(), req)
	if len(f.cancelled) != 1 || f.cancelled[0] != "d7f3e1" {
		t.Fatalf("cancelled=%v", f.cancelled)
	}

	req.Text = "/cancel 3"
	res = d.Handle(context.Background(), req)
	if !strings.Contains(res.Text, "already cancelling") || len(f.cancelled) != 1 {
		t.Fatalf("cancelling item: %s", res.Text)
	}

	req.Text = "/cancel r-run-aaaa"
	d.Handle(context.Background(), req)
	if len(f.cancelled) != 2 || f.cancelled[1] != "run-aaaa1111" {
		t.Fatalf("prefix cancel=%v", f.cancelled)
	}

	req.Text = "/cancel abc"
	res = d.Handle(context.Background(), req)
	if !strings.Contains(res.Text, "at least 4") {
		t.Fatalf("short prefix: %s", res.Text)
	}
}

func TestCancelNumberRequiresFreshListingAndLiveItem(t *testing.T) {
	f := &fakeWork{work: Work{Items: []WorkItem{{Kind: WorkRun, ID: "aaaa"}}}}
	d := NewDispatcher()
	now := time.Now()
	d.listings.now = func() time.Time { return now }
	req := Request{Channel: ChannelWeb, Scope: "a", Target: f.target()}

	req.Text = "/cancel 1"
	if res := d.Handle(context.Background(), req); !strings.Contains(res.Text, "expired") {
		t.Fatalf("no listing: %s", res.Text)
	}

	req.Text = "/cancel"
	d.Handle(context.Background(), req)

	// Another caller's listing does not apply.
	other := req
	other.Scope, other.Text = "b", "/cancel 1"
	if res := d.Handle(context.Background(), other); !strings.Contains(res.Text, "expired") {
		t.Fatalf("cross-scope: %s", res.Text)
	}

	// The item finished after the listing.
	f.work.Items = nil
	req.Text = "/cancel 1"
	if res := d.Handle(context.Background(), req); !strings.Contains(res.Text, "already finished") {
		t.Fatalf("finished: %s", res.Text)
	}

	f.work.Items = []WorkItem{{Kind: WorkRun, ID: "aaaa"}}
	now = now.Add(3 * time.Minute)
	if res := d.Handle(context.Background(), req); !strings.Contains(res.Text, "expired") {
		t.Fatalf("ttl: %s", res.Text)
	}
	if len(f.cancelled) != 0 {
		t.Fatalf("cancelled=%v", f.cancelled)
	}
}

func TestCancelAllCancelsOnlyRuns(t *testing.T) {
	f := &fakeWork{work: Work{Items: []WorkItem{
		{Kind: WorkRun, ID: "r1"}, {Kind: WorkDelegate, ID: "d1", Depth: 1}, {Kind: WorkRun, ID: "r2"},
	}}}
	res := NewDispatcher().Handle(context.Background(), Request{Channel: ChannelTelegram, Text: "/cancel ALL", Target: f.target()})
	if len(f.cancelled) != 2 || f.cancelled[0] != "r1" || f.cancelled[1] != "r2" || !strings.Contains(res.Text, "Cancelled 2") {
		t.Fatalf("cancelled=%v res=%s", f.cancelled, res.Text)
	}
}

func TestCancelLegacyFallback(t *testing.T) {
	called := 0
	target := Target{CancelCurrent: func() error { called++; return nil }}
	d := NewDispatcher()
	if res := d.Handle(context.Background(), Request{Channel: ChannelWeChat, Text: "/cancel", Target: target}); called != 1 || !strings.Contains(res.Text, "cancelled") {
		t.Fatalf("legacy cancel: %+v", res)
	}
	if res := d.Handle(context.Background(), Request{Channel: ChannelWeChat, Text: "/cancel 1", Target: target}); called != 1 || !strings.Contains(res.Text, "not available") {
		t.Fatalf("legacy targeted: %+v", res)
	}
}
