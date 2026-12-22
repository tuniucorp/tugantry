package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	zhihuadapter "tugantry/backend/internal/integrations/zhihu"
	"tugantry/backend/internal/toolworker"
)

type zhihuHTTPAgent struct {
	*fakeAgent
}

func (a *zhihuHTTPAgent) AuthenticateZhihuRuntime(_ context.Context, principal, token string) bool {
	return principal == "employee-a" && token == "employee-runtime-token"
}

func TestZhihuWorkerRouteReauthorizesAndUsesReviewedOperations(t *testing.T) {
	var calls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/mcp/zhihu_search/v1/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "event: endpoint\ndata: /api/mcp/zhihu_search/v1/message?sessionId=s1\n\n")
			flusher.Flush()
			<-r.Context().Done()
		case r.Method == http.MethodPost && r.URL.Path == "/api/mcp/zhihu_search/v1/message":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch req["method"] {
			case "initialize":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}`))
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/call":
				calls++
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`))
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	agent := &zhihuHTTPAgent{fakeAgent: &fakeAgent{}}
	server := devServer(agent)
	server.zhihu = zhihuadapter.New(zhihuadapter.Config{
		BaseURL:      upstream.URL,
		AccessSecret: "test-zhihu-secret",
		AllowPrivate: true,
		Timeout:      time.Second,
	})

	read := requestZhihu(t, server, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"call", "search-zhihu", `{"query":"上海酒店"}`}})
	if read.Code != http.StatusOK || calls != 1 {
		t.Fatalf("read status=%d calls=%d body=%s", read.Code, calls, read.Body.String())
	}
	unreviewed := requestZhihu(t, server, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"call", "profile", `{}`}})
	if unreviewed.Code != http.StatusForbidden || calls != 1 {
		t.Fatalf("unreviewed status=%d calls=%d", unreviewed.Code, calls)
	}
	injected := requestZhihu(t, server, "employee-a", "employee-runtime-token", toolworker.Request{Argv: []string{"call", "hot", `{}`}, Environment: map[string]string{"ZHIHU_ACCESS_SECRET": "attacker"}})
	if injected.Code != http.StatusBadRequest || calls != 1 {
		t.Fatalf("injection status=%d calls=%d", injected.Code, calls)
	}
	unauthorized := requestZhihu(t, server, "employee-a", "wrong", toolworker.Request{Argv: []string{"call", "hot", `{}`}})
	if unauthorized.Code != http.StatusUnauthorized || calls != 1 {
		t.Fatalf("unauthorized status=%d calls=%d", unauthorized.Code, calls)
	}
}

func requestZhihu(t *testing.T, server *Server, principal, token string, input toolworker.Request) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/internal/v1/zhihu/execute", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-TuGantry-Principal", principal)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	return response
}
