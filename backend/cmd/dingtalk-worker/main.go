package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"tugantry/backend/internal/dingtalkbot"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	clientID := strings.TrimSpace(os.Getenv("DINGTALK_BOT_CLIENT_ID"))
	clientSecret := os.Getenv("DINGTALK_BOT_CLIENT_SECRET")
	cardTemplateID := strings.TrimSpace(os.Getenv("DINGTALK_BOT_CARD_TEMPLATE_ID"))
	workerToken := os.Getenv("DINGTALK_WORKER_TOKEN")
	backendURL := strings.TrimRight(strings.TrimSpace(os.Getenv("BACKEND_URL")), "/")
	listenAddr := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if listenAddr == "" {
		listenAddr = ":8806"
	}
	if clientID == "" || clientSecret == "" || len(workerToken) < 32 || !validBackendURL(backendURL) || len(cardTemplateID) > 200 {
		slog.Error("invalid DingTalk Worker configuration")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	processor := dingtalkbot.NewHTTPProcessor(backendURL, workerToken)
	dingtalkbot.EnableSafeSDKLogging()
	bot := dingtalkbot.New(clientID, clientSecret, cardTemplateID, processor)
	if bot == nil {
		slog.Error("initialize DingTalk Stream client")
		os.Exit(1)
	}
	defer bot.Close()

	var ready atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			http.Error(w, `{"ok":false}`, http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	server := &http.Server{Addr: listenAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("DingTalk Worker health server failed", "error", err)
			stop()
		}
	}()

	if err := bot.Start(ctx); err != nil {
		slog.Error("connect DingTalk Stream", "error", err)
		return
	}
	ready.Store(true)
	slog.Info("DingTalk Worker connected")
	<-ctx.Done()
	ready.Store(false)
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
}

func validBackendURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/")
}
