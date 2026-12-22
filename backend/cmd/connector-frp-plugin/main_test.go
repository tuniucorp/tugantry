package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConnectorPluginSidecarAddsCredentialAndRestrictsOperations(t *testing.T) {
	var authorization, operation string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization, operation = r.Header.Get("Authorization"), r.URL.Query().Get("op")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"reject":false,"unchange":true}`)
	}))
	defer upstream.Close()
	target, err := connectorPluginTarget(upstream.URL + "/internal/v1/connectors/frp/auth")
	if err != nil {
		t.Fatal(err)
	}
	handler := connectorPluginHandler(target, "worker-token-012345678901234567890123", upstream.Client())
	request := httptest.NewRequest(http.MethodPost, "/handler?version=0.1.0&op=Login", strings.NewReader(`{"version":"0.1.0","op":"Login","content":{}}`))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || authorization != "Bearer worker-token-012345678901234567890123" || operation != "Login" {
		t.Fatalf("status=%d authorization=%q operation=%q", response.Code, authorization, operation)
	}
	for _, path := range []string{"/handler?version=0.1.0&op=NewUserConn", "/other?version=0.1.0&op=Login"} {
		request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		response = httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Fatalf("path=%s status=%d", path, response.Code)
		}
	}
}

func TestConnectorPluginTargetIsFixed(t *testing.T) {
	for _, raw := range []string{"https://backend.test/internal/v1/connectors/frp/auth?token=x", "https://user:pass@backend.test/internal/v1/connectors/frp/auth", "https://backend.test/other"} {
		if _, err := connectorPluginTarget(raw); err == nil {
			t.Fatalf("accepted target %q", raw)
		}
	}
}

func TestConnectorPluginTokenNormalizesTrailingNewline(t *testing.T) {
	want := "worker-token-012345678901234567890123"
	got, err := connectorPluginToken("  " + want + "\n")
	if err != nil || got != want {
		t.Fatalf("token=%q err=%v", got, err)
	}
	for _, raw := range []string{"short", strings.Repeat("t", 32) + "\ninvalid"} {
		if _, err = connectorPluginToken(raw); err == nil {
			t.Fatalf("accepted invalid token %q", raw)
		}
	}
}
