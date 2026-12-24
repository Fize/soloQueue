// Package drivers maps harness ids to their drivers.
package drivers

import (
	"fmt"

	"github.com/xiaobaitu/soloqueue/internal/harness"
	"github.com/xiaobaitu/soloqueue/internal/harness/claude"
)

// Lookup returns the driver of a harness id.
func Lookup(id string) (harness.Driver, error) {
	switch id {
	case harness.Claude:
		return claude.Driver{}, nil
	default:
		return nil, fmt.Errorf("harness %q is not supported; available: %s", id, harness.Claude)
	}
}
