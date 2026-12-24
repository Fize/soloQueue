package harness

import (
	"context"

	"github.com/google/uuid"
)

// DelegateTool is the name of the tool that reaches other teams.
const DelegateTool = "delegate"

type claimKey struct{}

// WithCallClaim lets a SoloQueue tool learn which reported tool call it serves:
// MCP does not carry the id a harness shows for the call. claim returns "" when
// it finds none.
func WithCallClaim(ctx context.Context, claim func(ctx context.Context, name, args string) string) context.Context {
	return context.WithValue(ctx, claimKey{}, claim)
}

// ClaimCall returns the id of the reported call of tool name with args, or a
// new id when the harness reported none.
func ClaimCall(ctx context.Context, name, args string) string {
	if claim, ok := ctx.Value(claimKey{}).(func(context.Context, string, string) string); ok {
		if id := claim(ctx, name, args); id != "" {
			return id
		}
	}
	return uuid.NewString()
}
