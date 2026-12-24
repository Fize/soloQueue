// Package drivers maps harness ids to their drivers.
package drivers

import (
	"fmt"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/claude"
	"github.com/xiaobaitu/soloqueue/internal/harness/codex"
	"github.com/xiaobaitu/soloqueue/internal/harness/pi"
)

// Lookup returns the driver of a harness id.
func Lookup(id string) (harness.Driver, error) {
	switch id {
	case harness.Claude:
		return claude.Driver{}, nil
	case harness.Codex:
		return codex.Driver{}, nil
	case harness.Pi:
		return pi.Driver{}, nil
	default:
		return nil, fmt.Errorf("harness %q is not supported; available: %s, %s, %s", id, harness.Claude, harness.Codex, harness.Pi)
	}
}
