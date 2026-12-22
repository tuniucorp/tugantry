package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/dingtalkbot"
	"tugantry/backend/internal/wecomidentity"
	"tugantry/backend/internal/workspace"
)

func TestDingTalkPairingConsumesCodeAndLinksTrustedSender(t *testing.T) {
	store, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	codec, err := wecomidentity.NewForChannel(strings.Repeat("s", 32), "dingtalk")
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{cfg: config.Config{DingTalkBotClientID: "robot", DingTalkWorkerToken: strings.Repeat("d", 32)}, workspace: store, dingTalkIdentityCodec: codec}
	ctx := context.Background()
	owner := workspace.DirectoryUser{Subject: "subject", ResourceKey: "resource", Username: "employee", DisplayName: "员工"}
	if err = store.UpsertDirectoryUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	code := "ABCDEFGHJK"
	if err = store.PutDingTalkPairingCode(ctx, workspace.DingTalkPairingCode{CodeHash: codec.PairingCodeHash(code), Owner: owner.ResourceKey, SessionID: "session", ExpiresAt: time.Now().UTC().Add(time.Minute).Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	message := dingtalkbot.Message{ID: "message-1", ConversationType: "1", OpenConversationID: "cid-single==", SenderCorpID: "corp", SenderStaffID: "staff", Text: "绑定 ABCDE-FGHJK"}
	reply, err := server.ProcessDingTalkMessage(ctx, message)
	if err != nil || !strings.Contains(reply, "绑定成功") {
		t.Fatalf("reply=%q err=%v", reply, err)
	}
	linked, err := store.DingTalkOwnerByLookup(ctx, codec.Lookup("corp", "staff"))
	if err != nil || linked.ResourceKey != owner.ResourceKey {
		t.Fatalf("linked=%+v err=%v", linked, err)
	}
	message.ID = "message-2"
	if _, err = server.ProcessDingTalkMessage(ctx, message); err == nil {
		t.Fatal("pairing code must not be reusable")
	}
	imageReply, err := server.ProcessDingTalkMessage(ctx, dingtalkbot.Message{
		ID: "message-3", ConversationType: "1", OpenConversationID: "cid-single==", SenderCorpID: "corp", SenderStaffID: "staff",
		Text: "分析图片", Images: []dingtalkbot.Image{{Name: "image.png", Data: []byte("not materialized")}},
	})
	if err != nil || !strings.Contains(imageReply, "只支持文本消息") {
		t.Fatalf("image reply=%q err=%v", imageReply, err)
	}
}

func TestDingTalkPairingCommandIsStrict(t *testing.T) {
	valid := dingtalkbot.Message{Text: "绑定 ABCDE-FGHJK"}
	if code, ok := dingTalkPairingCodeFromMessage(valid); !ok || code != "ABCDEFGHJK" {
		t.Fatalf("code=%q ok=%v", code, ok)
	}
	for _, text := range []string{"请绑定 ABCDE-FGHJK", "绑定 OOOOO-OOOOO", "绑定"} {
		if _, ok := dingTalkPairingCodeFromMessage(dingtalkbot.Message{Text: text}); ok {
			t.Fatalf("accepted %q", text)
		}
	}
}
