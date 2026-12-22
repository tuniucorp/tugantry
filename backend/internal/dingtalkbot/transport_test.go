package dingtalkbot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPProcessorStreamsBackendProgressAndResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/v1/dingtalk/messages" || r.Header.Get("Authorization") != "Bearer worker-token" {
			t.Fatalf("unexpected request path=%q authorization=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		var input WorkerRequest
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		if input.Version != WorkerProtocolVersion || input.Message.ID != "message-1" || len(input.Message.Images) != 1 || string(input.Message.Images[0].Data) != "image" {
			t.Fatalf("request=%+v", input)
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		encoder := json.NewEncoder(w)
		_ = encoder.Encode(WorkerEvent{Version: WorkerProtocolVersion, Type: "progress", Content: "正在分析", Status: StatusProcessing})
		_ = encoder.Encode(WorkerEvent{Version: WorkerProtocolVersion, Type: "result", Content: "完成"})
	}))
	defer server.Close()
	processor := NewHTTPProcessor(server.URL, "worker-token")
	var updates []Progress
	reply, err := processor.ProcessDingTalkMessageStream(context.Background(), Message{
		ID: "message-1", OpenConversationID: "cid-test==", SenderStaffID: "staff-1", Text: "分析图片",
		Images: []Image{{Name: "image.png", Data: []byte("image")}},
	}, func(progress Progress) error {
		updates = append(updates, progress)
		return nil
	})
	if err != nil || reply != "完成" || len(updates) != 1 || updates[0].Content != "正在分析" || updates[0].Status != StatusProcessing {
		t.Fatalf("reply=%q updates=%+v err=%v", reply, updates, err)
	}
}
