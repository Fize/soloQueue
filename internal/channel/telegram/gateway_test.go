package telegram

import (
	"context"
	"testing"

	"github.com/xiaobaitu/soloqueue/internal/channel"
	"github.com/xiaobaitu/soloqueue/internal/msgsource"
)

func TestGatewayDispatchPropagatesChatMeta(t *testing.T) {
	var gotCtx context.Context
	var gotMessage channel.Message
	gateway := NewGateway(
		Config{AccountID: "bot-account"},
		nil,
		channel.HandlerFunc(func(ctx context.Context, message channel.Message) {
			gotCtx = ctx
			gotMessage = message
		}),
		nil,
	)

	gateway.dispatch(context.Background(), Update{Message: &Message{
		MessageID: 23,
		From:      &User{ID: 45},
		Chat:      Chat{ID: 67},
		Text:      "status?",
	}})

	if gotMessage.Text != "status?" {
		t.Fatalf("message = %#v", gotMessage)
	}
	meta, ok := channel.ChatMetaFromContext(gotCtx)
	if !ok {
		t.Fatal("handler context has no chat metadata")
	}
	if meta.Channel != "telegram" || meta.AccountID != "bot-account" || meta.UserID != "45" || meta.ConversationID != "67" {
		t.Fatalf("chat metadata = %#v", meta)
	}
}

func TestGatewayDispatchDescribesGroupSource(t *testing.T) {
	var gotCtx context.Context
	gateway := NewGateway(
		Config{AccountID: "bot-account"},
		nil,
		channel.HandlerFunc(func(ctx context.Context, _ channel.Message) { gotCtx = ctx }),
		nil,
	)

	gateway.dispatch(context.Background(), Update{Message: &Message{
		MessageID: 1,
		From:      &User{ID: 45, FirstName: "Alice", LastName: "Liddell", Username: "alice"},
		Chat:      Chat{ID: -100, Type: "supergroup", Title: "Product"},
		Text:      "hi",
	}})

	meta, ok := channel.ChatMetaFromContext(gotCtx)
	if !ok || meta.ChatKind != msgsource.ChatGroup || meta.ChatTitle != "Product" || meta.SenderName != "Alice Liddell" {
		t.Fatalf("meta = %#v", meta)
	}
}

func TestSenderNameFallsBackToUsernameNotID(t *testing.T) {
	if got := senderName(&User{ID: 45, Username: "bob"}); got != "@bob" {
		t.Fatalf("senderName = %q", got)
	}
	if got := senderName(&User{ID: 45}); got != "" {
		t.Fatalf("senderName without names = %q", got)
	}
	if got := chatKind("private"); got != msgsource.ChatDirect {
		t.Fatalf("chatKind(private) = %q", got)
	}
}
