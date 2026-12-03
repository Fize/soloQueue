package session

import (
	"context"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/infra/telemetry"
	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

func TestInputSourceFallsBackToTelemetryOrigin(t *testing.T) {
	if got := inputSource(context.Background()); got != nil {
		t.Fatalf("source without origin = %#v", got)
	}
	ctx := telemetry.WithTelemetryMetadata(context.Background(), telemetry.Metadata{Origin: telemetry.OriginDesktop})
	if got := inputSource(ctx); got == nil || got.Origin != telemetry.OriginDesktop || got.ChatKind != "" {
		t.Fatalf("web source = %#v", got)
	}
}

func TestChannelTelemetryAttachesDisplaySource(t *testing.T) {
	ctx := channel.ContextWithChatMeta(context.Background(), channel.ChatMeta{
		Channel: "qqbot", UserID: "openid-secret", ConversationID: "group-secret",
		ChatKind: msgsource.ChatGroup, ChatTitle: "Team", SenderName: "Alice",
	})
	got := inputSource(withChannelTelemetry(ctx))
	want := msgsource.Source{Origin: telemetry.OriginQQ, ChatKind: msgsource.ChatGroup, ChatTitle: "Team", SenderName: "Alice"}
	if got == nil || *got != want {
		t.Fatalf("source = %#v, want %#v", got, want)
	}
}
