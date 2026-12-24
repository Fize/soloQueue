package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/agenttools/tools"
	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/mcpbridge"
	"github.com/xiaobaitu/soloqueue/internal/iface"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetryctx"
)

// harnessDelegateTool is the delegate tool as a harness sees it: it reaches the
// leaders of other teams only. For work inside the team a harness has subagents
// of its own, so members and dynamic workers are not offered.
type harnessDelegateTool struct {
	a     *Agent
	tool  tools.Tool
	teams []TargetRef // when it was offered
}

// harnessDelegate returns the tool, or false when a cannot delegate or there is
// no other team.
func (a *Agent) harnessDelegate() (mcpbridge.Tool, bool) {
	if a.tools == nil || a.peerTeams == nil {
		return nil, false
	}
	teams := a.peerTeams()
	if len(teams) == 0 {
		return nil, false
	}
	t, ok := a.tools.Get(harness.DelegateTool)
	if !ok {
		return nil, false
	}
	return &harnessDelegateTool{a: a, tool: t, teams: teams}, true
}

func (t *harnessDelegateTool) Name() string { return harness.DelegateTool }

func (t *harnessDelegateTool) Description() string {
	var out strings.Builder
	out.WriteString("Hand a sub-task to another SoloQueue team and wait for its final answer, which can take many minutes. " +
		"The team works in the same directory, so do not change the same files meanwhile. It sees nothing of this conversation and cannot ask back. " +
		"Do not pass on your whole task. Teams:")
	for _, team := range t.teams {
		fmt.Fprintf(&out, "\n- %s (%s): %s", team.ID, team.Group, team.Description)
	}
	return out.String()
}

func (t *harnessDelegateTool) Parameters() json.RawMessage {
	ids := make([]string, len(t.teams))
	for i, team := range t.teams {
		ids[i] = team.ID
	}
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	target := text("The team to ask.")
	target["enum"] = ids
	schema, _ := json.Marshal(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"target":    target,
			"task_name": text("Short, stable name of this task."),
			"task":      text("What to do and what to answer, complete in itself."),
			"context":   text("Optional background or constraints."),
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
		Target   string `json:"target"`
		TaskName string `json:"task_name"`
		Task     string `json:"task"`
		Context  string `json:"context,omitempty"`
	}
	if err := json.Unmarshal([]byte(args), &in); err != nil {
		return "", fmt.Errorf("invalid args: %w", err)
	}
	team, ok := ResolveTarget(in.Target, t.a.peerTeams())
	if !ok {
		return "", fmt.Errorf("%q is not another team", in.Target)
	}
	if strings.TrimSpace(in.TaskName) == "" {
		return "", errors.New("task_name is required")
	}
	in.Target = team.ID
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
