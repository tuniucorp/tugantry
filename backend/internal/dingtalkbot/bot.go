package dingtalkbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
)

const maxMessageImages = 4

type Image struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

type Message struct {
	ID                 string  `json:"id"`
	OpenConversationID string  `json:"openConversationId"`
	ConversationTitle  string  `json:"conversationTitle"`
	ConversationType   string  `json:"conversationType"`
	SenderCorpID       string  `json:"senderCorpId"`
	SenderStaffID      string  `json:"senderStaffId"`
	Text               string  `json:"text"`
	Images             []Image `json:"images,omitempty"`
	loadImages         func(context.Context) ([]Image, error)
}

func (m Message) HasImages() bool {
	return len(m.Images) > 0 || m.loadImages != nil
}

func (m Message) LoadImages(ctx context.Context) ([]Image, error) {
	if len(m.Images) > 0 {
		if len(m.Images) > maxMessageImages {
			return nil, ErrTooManyImages
		}
		return append([]Image(nil), m.Images...), nil
	}
	if m.loadImages == nil {
		return nil, nil
	}
	return m.loadImages(ctx)
}

type Processor interface {
	ProcessDingTalkMessage(context.Context, Message) (string, error)
}

type Progress struct {
	Content string
	Status  int
}

const (
	StatusProcessing = 1
	StatusInputting  = 2
	StatusFinished   = 3
	StatusExecuting  = 4
	StatusFailed     = 5
)

type StreamingProcessor interface {
	ProcessDingTalkMessageStream(context.Context, Message, func(Progress) error) (string, error)
}

type Bot struct {
	lifetimeOnce sync.Once
	lifetime     context.Context
	stop         context.CancelFunc
	client       *client.StreamClient
	processor    Processor
	reply        func(context.Context, string, []byte) error
	cards        cardPublisher
	platform     *cardClient
}

func New(clientID, clientSecret, cardTemplateID string, processor Processor) *Bot {
	if clientID == "" || clientSecret == "" || processor == nil {
		return nil
	}
	platform := newCardClient(clientID, clientSecret, cardTemplateID)
	b := &Bot{
		client:    client.NewStreamClient(client.WithAppCredential(client.NewAppCredentialConfig(clientID, clientSecret))),
		processor: processor,
		reply:     chatbot.NewChatbotReplier().SimpleReplyText,
		platform:  platform,
	}
	if strings.TrimSpace(cardTemplateID) != "" {
		b.cards = platform
	}
	b.client.RegisterChatBotCallbackRouter(b.receive)
	return b
}

func (b *Bot) turnContext() context.Context {
	b.lifetimeOnce.Do(func() { b.lifetime, b.stop = context.WithCancel(context.Background()) })
	return b.lifetime
}

func (b *Bot) Start(ctx context.Context) error {
	b.turnContext()
	context.AfterFunc(ctx, b.stop)
	return b.client.Start(ctx)
}
func (b *Bot) Close() {
	b.turnContext()
	b.stop()
	if b.client != nil {
		b.client.Close()
	}
}

func (b *Bot) receive(_ context.Context, data *chatbot.BotCallbackDataModel) ([]byte, error) {
	if data != nil {
		slog.Info("received DingTalk bot callback", "conversation_type", data.ConversationType, "message_type", data.Msgtype)
	}
	if data == nil || (data.ConversationType != "1" && data.ConversationType != "2") || (data.ConversationType == "2" && !data.IsInAtList) {
		return []byte(""), nil
	}
	message := Message{
		ID: data.MsgId, OpenConversationID: data.ConversationId, ConversationTitle: data.ConversationTitle,
		ConversationType: data.ConversationType, SenderCorpID: data.SenderCorpId, SenderStaffID: data.SenderStaffId,
	}
	downloadCodes, ok := parseMessageContent(data, &message)
	if !ok {
		return []byte(""), nil
	}
	if len(downloadCodes) > 0 {
		message.loadImages = func(ctx context.Context) ([]Image, error) {
			if len(downloadCodes) > maxMessageImages {
				return nil, ErrTooManyImages
			}
			images := make([]Image, 0, len(downloadCodes))
			for index, code := range downloadCodes {
				image, err := b.platform.downloadMessageImage(ctx, code, index+1)
				if err != nil {
					return nil, err
				}
				images = append(images, image)
			}
			return images, nil
		}
	}
	if message.ID == "" || message.OpenConversationID == "" || message.SenderStaffID == "" || message.Text == "" || len(message.Text) > 64*1024 {
		return []byte(""), nil
	}
	webhook := data.SessionWebhook
	if !validSessionWebhook(webhook, data.SessionWebhookExpiredTime) {
		slog.Warn("reject invalid DingTalk session webhook", "message_id", message.ID)
		return []byte(""), nil
	}
	go func() {
		ctx, cancel := context.WithCancel(b.turnContext())
		defer cancel()
		var card cardSession
		cardFailed := false
		emit := func(progress Progress) error {
			if b.cards == nil || cardFailed {
				return nil
			}
			var err error
			if card == nil {
				card, err = b.cards.Create(ctx, cardTarget{
					ConversationType: message.ConversationType,
					ConversationID:   message.OpenConversationID,
					SenderStaffID:    message.SenderStaffID,
				})
				if err != nil {
					cardFailed = true
					slog.Warn("create DingTalk bot streaming card failed; retaining text fallback", "error", err, "message_id", message.ID)
					return nil
				}
			}
			if err = card.Update(ctx, progress.Content, progress.Status, false); err != nil {
				cardFailed = true
				slog.Warn("update DingTalk bot streaming card failed; retaining text fallback", "error", err, "message_id", message.ID)
			}
			return nil
		}
		var reply string
		var err error
		if processor, ok := b.processor.(StreamingProcessor); ok && b.cards != nil {
			reply, err = processor.ProcessDingTalkMessageStream(ctx, message, emit)
		} else {
			reply, err = b.processor.ProcessDingTalkMessage(ctx, message)
		}
		if err != nil {
			slog.Warn("process DingTalk task message failed", "error", err, "message_id", message.ID, "conversation_type", message.ConversationType)
		}
		reply = strings.TrimSpace(reply)
		if reply == "" {
			return
		}
		if len(reply) > 16000 {
			reply = reply[:16000] + "\n\n[回复过长，已截断]"
		}
		if card != nil && !cardFailed {
			status := StatusFinished
			if err != nil {
				status = StatusFailed
			}
			if cardErr := card.Update(ctx, reply, status, true); cardErr == nil {
				return
			} else {
				slog.Warn("finish DingTalk bot streaming card failed; retaining text fallback", "error", cardErr, "message_id", message.ID)
			}
		}
		replyCtx, stopReply := context.WithTimeout(ctx, 30*time.Second)
		defer stopReply()
		if err = b.reply(replyCtx, webhook, []byte(reply)); err != nil {
			slog.Warn("reply DingTalk task message failed", "error", err, "message_id", message.ID, "conversation_type", message.ConversationType)
		}
	}()
	return []byte(""), nil
}

type callbackContent struct {
	DownloadCode        string             `json:"downloadCode"`
	PictureDownloadCode string             `json:"pictureDownloadCode"`
	RichText            []callbackRichText `json:"richText"`
}

type callbackRichText struct {
	Text                string `json:"text"`
	DownloadCode        string `json:"downloadCode"`
	PictureDownloadCode string `json:"pictureDownloadCode"`
}

func parseMessageContent(data *chatbot.BotCallbackDataModel, message *Message) ([]string, bool) {
	switch data.Msgtype {
	case "text":
		message.Text = strings.TrimSpace(data.Text.Content)
		return nil, message.Text != ""
	case "picture", "richText":
		raw, err := json.Marshal(data.Content)
		if err != nil {
			return nil, false
		}
		var content callbackContent
		if json.Unmarshal(raw, &content) != nil {
			return nil, false
		}
		codes := make([]string, 0, maxMessageImages)
		text := make([]string, 0, len(content.RichText))
		if data.Msgtype == "picture" {
			if code, ok := validDownloadCode(firstNonEmpty(content.DownloadCode, content.PictureDownloadCode)); ok {
				codes = append(codes, code)
			}
		} else {
			for _, item := range content.RichText {
				if value := strings.TrimSpace(item.Text); value != "" {
					text = append(text, value)
				}
				if code, ok := validDownloadCode(firstNonEmpty(item.DownloadCode, item.PictureDownloadCode)); ok {
					codes = append(codes, code)
				}
			}
		}
		message.Text = strings.TrimSpace(strings.Join(text, "\n"))
		if message.Text == "" && len(codes) > 0 {
			message.Text = "请分析这些图片。"
		}
		return codes, message.Text != ""
	default:
		return nil, false
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func validDownloadCode(value string) (string, bool) {
	if value == "" || len(value) > 4096 {
		return "", false
	}
	for _, r := range value {
		if r <= ' ' || r == 0x7f {
			return "", false
		}
	}
	return value, true
}

func validSessionWebhook(raw string, expiresAtMillis int64) bool {
	if expiresAtMillis > 0 && time.Now().UnixMilli() >= expiresAtMillis {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "dingtalk.com" || strings.HasSuffix(host, ".dingtalk.com")
}

var ErrUnauthorized = errors.New("dingtalk sender is not authorized for the shared task")
var ErrTooManyImages = fmt.Errorf("DingTalk message contains more than %d images", maxMessageImages)
