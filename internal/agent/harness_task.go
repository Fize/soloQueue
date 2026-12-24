package agent

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/drivers"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
)

// HarnessTasks runs the tasks delegated to a team whose leader selects a
// harness. Every task gets a new external session that ends with it.
type HarnessTasks struct {
	Pool   *harness.Pool
	Bridge *mcpbridge.Bridge
	// Path returns the configured executable of a harness, or "".
	Path func(id string) string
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
var HarnessTaskTools = []string{"RecallMemory", "Remember", "Preview"}

// harnessTaskEngine runs each turn in an external session of its own, so
// nothing passes between tasks or into the conversation of a borrowed agent.
type harnessTaskEngine struct {
	HarnessTasks
	ref    harness.Ref
	prompt harness.PromptSpec
	tools  []mcpbridge.Tool
}

func (h HarnessTasks) engine(a *Agent, tmpl AgentTemplate) harness.Engine {
	offered := HarnessTaskTools
	if tmpl.Harness.MayDelegate() {
		offered = append(slices.Clone(offered), harness.DelegateTool)
	}
	tools := a.HarnessTools(offered...)
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.Name()
	}
	return &harnessTaskEngine{HarnessTasks: h, ref: *tmpl.Harness.Clone(), tools: tools,
		prompt: harness.PromptSpec{Name: tmpl.Name, WorkDir: a.WorkDir, Tools: names, Task: true, Extra: tmpl.TaskPrompt}}
}

func (e *harnessTaskEngine) Name() string { return harness.DisplayName(e.ref.ID) }

func (e *harnessTaskEngine) Ref() harness.Ref { return e.ref }

func (e *harnessTaskEngine) RunTurn(ctx context.Context, turn harness.Turn, sink func(harness.Event)) (harness.Result, error) {
	driver, err := drivers.Lookup(e.ref.ID)
	if err != nil {
		return harness.Result{}, err
	}
	return harness.RunDetached(ctx, sink, func(sink func(harness.Event)) (harness.Result, error) {
		spec := harness.SessionSpec{Path: e.Path(e.ref.ID), WorkDir: e.prompt.WorkDir, SystemPrompt: harness.SystemPrompt(e.prompt),
			Model: e.ref.Model, Effort: e.ref.Effort, Ephemeral: true}
		if len(e.tools) > 0 {
			grant, err := e.Bridge.Grant(e.tools)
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
