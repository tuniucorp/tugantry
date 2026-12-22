package main

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const maxPluginBody = 64 << 10

func main() {
	listen := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if listen == "" {
		listen = "127.0.0.1:9000"
	}
	target, err := connectorPluginTarget(os.Getenv("CONNECTOR_BACKEND_PLUGIN_URL"))
	token, tokenErr := connectorPluginToken(os.Getenv("CONNECTOR_FRP_PLUGIN_TOKEN"))
	if err != nil || tokenErr != nil {
		slog.Error("connector FRP plugin configuration is invalid")
		os.Exit(1)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	handler := connectorPluginHandler(target, token, client)
	server := &http.Server{Addr: listen, Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	slog.Info("connector FRP plugin sidecar listening", "address", listen)
	if err = server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		slog.Error("connector FRP plugin stopped", "error", err)
		os.Exit(1)
	}
}

func connectorPluginToken(raw string) (string, error) {
	token := strings.TrimSpace(raw)
	if len(token) < 32 || strings.ContainsAny(token, " \t\r\n\v\f\x00") {
		return "", errors.New("invalid connector FRP plugin token")
	}
	return token, nil
}

func connectorPluginTarget(raw string) (*url.URL, error) {
	target, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || target.Path != "/internal/v1/connectors/frp/auth" {
		return nil, errors.New("invalid connector backend plugin URL")
	}
	return target, nil
}

func connectorPluginHandler(target *url.URL, token string, client *http.Client) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op := r.URL.Query().Get("op")
		if r.Method != http.MethodPost || r.URL.Path != "/handler" || (op != "Login" && op != "NewProxy") || r.URL.Query().Get("version") == "" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxPluginBody+1))
		if err != nil || len(body) == 0 || len(body) > maxPluginBody {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		requestURL := *target
		requestURL.RawQuery = r.URL.RawQuery
		request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, requestURL.String(), strings.NewReader(string(body)))
		if err != nil {
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		if requestID := strings.TrimSpace(r.Header.Get("X-Frp-Reqid")); len(requestID) <= 128 && !strings.ContainsAny(requestID, "\r\n\x00") {
			request.Header.Set("X-Frp-Reqid", requestID)
		}
		response, err := client.Do(request)
		if err != nil {
			slog.Warn("connector FRP plugin upstream request failed", "operation", op, "error", err)
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxPluginBody+1))
		if err != nil || len(responseBody) > maxPluginBody {
			http.Error(w, "invalid upstream response", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(responseBody)
	})
}
