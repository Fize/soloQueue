package drivers

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/harnesstest"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
)

// OpenCode answers a prompt while its subagents and long commands go on, and
// speaks again when they end. The turn has to last until then.
func TestOpenCodeTurnLastsUntilBackgroundWorkIsReported(t *testing.T) {
	for _, prompt := range []string{"BG", "BGSHELL"} {
		t.Run(prompt, func(t *testing.T) {
			t.Parallel()
			d, _ := Lookup(harness.OpenCode, nil)
			conv := harnesstest.New(t, harness.OpenCode).Open(t, d, harness.SessionSpec{})
			if got := harnesstest.Prompt(t, conv, prompt).Text(harness.EventText); got != "started|done" {
				t.Fatalf("text = %q", got)
			}
			if got := harnesstest.Prompt(t, conv, "next").Text(harness.EventText); !strings.HasSuffix(got, "next") {
				t.Fatalf("next turn = %q", got)
			}
		})
	}
}

func TestStoppingOpenCodeEndsBackgroundCommands(t *testing.T) {
	d, _ := Lookup(harness.OpenCode, nil)
	f := harnesstest.New(t, harness.OpenCode)
	conv := f.Open(t, d, harness.SessionSpec{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { f.ChildPID(t); time.Sleep(1500 * time.Millisecond); cancel() }()
	if _, err := conv.Prompt(ctx, harness.Input{Text: "BGSHELLFOREVER"}, harnesstest.NewRecorder().Sink); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if conv.Alive() {
		t.Fatal("the program would keep its background command")
	}
	harnesstest.WaitGone(t, f.ChildPID(t), 5*time.Second)
}

// A CLI from the settings gets only what the protocol itself defines.
func TestAddedHarnessUsesPlainACP(t *testing.T) {
	f := harnesstest.New(t, "agent")
	command := []string{f.Path, "--acp"}
	d, err := Lookup("agent", command)
	if err != nil {
		t.Fatal(err)
	}
	bridge := mcpbridge.New(f.Path)
	defer bridge.Close()
	grant, err := bridge.Grant([]mcpbridge.Tool{echoTool{}})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Begin(context.Background())()
	spec := harness.SessionSpec{WorkDir: t.TempDir(), Model: "big", SystemPrompt: "RULES", Tools: grant.Server()}
	conv := f.Open(t, d, spec)
	r := harnesstest.Prompt(t, conv, `CALL Echo {"a":1}`)
	if got := r.Text(harness.EventText); got != `[Echo] echo {"a":1}` {
		t.Fatalf("reply = %q", got)
	}
	if start := r.Of(harness.EventToolStart); len(start) != 1 || start[0].Name != "Echo" {
		t.Fatalf("tool = %+v", start)
	}
	if got := harnesstest.Prompt(t, conv, "TOOL").Of(harness.EventToolStart); len(got) != 1 || got[0].Name != "Bash" {
		t.Fatalf("tool = %+v", got)
	}
	if got := f.Starts()[0]; got != "--acp session/new model=big instructions=RULES" {
		t.Fatalf("start = %q", got)
	}
	conv.Close()
	spec.ResumeID = sessionID(t, r) // by loading it, which replays its messages
	if got := harnesstest.Prompt(t, f.Open(t, d, spec), "again").Text(harness.EventText); !strings.HasPrefix(got, "told: CALL") || !strings.HasSuffix(got, "| again") {
		t.Fatalf("after resuming = %q", got)
	}
	spec.ResumeID, spec.Effort = "", "high"
	spec.Path = f.Path
	if _, err := d.Open(t.Context(), spec, harness.NewProcesses("")); err == nil || !strings.Contains(err.Error(), "offers no effort") {
		t.Fatalf("effort: %v", err)
	}
	s, err := Check(t.Context(), "agent", harness.Program{Command: command}, harness.NewProcesses(t.TempDir()))
	if err != nil || s.State != Ready || len(s.Models) != 1 || s.Models[0].ID != "big" || s.Version != "" {
		t.Fatalf("check = %+v, %v", s, err)
	}
}

func TestOpenCodeKeepsTheUsersInlineConfig(t *testing.T) {
	f := harnesstest.New(t, harness.OpenCode)
	bridge := mcpbridge.New(f.Path)
	defer bridge.Close()
	grant, err := bridge.Grant([]mcpbridge.Tool{echoTool{}})
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Begin(context.Background())()
	d, _ := Lookup(harness.OpenCode, nil)
	t.Setenv("OPENCODE_CONFIG_CONTENT", `{"model":"mine","mcp":{"servers":{"own":{"type":"local","command":["x"]}}}}`)
	if got := harnesstest.Prompt(t, f.Open(t, d, harness.SessionSpec{Tools: grant.Server()}), "ENVIRONMENT").Text(harness.EventText); got == "" {
		t.Fatal("no reply")
	}
	data, err := os.ReadFile(f.State + "/config.json")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Model string
		MCP   struct{ Servers map[string]json.RawMessage }
	}
	if json.Unmarshal(data, &config) != nil || config.Model != "mine" || len(config.MCP.Servers) != 2 {
		t.Fatalf("config = %s", data)
	}
	if strings.Contains(string(data), grant.Server().EnvValue) {
		t.Fatal("the secret is in the configuration")
	}
}
