package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
)

type harnessDelegateTool struct {
	a       *Agent
	tool    tools.Tool
	targets []TargetRef // when it was offered
}

func (a *Agent) harnessDelegate() (*harnessDelegateTool, bool) {
	if a.tools == nil || a.targets == nil {
		return nil, false
	}
	targets := a.targets()

	t, ok := a.tools.Get(harness.DelegateTool)
	if !ok {
		return nil, false
	}
	return &harnessDelegateTool{a: a, tool: t, targets: targets}, true
}

func (t *harnessDelegateTool) Name() string { return harness.DelegateTool }

func (t *harnessDelegateTool) Description() string {
	var out strings.Builder
	out.WriteString("Hand a sub-task to a SoloQueue worker or peer team and wait for its final answer, which can take many minutes. " +
		"The team works in the same directory, so do not change the same files meanwhile. It sees nothing of this conversation and cannot ask back. " +
		"Do not pass on your whole task. Available targets:")
	for _, team := range t.targets {
		fmt.Fprintf(&out, "\n- %s (%s): %s", team.ID, team.Kind, team.Description)
	}
	return out.String()
}

func (t *harnessDelegateTool) Parameters() json.RawMessage {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	target := text("Canonical ID from the catalog, or a new ID for a dynamic worker.")

	schema, _ := json.Marshal(map[string]any{
		"type": "object", "additionalProperties": false,
		"properties": map[string]any{
			"target":            target,
			"task_name":         text("Short, stable name of this task."),
			"task":              text("What to do and what to answer, complete in itself."),
			"dynamic_worker":    map[string]string{"type": "boolean"},
			"parallel_tasks":    map[string]any{"type": "array", "items": text("Independent task"), "description": "Dynamic workers require at least two independent tasks."},
			"efficiency_reason": text("Required for dynamic workers: why parallel work helps."),
			"context":           text("Optional background or constraints."),
		},
		"required": []string{"target", "task_name", "task"},
	})
	return schema
}

// ProgressSupervised exempts the call from the bridge's time limit: the run
// watch of the delegation supervises it, as it does for native callers.
func (t *harnessDelegateTool) ProgressSupervised() bool { return true }

func (t *harnessDelegateTool) Execute(ctx context.Context, args string) (string, error) {
	var in struct {
		Dynamic  bool     `json:"dynamic_worker,omitempty"`
		Parallel []string `json:"parallel_tasks,omitempty"`
		Reason   string   `json:"efficiency_reason,omitempty"`
		Target   string   `json:"target"`
		TaskName string   `json:"task_name"`
		Task     string   `json:"task"`
		Context  string   `json:"context,omitempty"`
	}
	dec := json.NewDecoder(strings.NewReader(args))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return "", fmt.Errorf("invalid args: %w", err)
	}
	if !in.Dynamic {
		team, ok := ResolveTarget(in.Target, t.a.targets())
		if !ok {
			return "", fmt.Errorf("%q is not a visible target", in.Target)
		}
		in.Target = team.ID
	}
	if strings.TrimSpace(in.TaskName) == "" {
		return "", errors.New("task_name is required")
	}

	native, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	// The same surroundings the native loop gives a tool. The chat page finds
	// the delegation by the id of the call the harness reported.
	ctx = telemetryctx.WithMetadata(ctx, telemetryctx.Metadata{ToolCallID: harness.ClaimCall(ctx, t.Name(), args)})
	ctx = iface.ContextWithWorkDir(ctx, t.a.WorkDir)
	ctx = iface.ContextWithAgentName(ctx, t.a.Def.Name)
	// The caller's model is one of the harness and means nothing to others.
	ctx = iface.ContextWithoutModelOverride(ctx)
	return t.tool.Execute(ctx, string(native))
}
