package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/drivers"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
	"github.com/xiaobaitu/soloqueue/internal/prompt"
)

// HarnessTasks runs the tasks delegated to a team whose leader selects a
// harness. Every task gets a new external session that ends with it.
type HarnessTasks struct {
	Pool   *harness.Pool
	Bridge *mcpbridge.Bridge
	// Program returns where the settings say a harness is found.
	Program func(id string) harness.Program
}

// WithHarnessTasks enables harnesses for delegated tasks.
func WithHarnessTasks(h HarnessTasks) FactoryOption {
	return func(f *DefaultFactory) { f.harnessTasks = h }
}

// HarnessTools returns the tools of a that a harness may call: it brings its
// own for everything else.
func (a *Agent) HarnessTools(names ...string) []mcpbridge.Tool {
	var out []mcpbridge.Tool
	for _, name := range names {
		if a.tools == nil {
			break
		}
		if name == harness.DelegateTool {
			if t, ok := a.harnessDelegate(); ok {
				out = append(out, t)
			}
			continue
		}
		if t, ok := a.tools.Get(name); ok {
			out = append(out, t)
		}
	}
	return out
}

// HarnessTaskTools are offered to delegated tasks, as far as the agent has them.
var HarnessTaskTools = []string{"RecallMemory", "Remember", "Preview", harness.DelegateTool, "inspect_delegation"}

// harnessTaskEngine runs each turn in an external session of its own, so
// nothing passes between tasks or into the conversation of a borrowed agent.
type harnessTaskEngine struct {
	HarnessTasks
	a           *Agent
	ref         harness.Ref
	role, extra string
}

func (h HarnessTasks) engine(a *Agent, tmpl AgentTemplate) harness.Engine {
	return &harnessTaskEngine{HarnessTasks: h, a: a, ref: *tmpl.Harness.Clone(),
		role: tmpl.SystemPrompt, extra: tmpl.TaskPrompt}
}

func (e *harnessTaskEngine) Name() string { return harness.DisplayName(e.ref.ID) }

func (e *harnessTaskEngine) Ref() harness.Ref { return e.ref }

func (e *harnessTaskEngine) RunTurn(ctx context.Context, turn harness.Turn, sink func(harness.Event)) (harness.Result, error) {
	program := e.Program(e.ref.ID)
	driver, err := drivers.Lookup(e.ref.ID, program.Command)
	if err != nil {
		return harness.Result{}, err
	}
	// Which other teams it may ask can change while the agent lives.
	tools := e.a.HarnessTools(HarnessTaskTools...)
	instructions := e.a.HarnessPrompt(e.role, e.extra, true)
	return harness.RunDetached(ctx, sink, func(sink func(harness.Event)) (harness.Result, error) {
		spec := harness.SessionSpec{Path: program.Path, WorkDir: e.a.WorkDir, SystemPrompt: instructions,
			Model: e.ref.Model, Effort: e.ref.Effort, Ephemeral: true}
		if len(tools) > 0 {
			grant, err := e.Bridge.Grant(tools)
			if err != nil {
				return harness.Result{}, err
			}
			defer grant.Revoke()
			defer grant.Begin(ctx)()
			spec.Tools = grant.Server()
		}
		key := "task:" + uuid.NewString()
		conv, err := e.Pool.Acquire(ctx, key, driver, spec)
		if err != nil {
			return harness.Result{}, err
		}
		defer e.Pool.Release(key, conv, harness.SessionSpec{}) // without an id to resume, this closes it
		return conv.Prompt(ctx, turn.Input, sink)
	})
}

// HarnessPrompt uses only the configured role, never the native tool instructions.
func (a *Agent) HarnessPrompt(role, extra string, task bool) string {
	p := harness.PromptSpec{Role: role, Task: task, Extra: extra}
	if a.globalDir != "" {
		rules, _ := prompt.LoadGlobalRules(a.globalDir)
		var names []string
		for k := range rules {
			names = append(names, k)
		}
		slices.Sort(names)
		for _, k := range names {
			v := strings.TrimSpace(rules[k])
			if k == prompt.LearnedRulesFile {
				v = prompt.PromptLearnedRules(v)
			}
			if v != "" {
				p.Rules += "\n\n" + v
			}
		}
	}
	if d, ok := a.harnessDelegate(); ok {
		p.Delegate = true
		for _, target := range d.targets {
			line := fmt.Sprintf("- %s (%s): %s\n", target.ID, target.DisplayName, target.Description)
			if target.Kind == TargetWorker {
				p.Workers += line
			} else {
				p.Peers += line
			}
		}
	}
	return harness.SystemPrompt(p)
}
