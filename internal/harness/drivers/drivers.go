// Package drivers maps harness ids to their drivers.
package drivers

import (
	"fmt"
	"slices"
	"strings"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/acp"
	"github.com/xiaobaitu/soloqueue/internal/harness/claude"
	"github.com/xiaobaitu/soloqueue/internal/harness/codex"
	"github.com/xiaobaitu/soloqueue/internal/harness/pi"
)

// IDs are the built-in harnesses, in display order.
var IDs = []string{harness.Claude, harness.Codex, harness.Pi, harness.OpenCode, harness.Agy, harness.CodeBuddy}

// Experimental reports whether a harness runs on the generic ACP driver.
func Experimental(id string) bool {
	return id != harness.Claude && id != harness.Codex && id != harness.Pi
}

// Lookup returns the driver of a harness id. command is that of a harness the
// user added; see harness.Program.
func Lookup(id string, command []string) (harness.Driver, error) {
	switch id {
	case harness.Claude:
		return claude.Driver{}, nil
	case harness.Codex:
		return codex.Driver{}, nil
	case harness.Pi:
		return pi.Driver{}, nil
	case harness.OpenCode:
		return acp.OpenCode(), nil
	case harness.Agy:
		return acp.Agy(), nil
	case harness.CodeBuddy:
		return acp.CodeBuddy(), nil
	}
	if len(command) > 0 {
		return acp.New(id, command), nil
	}
	return nil, fmt.Errorf("harness %q is not supported; available: %s, or one added under harnesses in settings.yaml with type acp and a command", id, strings.Join(IDs, ", "))
}

// Added returns those of ids that can be harnesses the user added, sorted.
func Added(ids []string) []string {
	var out []string
	for _, id := range ids {
		// References to a harness are normalized the same way.
		if id != "" && id == strings.ToLower(strings.TrimSpace(id)) && !slices.Contains(IDs, id) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}
