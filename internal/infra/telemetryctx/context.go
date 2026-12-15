// Package telemetryctx carries request metadata without depending on the LLM
// client stack, allowing entrypoints such as Cron to annotate contexts safely.
package telemetryctx

import "context"

type contextKey string

const (
	teamIDKey    contextKey = "team_id"
	usageTypeKey contextKey = "usage_type"
	metadataKey  contextKey = "metadata"
)

const (
	UsageChat      = "chat"
	UsageRouter    = "router"
	UsageCompactor = "compactor"
	UsageMemory    = "memory"
)

const (
	OriginDesktop = "desktop"
	OriginAPI     = "api"
	OriginQQ      = "qq"
	OriginWechat  = "wechat"
	OriginCron    = "cron"
	OriginErrand  = "errand"
	OriginSystem  = "system"
)

type Metadata struct {
	RequestID        string
	RequestIDs       []string
	ToolCallID       string
	DispatchID       string
	ParentDispatchID string
	SessionID        string
	OwnerID          string
	RunID            string
	AgentID          string
	TeamID           string
	Origin           string
	UsageType        string
	TaskType         string
	SegmentID        string
	OnUsage          func(Usage)
}

// Usage is the token portion of one completed LLM call, passed back to the
// owning session for durable summary updates.
type Usage struct {
	InputTokens, OutputTokens, TotalTokens int
	CacheHitTokens, CacheMissTokens        int
	CacheDetailsReported                   bool
	// UsageType is the call's usage dimension ("chat", "compactor", ...), so a
	// consumer can tell the main conversation apart from side calls.
	UsageType string
	// ProviderID and ModelID identify who served the call, so a consumer can
	// tell a prefix cache built by one model from another's.
	ProviderID, ModelID string
}

func WithContext(ctx context.Context, teamID, usageType string) context.Context {
	ctx = context.WithValue(ctx, teamIDKey, teamID)
	ctx = context.WithValue(ctx, usageTypeKey, usageType)
	metadata := FromContext(ctx)
	metadata.TeamID = teamID
	metadata.UsageType = usageType
	return context.WithValue(ctx, metadataKey, metadata)
}

func WithMetadata(ctx context.Context, metadata Metadata) context.Context {
	current := FromContext(ctx)
	if metadata.RequestID != "" {
		current.RequestID = metadata.RequestID
	}
	if metadata.RequestIDs != nil {
		current.RequestIDs = append([]string(nil), metadata.RequestIDs...)
	}
	if metadata.ToolCallID != "" {
		current.ToolCallID = metadata.ToolCallID
	}
	if metadata.DispatchID != "" {
		current.DispatchID = metadata.DispatchID
	}
	if metadata.ParentDispatchID != "" {
		current.ParentDispatchID = metadata.ParentDispatchID
	}
	if metadata.SessionID != "" {
		current.SessionID = metadata.SessionID
	}
	if metadata.OwnerID != "" {
		current.OwnerID = metadata.OwnerID
	}
	if metadata.RunID != "" {
		current.RunID = metadata.RunID
	}
	if metadata.AgentID != "" {
		current.AgentID = metadata.AgentID
	}
	if metadata.TeamID != "" {
		current.TeamID = metadata.TeamID
	}
	if metadata.Origin != "" {
		current.Origin = metadata.Origin
	}
	if metadata.UsageType != "" {
		current.UsageType = metadata.UsageType
	}
	if metadata.TaskType != "" {
		current.TaskType = metadata.TaskType
	}
	if metadata.SegmentID != "" {
		current.SegmentID = metadata.SegmentID
	}
	if metadata.OnUsage != nil {
		current.OnUsage = metadata.OnUsage
	}
	return context.WithValue(ctx, metadataKey, current)
}

func FromContext(ctx context.Context) Metadata {
	metadata, _ := ctx.Value(metadataKey).(Metadata)
	if metadata.TeamID == "" {
		metadata.TeamID, _ = ctx.Value(teamIDKey).(string)
	}
	if metadata.UsageType == "" {
		metadata.UsageType, _ = ctx.Value(usageTypeKey).(string)
	}
	return metadata
}
