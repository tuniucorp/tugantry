package dingtalkbot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestPlatformCardUsesBotCredentialsAndGroupSpace(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["appKey"] != "ding-client" || body["appSecret"] != "secret" {
				t.Errorf("token body=%v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "token", "expireIn": 7200})
			return
		}
		if r.Header.Get("x-acs-dingtalk-access-token") != "token" {
			t.Errorf("missing app access token")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
	}))
	defer server.Close()
	oldBase := dingTalkAPIBase
	dingTalkAPIBase = server.URL
	t.Cleanup(func() { dingTalkAPIBase = oldBase })

	client := newCardClient("ding-client", "secret", "template.schema")
	session, err := client.Create(context.Background(), cardTarget{ConversationType: "2", ConversationID: "cid-test-group=="})
	if err != nil {
		t.Fatal(err)
	}
	if err = session.Update(context.Background(), "正在分析", StatusProcessing, false); err != nil {
		t.Fatal(err)
	}
	if err = session.Update(context.Background(), "最终回答", StatusFinished, true); err != nil {
		t.Fatal(err)
	}
	wantCalls := []string{
		"POST /v1.0/oauth2/accessToken",
		"POST /v1.0/card/instances",
		"POST /v1.0/card/instances/deliver",
		"PUT /v1.0/card/instances",
		"PUT /v1.0/card/instances",
		"PUT /v1.0/card/streaming",
		"PUT /v1.0/card/instances",
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("calls=%v", calls)
	}
	for i := range wantCalls {
		if calls[i] != wantCalls[i] {
			t.Fatalf("calls=%v", calls)
		}
	}
	if bodies[0]["cardTemplateId"] != "template.schema" {
		t.Fatalf("create body=%v", bodies[0])
	}
	if bodies[1]["openSpaceId"] != "dtv1.card//IM_GROUP.cid-test-group==" {
		t.Fatalf("delivery body=%v", bodies[1])
	}
	model, _ := bodies[1]["imGroupOpenDeliverModel"].(map[string]any)
	if model["robotCode"] != "ding-client" {
		t.Fatalf("delivery model=%v", model)
	}
}

func TestPlatformCardUsesRobotSpaceForSingleChat(t *testing.T) {
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "token", "expireIn": 7200})
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
	}))
	defer server.Close()
	oldBase := dingTalkAPIBase
	dingTalkAPIBase = server.URL
	t.Cleanup(func() { dingTalkAPIBase = oldBase })

	client := newCardClient("ding-client", "secret", "template.schema")
	if _, err := client.Create(context.Background(), cardTarget{ConversationType: "1", SenderStaffID: "staff-1"}); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 {
		t.Fatalf("bodies=%v", bodies)
	}
	if _, ok := bodies[0]["imRobotOpenSpaceModel"]; !ok {
		t.Fatalf("create body=%v", bodies[0])
	}
	if _, ok := bodies[0]["imGroupOpenSpaceModel"]; ok {
		t.Fatalf("single-chat create contains group model: %v", bodies[0])
	}
	if bodies[1]["openSpaceId"] != "dtv1.card//IM_ROBOT.staff-1" {
		t.Fatalf("delivery body=%v", bodies[1])
	}
	model, _ := bodies[1]["imRobotOpenDeliverModel"].(map[string]any)
	if model["robotCode"] != "ding-client" || model["spaceType"] != "IM_ROBOT" {
		t.Fatalf("delivery model=%v", model)
	}
}

func TestPlatformCardRejectsInvalidConversationAndBusinessFailure(t *testing.T) {
	client := newCardClient("ding-client", "secret", "template.schema")
	if _, err := client.Create(context.Background(), cardTarget{ConversationType: "2", ConversationID: "bad id"}); err == nil {
		t.Fatal("expected invalid conversation ID")
	}
	if _, err := client.Create(context.Background(), cardTarget{ConversationType: "1", SenderStaffID: "bad staff"}); err == nil {
		t.Fatal("expected invalid staff ID")
	}
	if _, err := client.Create(context.Background(), cardTarget{ConversationType: "3", SenderStaffID: "staff-1"}); err == nil {
		t.Fatal("expected invalid conversation type")
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			_ = json.NewEncoder(w).Encode(map[string]any{"accessToken": "token", "expireIn": 7200})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false})
	}))
	defer server.Close()
	oldBase := dingTalkAPIBase
	dingTalkAPIBase = server.URL
	t.Cleanup(func() { dingTalkAPIBase = oldBase })
	client.httpClient.Timeout = time.Second
	if _, err := client.Create(context.Background(), cardTarget{ConversationType: "2", ConversationID: "cid-test-group=="}); err == nil {
		t.Fatal("expected card API business failure")
	}
}
