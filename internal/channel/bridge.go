package channel

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/llm"
	"github.com/xiaobaitu/soloqueue/internal/memory/ctxwin"
	"github.com/xiaobaitu/soloqueue/internal/slashcmd"
)

const (
	busyReply  = "Thinking, please try again later~"
	errorReply = "Sorry, an error occurred while processing your message: "
)

// TextBridge connects a text-capable channel to a SoloQueue session. Rich
// channel-specific behavior can remain in the transport adapter.
type TextBridge struct {
	sess             SessionProvider
	sender           TextSender
	log              *logger.Logger
	version          string
	whitelistEnabled bool
	whitelist        map[string]struct{}
	transcribeVoice  func(context.Context, []byte) (string, error)
}

// SetVoiceTranscriber enables the existing local SILK ASR fallback for
// channels whose server did not provide a voice transcript.
func (b *TextBridge) SetVoiceTranscriber(fn func(context.Context, []byte) (string, error)) {
	b.transcribeVoice = fn
}

func NewTextBridge(sess SessionProvider, sender TextSender, log *logger.Logger, version string, whitelistEnabled bool, whitelist []string) *TextBridge {
	allowed := make(map[string]struct{}, len(whitelist))
	for _, id := range whitelist {
		allowed[id] = struct{}{}
	}
	return &TextBridge{sess: sess, sender: sender, log: log, version: version, whitelistEnabled: whitelistEnabled, whitelist: allowed}
}

func (b *TextBridge) OnMessage(ctx context.Context, msg Message) {
	if b.whitelistEnabled {
		if _, ok := b.whitelist[msg.UserID]; !ok {
			// /myid exists so a user can learn the ID an administrator must
			// allow, so it is answered before the allowlist. Nothing else is:
			// no session access and no notification route registration.
			if IsMyIDCommand(msg.Text, len(msg.Attachments) > 0) {
				b.answerMyID(ctx, msg)
				return
			}
			b.log.InfoContext(ctx, logger.CatApp, "channel message ignored: user not in whitelist", "channel", msg.Channel, "user_ref", channelUserRef(msg.UserID))
			return
		}
	}

	fallback := "Done."
	if lifecycle, ok := b.sender.(ResponseLifecycle); ok {
		if err := lifecycle.BeginResponse(ctx, msg); err != nil {
			b.log.WarnContext(ctx, logger.CatApp, "channel response start failed", "channel", msg.Channel, "err", err.Error())
			return
		}
		defer func() {
			if err := lifecycle.FinishResponse(ctx, msg, fallback); err != nil {
				b.log.WarnContext(ctx, logger.CatApp, "channel response finish failed", "channel", msg.Channel, "err", err.Error())
			}
		}()
	}

	// Register channel sender for system notifications (cron, etc.).
	if s, ok := b.sess.(interface {
		SetChannelSenderData(string, []byte, func(context.Context, string) error)
	}); ok {
		route := msg
		if msg.Channel == "wecom" {
			route = Message{Channel: msg.Channel, AccountID: msg.AccountID, AccountIdentity: msg.AccountIdentity, ConversationID: msg.ConversationID, UserID: msg.UserID}
		}
		if msg.Channel == "wechat" {
			route = Message{Channel: msg.Channel, AccountID: msg.AccountID, ConversationID: msg.ConversationID, UserID: msg.UserID, ReplyToken: msg.ReplyToken}
		}
		msgBytes, _ := json.Marshal(route)
		registeredMsg := route
		s.SetChannelSenderData(msg.Channel, msgBytes, func(ctx context.Context, text string) error {
			if msg.Channel == "wechat" || msg.Channel == "wecom" {
				if factory := GetSenderFactory(msg.Channel); factory != nil {
					data, _ := json.Marshal(registeredMsg)
					return factory(ctx, data, text)
				}
				return fmt.Errorf("wechat_notification_unavailable: sender factory is not registered")
			}
			return b.sender.SendText(ctx, registeredMsg, text)
		})
		b.log.InfoContext(ctx, logger.CatApp, "bridge: channelSender registered with metadata",
			"channel", msg.Channel,
		)
	} else if s, ok := b.sess.(interface {
		SetChannelSender(string, func(context.Context, string) error)
	}); ok {
		registeredMsg := msg
		s.SetChannelSender(msg.Channel, func(ctx context.Context, text string) error {
			if msg.Channel == "wechat" || msg.Channel == "wecom" {
				if factory := GetSenderFactory(msg.Channel); factory != nil {
					data, _ := json.Marshal(registeredMsg)
					return factory(ctx, data, text)
				}
				return fmt.Errorf("wechat_notification_unavailable: sender factory is not registered")
			}
			return b.sender.SendText(ctx, registeredMsg, text)
		})
		b.log.InfoContext(ctx, logger.CatApp, "bridge: channelSender registered",
			"channel", msg.Channel,
		)
	}
	if mediaSender, ok := b.sender.(MediaSender); ok {
		if s, ok := b.sess.(interface {
			SetChannelMediaSender(string, func(context.Context, []OutboundMedia) error)
		}); ok {
			registeredMsg := msg
			s.SetChannelMediaSender(msg.Channel, func(ctx context.Context, media []OutboundMedia) error {
				if msg.Channel == "wechat" {
					if factory := GetMediaSenderFactory("wechat"); factory != nil {
						data, _ := json.Marshal(registeredMsg)
						return factory(ctx, data, media)
					}
					return fmt.Errorf("wechat_notification_unavailable: media sender factory is not registered")
				}
				return mediaSender.SendMedia(ctx, registeredMsg, media)
			})
		}
	}

	if b.handleCommand(ctx, &msg) {
		return
	}
	prompt, ctx := b.preparePrompt(ctx, msg)
	if strings.TrimSpace(prompt) == "" {
		return
	}

	b.log.InfoContext(ctx, logger.CatApp, "channel message received", "channel", msg.Channel, "user_ref", channelUserRef(msg.UserID), "content_len", len(msg.Text))
	stopActivity := func() {}
	if starter, ok := b.sender.(ResponseActivityStarter); ok {
		stop, err := starter.StartResponseActivity(ctx, msg)
		if err != nil {
			b.log.WarnContext(ctx, logger.CatApp, "channel response activity unavailable", "channel", msg.Channel, "err", err.Error())
		} else if stop != nil {
			stopActivity = sync.OnceFunc(stop)
			b.log.InfoContext(ctx, logger.CatApp, "channel response activity started", "channel", msg.Channel)
		}
	}
	defer stopActivity()

	result, err := b.sess.AskStream(ctx, prompt, func(ctx context.Context, content string) {
		if strings.TrimSpace(content) != "" {
			b.send(ctx, msg, content)
		}
	})
	stopActivity()
	if err != nil {
		switch {
		case errors.Is(err, ErrSessionBusy):
			b.send(ctx, msg, busyReply)
		case errors.Is(err, ErrQueued):
			fallback = "Task queued."
			return
		case errors.Is(err, ErrTaskCancelled):
			fallback = "Task cancelled."
			return
		default:
			b.log.WarnContext(ctx, logger.CatApp, "channel session request failed", "channel", msg.Channel, "err", err.Error())
			b.send(ctx, msg, errorReply+UserFacingError(err))
		}
		return
	}
	if result != nil {
		if len(result.MediaList) > 0 {
			mediaSender, ok := b.sender.(MediaSender)
			if !ok {
				b.log.WarnContext(ctx, logger.CatApp, "channel media sender unavailable", "channel", msg.Channel)
				if msg.Channel == "wecom" {
					b.send(ctx, msg, "This channel supports text only. Open the Web Console to view generated files.")
				}
			} else if err := mediaSender.SendMedia(ctx, msg, result.MediaList); err != nil {
				b.log.WarnContext(ctx, logger.CatApp, "channel media reply failed", "channel", msg.Channel, "err", err.Error())
				if msg.Channel == "wecom" {
					b.send(ctx, msg, "Media could not be sent: "+UserFacingError(err)+". Open the Web Console to view generated files.")
				}
			}
		}
		if strings.TrimSpace(result.Content) != "" {
			b.send(ctx, msg, result.Content)
		}
	}
}

func (b *TextBridge) preparePrompt(ctx context.Context, msg Message) (string, context.Context) {
	var prompt strings.Builder
	prompt.WriteString(msg.Text)
	var files []string
	var fileAttachments []ctxwin.FileAttachment
	var images []llm.ImageContent
	for i, attachment := range msg.Attachments {
		if attachment.Kind == AttachmentAudio && strings.TrimSpace(attachment.Transcript) != "" {
			if !strings.Contains(msg.Text, attachment.Transcript) {
				if prompt.Len() > 0 {
					prompt.WriteString("\n")
				}
				prompt.WriteString(attachment.Transcript)
			}
			continue
		}
		if attachment.Kind == AttachmentAudio && strings.TrimSpace(attachment.Transcript) == "" && len(attachment.Data) > 0 && b.transcribeVoice != nil {
			transcript, err := b.transcribeVoice(ctx, attachment.Data)
			if err != nil {
				b.log.WarnContext(ctx, logger.CatApp, "channel voice transcription failed", "channel", msg.Channel, "err", err.Error())
			} else {
				attachment.Transcript = strings.TrimSpace(transcript)
			}
		}
		if attachment.Kind == AttachmentAudio && attachment.Transcript != "" {
			if prompt.Len() > 0 {
				prompt.WriteString("\n")
			}
			prompt.WriteString(attachment.Transcript)
			continue
		}
		name := filepath.Base(strings.TrimSpace(attachment.Name))
		if name == "." || name == "" {
			name = fmt.Sprintf("attachment-%d%s", i+1, attachmentExtension(attachment))
		}
		localPath := attachment.LocalPath
		if len(attachment.Data) > 0 {
			var err error
			localPath, err = b.sess.SaveUploadedFile(ctx, name, attachment.Data)
			if err != nil {
				b.log.WarnContext(ctx, logger.CatApp, "channel attachment save failed", "channel", msg.Channel, "name", name, "err", err.Error())
				continue
			}
		}
		if attachment.Kind == AttachmentImage && len(attachment.Data) > 0 {
			mimeType := attachment.MIMEType
			if mimeType == "" {
				mimeType = http.DetectContentType(attachment.Data)
			}
			images = append(images, llm.ImageContent{Data: base64.StdEncoding.EncodeToString(attachment.Data), MimeType: mimeType})
		}
		if strings.TrimSpace(attachment.Transcript) != "" && !strings.Contains(msg.Text, attachment.Transcript) {
			files = append(files, fmt.Sprintf("- Voice transcript: %s", attachment.Transcript))
		}
		if localPath != "" {
			files = append(files, fmt.Sprintf("- Filename: %s\n  Saved path: %s", name, localPath))
			fileAttachments = append(fileAttachments, ctxwin.FileAttachment{Name: name, Path: localPath})
		} else if attachment.Transcript == "" {
			files = append(files, fmt.Sprintf("- Attachment: %s (%s)", name, attachment.Kind))
		}
	}
	if len(files) > 0 {
		prompt.WriteString("\n\n[User uploaded attachments:\n")
		prompt.WriteString(strings.Join(files, "\n"))
		prompt.WriteString("\n]")
	}
	if len(images) > 0 {
		ctx = context.WithValue(ctx, ctxwin.ImageContextKey, images)
		prompt.WriteString("\n[User uploaded images, processed by visual recognition]")
	}
	if len(fileAttachments) > 0 {
		ctx = context.WithValue(ctx, ctxwin.FilesContextKey, fileAttachments)
	}
	return strings.TrimSpace(prompt.String()), ctx
}

func attachmentExtension(attachment Attachment) string {
	if extensions, _ := mime.ExtensionsByType(attachment.MIMEType); len(extensions) > 0 {
		return extensions[0]
	}
	switch attachment.Kind {
	case AttachmentImage:
		return ".jpg"
	case AttachmentAudio:
		return ".silk"
	case AttachmentVideo:
		return ".mp4"
	default:
		return ".bin"
	}
}

func channelUserRef(userID string) string {
	sum := sha256.Sum256([]byte(userID))
	return hex.EncodeToString(sum[:6])
}

// SlashTargeter is implemented by session providers that expose the full
// slash command capability set (targeted /cancel, /init, /model).
type SlashTargeter interface {
	SlashTarget(ctx context.Context) slashcmd.Target
}

// SlashTarget returns the slash command capabilities of sess for the caller in
// ctx, falling back to the basic SessionProvider operations.
func SlashTarget(ctx context.Context, sess SessionProvider, version string) slashcmd.Target {
	var t slashcmd.Target
	if st, ok := sess.(SlashTargeter); ok {
		t = st.SlashTarget(ctx)
	} else {
		t = slashcmd.Target{
			Clear: func(ctx context.Context) (string, error) {
				return "Conversation history cleared.", sess.Clear(ctx)
			},
			Compact: func(ctx context.Context) (string, error) {
				return "Context window compacted (history summarized, no memory save).", sess.Compact(ctx)
			},
			CancelCurrent: func() error { return sess.CancelCurrent("user requested cancellation") },
		}
		if m, ok := sess.(interface{ ModelCommand(string) string }); ok {
			t.Model = m.ModelCommand
		}
	}
	t.Version = version
	return t
}

// IsMyIDCommand reports whether text is a /myid (or /openid) command, which
// channels answer before their allowlist check.
func IsMyIDCommand(text string, hasAttachments bool) bool {
	name, ok := slashcmd.Name(text)
	return ok && !hasAttachments && name == "myid"
}

// answerMyID replies to /myid from a user outside the allowlist. It uses an
// empty Target so the session is never touched.
func (b *TextBridge) answerMyID(ctx context.Context, msg Message) {
	if lifecycle, ok := b.sender.(ResponseLifecycle); ok {
		if err := lifecycle.BeginResponse(ctx, msg); err != nil {
			b.log.WarnContext(ctx, logger.CatApp, "channel response start failed", "channel", msg.Channel, "err", err.Error())
			return
		}
		defer func() {
			if err := lifecycle.FinishResponse(ctx, msg, "Done."); err != nil {
				b.log.WarnContext(ctx, logger.CatApp, "channel response finish failed", "channel", msg.Channel, "err", err.Error())
			}
		}()
	}
	res := slashcmd.Handle(ctx, slashcmd.Request{Channel: slashcmd.Channel(msg.Channel), Text: msg.Text, UserID: msg.UserID})
	if res.Kind == slashcmd.Reply {
		b.send(ctx, msg, res.Text)
	}
	b.log.InfoContext(ctx, logger.CatApp, "channel /myid answered for user outside whitelist", "channel", msg.Channel, "user_ref", channelUserRef(msg.UserID))
}

// CommandScope identifies one channel caller for /cancel numbering.
func CommandScope(channel, accountID, conversationID, userID string) string {
	return strings.Join([]string{channel, accountID, conversationID, userID}, "\x00")
}

// handleCommand runs the shared slash command dispatcher. It reports whether
// the message was answered; otherwise msg carries the text for the LLM (an
// escaped command loses one slash, /init becomes the init prompt).
func (b *TextBridge) handleCommand(ctx context.Context, msg *Message) bool {
	res := slashcmd.Handle(ctx, slashcmd.Request{
		Channel:        slashcmd.Channel(msg.Channel),
		Text:           msg.Text,
		HasAttachments: len(msg.Attachments) > 0,
		UserID:         msg.UserID,
		Scope:          CommandScope(msg.Channel, msg.AccountID, msg.ConversationID, msg.UserID),
		Target:         SlashTarget(ctx, b.sess, b.version),
	})
	switch res.Kind {
	case slashcmd.Reply:
		b.send(ctx, *msg, res.Text)
		return true
	case slashcmd.Control:
		b.send(ctx, *msg, "/"+string(res.Control)+" is not available on this channel.")
		return true
	default:
		msg.Text = res.Text
		return false
	}
}

func (b *TextBridge) send(ctx context.Context, msg Message, text string) {
	_ = b.Send(ctx, msg, text)
}

// Send sends a text response and returns any error encountered.
func (b *TextBridge) Send(ctx context.Context, msg Message, text string) error {
	start := time.Now()
	err := b.sender.SendText(ctx, msg, text)
	if err != nil {
		b.log.WarnContext(ctx, logger.CatApp, "channel reply failed", "channel", msg.Channel, "text_len", len(text), "duration_ms", time.Since(start).Milliseconds(), "err", err.Error())
		return err
	}
	b.log.InfoContext(ctx, logger.CatApp, "channel reply sent", "channel", msg.Channel, "text_len", len(text), "duration_ms", time.Since(start).Milliseconds())
	return nil
}
