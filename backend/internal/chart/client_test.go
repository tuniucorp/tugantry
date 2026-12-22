package chart

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientAuthenticatesAndDecodesResult(t *testing.T) {
	token := "0123456789abcdef0123456789abcdef"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Path != "/v1/render" {
			t.Fatalf("unexpected worker request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"format":"png","mimeType":"image/png","width":640,"height":360,"data":"iVBORw0KGgo="}`))
	}))
	defer server.Close()
	result, err := NewClient(server.URL, token, time.Second).Render(context.Background(), []byte(`{"spec":{}}`))
	if err != nil || result.Format != "png" || result.Width != 640 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}
