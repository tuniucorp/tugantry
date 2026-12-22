package dingtalkbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

type fakeProcessor struct {
	reply string
	err   error
}

type imageProcessor struct {
	messages chan Message
}

func (f imageProcessor) ProcessDingTalkMessage(_ context.Context, message Message) (string, error) {
	f.messages <- message
	return "收到图片", nil
}

type fakeCardPublisher struct {
	session *fakeCardSession
	targets chan cardTarget
	err     error
}

func (f *fakeCardPublisher) Create(_ context.Context, target cardTarget) (cardSession, error) {
	if f.targets != nil {
		f.targets <- target
	}
	return f.session, f.err
}

type fakeCardSession struct {
	updates chan Progress
}

func (f *fakeCardSession) Update(_ context.Context, content string, status int, _ bool) error {
	f.updates <- Progress{Content: content, Status: status}
	return nil
}

type fakeStreamingProcessor struct{}

func (fakeStreamingProcessor) ProcessDingTalkMessage(context.Context, Message) (string, error) {
	return "unused", nil
}

func (fakeStreamingProcessor) ProcessDingTalkMessageStream(_ context.Context, _ Message, emit func(Progress) error) (string, error) {
	_ = emit(Progress{Content: "正在分析", Status: StatusProcessing})
	_ = emit(Progress{Content: "部分回答", Status: StatusInputting})
	return "最终回答", nil
}

func (f fakeProcessor) ProcessDingTalkMessage(context.Context, Message) (string, error) {
	return f.reply, f.err
}

func TestBotStreamsThroughPlatformCardWithoutTextDuplicate(t *testing.T) {
	updates := make(chan Progress, 3)
	textReplies := make(chan string, 1)
	bot := &Bot{
		processor: fakeStreamingProcessor{},
		cards:     &fakeCardPublisher{session: &fakeCardSession{updates: updates}},
		reply: func(_ context.Context, _ string, content []byte) error {
			textReplies <- string(content)
			return nil
		},
	}
	if _, err := bot.receive(context.Background(), &chatbot.BotCallbackDataModel{
		ConversationType: "2", IsInAtList: true, Msgtype: "text", MsgId: "message-card-1",
		ConversationId: "cid-test-group==", SenderStaffId: "staff-1",
		Text: chatbot.BotCallbackDataTextModel{Content: "你好"}, SessionWebhook: "https://oapi.dingtalk.com/robot/sendBySession",
		SessionWebhookExpiredTime: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	var got []Progress
	for len(got) < 3 {
		select {
		case update := <-updates:
			got = append(got, update)
		case <-time.After(time.Second):
			t.Fatalf("card updates=%v", got)
		}
	}
	if got[0].Status != StatusProcessing || got[1].Status != StatusInputting ||
		got[2].Status != StatusFinished || got[2].Content != "最终回答" {
		t.Fatalf("card updates=%v", got)
	}
	select {
	case reply := <-textReplies:
		t.Fatalf("unexpected duplicate text reply %q", reply)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestBotStreamsSingleChatThroughRobotCard(t *testing.T) {
	updates := make(chan Progress, 3)
	targets := make(chan cardTarget, 1)
	textReplies := make(chan string, 1)
	bot := &Bot{
		processor: fakeStreamingProcessor{},
		cards: &fakeCardPublisher{
			session: &fakeCardSession{updates: updates},
			targets: targets,
		},
		reply: func(_ context.Context, _ string, content []byte) error {
			textReplies <- string(content)
			return nil
		},
	}
	if _, err := bot.receive(context.Background(), &chatbot.BotCallbackDataModel{
		ConversationType: "1", IsInAtList: false, Msgtype: "text", MsgId: "message-card-single-1",
		ConversationId: "cid-test-single==", SenderStaffId: "staff-1",
		Text: chatbot.BotCallbackDataTextModel{Content: "你好"}, SessionWebhook: "https://oapi.dingtalk.com/robot/sendBySession",
		SessionWebhookExpiredTime: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case target := <-targets:
		if target.ConversationType != "1" || target.SenderStaffID != "staff-1" || target.ConversationID != "cid-test-single==" {
			t.Fatalf("target=%+v", target)
		}
	case <-time.After(time.Second):
		t.Fatal("single-chat card was not created")
	}
	var got []Progress
	for len(got) < 3 {
		select {
		case update := <-updates:
			got = append(got, update)
		case <-time.After(time.Second):
			t.Fatalf("card updates=%v", got)
		}
	}
	if got[0].Status != StatusProcessing || got[1].Status != StatusInputting || got[2].Status != StatusFinished {
		t.Fatalf("card updates=%v", got)
	}
	select {
	case reply := <-textReplies:
		t.Fatalf("unexpected duplicate text reply %q", reply)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestBotFallsBackToSingleChatSessionWebhookWhenCardCreationFails(t *testing.T) {
	replies := make(chan string, 1)
	bot := &Bot{
		processor: fakeStreamingProcessor{},
		cards:     &fakeCardPublisher{err: errors.New("card unavailable")},
		reply: func(_ context.Context, _ string, content []byte) error {
			replies <- string(content)
			return nil
		},
	}
	if _, err := bot.receive(context.Background(), &chatbot.BotCallbackDataModel{
		ConversationType: "1", Msgtype: "text", MsgId: "message-card-single-fallback",
		ConversationId: "cid-test-single==", SenderStaffId: "staff-1",
		Text: chatbot.BotCallbackDataTextModel{Content: "你好"}, SessionWebhook: "https://oapi.dingtalk.com/robot/sendBySession",
		SessionWebhookExpiredTime: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-replies:
		if reply != "最终回答" {
			t.Fatalf("reply=%q", reply)
		}
	case <-time.After(time.Second):
		t.Fatal("single-chat text fallback missing")
	}
}

func TestValidSessionWebhook(t *testing.T) {
	future := time.Now().Add(time.Minute).UnixMilli()
	for _, test := range []struct {
		name string
		url  string
		exp  int64
		want bool
	}{
		{"official host", "https://oapi.dingtalk.com/robot/sendBySession", future, true},
		{"lookalike host", "https://oapi.dingtalk.com.evil.example/robot/send", future, false},
		{"plain http", "http://oapi.dingtalk.com/robot/send", future, false},
		{"expired", "https://oapi.dingtalk.com/robot/send", time.Now().Add(-time.Second).UnixMilli(), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validSessionWebhook(test.url, test.exp); got != test.want {
				t.Fatalf("validSessionWebhook()=%v want %v", got, test.want)
			}
		})
	}
}

func TestBotRepliesThroughTheCallbackSessionWebhook(t *testing.T) {
	type replyCall struct {
		webhook string
		content string
	}
	calls := make(chan replyCall, 1)
	bot := &Bot{
		processor: fakeProcessor{reply: "Agent 回答"},
		reply: func(_ context.Context, webhook string, content []byte) error {
			calls <- replyCall{webhook: webhook, content: string(content)}
			return nil
		},
	}
	webhook := "https://oapi.dingtalk.com/robot/sendBySession"
	if _, err := bot.receive(context.Background(), &chatbot.BotCallbackDataModel{
		ConversationType:          "2",
		IsInAtList:                true,
		Msgtype:                   "text",
		MsgId:                     "message-1",
		ConversationId:            "cid-test-group==",
		SenderStaffId:             "staff-1",
		Text:                      chatbot.BotCallbackDataTextModel{Content: "你好"},
		SessionWebhook:            webhook,
		SessionWebhookExpiredTime: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case call := <-calls:
		if call.webhook != webhook || call.content != "Agent 回答" {
			t.Fatalf("reply call=%+v", call)
		}
	case <-time.After(time.Second):
		t.Fatal("bot did not reply through the session webhook")
	}
}

func TestBotAcceptsSingleChatWithoutAtAndPreservesTrustedIdentity(t *testing.T) {
	messages := make(chan Message, 1)
	replies := make(chan string, 1)
	bot := &Bot{
		processor: imageProcessor{messages: messages},
		reply:     func(_ context.Context, _ string, content []byte) error { replies <- string(content); return nil },
	}
	if _, err := bot.receive(context.Background(), &chatbot.BotCallbackDataModel{
		ConversationType: "1", IsInAtList: false, Msgtype: "text", MsgId: "single-1",
		ConversationId: "cid-single==", SenderCorpId: "corp-1", SenderStaffId: "staff-1",
		Text:           chatbot.BotCallbackDataTextModel{Content: "绑定 ABCDE-FGHJK"},
		SessionWebhook: "https://oapi.dingtalk.com/robot/sendBySession", SessionWebhookExpiredTime: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case message := <-messages:
		if message.ConversationType != "1" || message.SenderCorpID != "corp-1" || message.SenderStaffID != "staff-1" {
			t.Fatalf("message=%+v", message)
		}
	case <-time.After(time.Second):
		t.Fatal("single-chat message was not processed")
	}
}

func TestBotAcceptsPictureAndDefersDownloadUntilProcessing(t *testing.T) {
	originalBase := dingTalkAPIBase
	defer func() { dingTalkAPIBase = originalBase }()
	var fileCalls int
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/oauth2/accessToken":
			_, _ = io.WriteString(w, `{"accessToken":"token","expireIn":7200}`)
		case "/v1.0/robot/messageFiles/download":
			fileCalls++
			if r.Header.Get("x-acs-dingtalk-access-token") != "token" {
				t.Errorf("missing access token")
			}
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["downloadCode"] != "download-code" || body["robotCode"] != "robot-id" {
				t.Errorf("download payload=%v", body)
			}
			_, _ = io.WriteString(w, `{"downloadUrl":"`+dingTalkAPIBase+`/image"}`)
		case "/image":
			if r.Header.Get("x-acs-dingtalk-access-token") != "" {
				t.Errorf("credential leaked to download URL")
			}
			_, _ = w.Write([]byte("image-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	dingTalkAPIBase = api.URL

	messages := make(chan Message, 1)
	replies := make(chan string, 1)
	bot := &Bot{
		processor: imageProcessor{messages: messages},
		platform:  newCardClient("robot-id", "secret", ""),
		reply: func(_ context.Context, _ string, content []byte) error {
			replies <- string(content)
			return nil
		},
	}
	if _, err := bot.receive(context.Background(), &chatbot.BotCallbackDataModel{
		ConversationType: "2", IsInAtList: true, Msgtype: "picture", MsgId: "picture-1",
		ConversationId: "cid-picture==", SenderStaffId: "staff-1",
		Content:                   map[string]any{"pictureDownloadCode": "download-code"},
		SessionWebhook:            "https://oapi.dingtalk.com/robot/sendBySession",
		SessionWebhookExpiredTime: time.Now().Add(time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	var message Message
	select {
	case message = <-messages:
	case <-time.After(time.Second):
		t.Fatal("picture message was not processed")
	}
	if fileCalls != 0 || !message.HasImages() || message.Text != "请分析这些图片。" {
		t.Fatalf("message=%+v fileCalls=%d", message, fileCalls)
	}
	images, err := message.LoadImages(context.Background())
	if err != nil || len(images) != 1 || string(images[0].Data) != "image-bytes" || fileCalls != 1 {
		t.Fatalf("images=%+v calls=%d err=%v", images, fileCalls, err)
	}
	select {
	case reply := <-replies:
		if reply != "收到图片" {
			t.Fatalf("reply=%q", reply)
		}
	case <-time.After(time.Second):
		t.Fatal("picture reply missing")
	}
}

func TestParseRichTextCollectsTextAndPictures(t *testing.T) {
	message := Message{}
	codes, ok := parseMessageContent(&chatbot.BotCallbackDataModel{
		Msgtype: "richText",
		Content: map[string]any{"richText": []any{
			map[string]any{"text": "请看"},
			map[string]any{"downloadCode": "image-one"},
			map[string]any{"pictureDownloadCode": "image-two"},
		}},
	}, &message)
	if !ok || message.Text != "请看" || strings.Join(codes, ",") != "image-one,image-two" {
		t.Fatalf("ok=%v text=%q codes=%v", ok, message.Text, codes)
	}
}

func TestParseRichTextAcceptsTextWithoutPictures(t *testing.T) {
	message := Message{}
	codes, ok := parseMessageContent(&chatbot.BotCallbackDataModel{
		Msgtype: "richText",
		Content: map[string]any{"richText": []any{
			map[string]any{"text": "第一段"},
			map[string]any{"text": "第二段"},
		}},
	}, &message)
	if !ok || message.Text != "第一段\n第二段" || len(codes) != 0 {
		t.Fatalf("ok=%v text=%q codes=%v", ok, message.Text, codes)
	}
}

func TestDownloadURLAllowsOfficialHTTPAssetHostsOnly(t *testing.T) {
	for _, test := range []struct {
		url  string
		want bool
	}{
		{"http://wukong-file.oss-cn-hangzhou.aliyuncs.com/file?signature=test", true},
		{"http://static.dingtalk.com/file", true},
		{"http://example.com/file", false},
		{"http://aliyuncs.com.evil.example/file", false},
		{"http://127.0.0.1/file", false},
		{"https://temporary.example.com/file", true},
	} {
		if got := validDownloadURL(test.url); got != test.want {
			t.Errorf("validDownloadURL(%q)=%v want %v", test.url, got, test.want)
		}
	}
}
