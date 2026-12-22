package toolworker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/observability"
)

func TestClientPreservesOnlySafeWorkerErrorCode(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{name: "safe", body: `{"error":"wecom_media_upload_failed","detail":"secret upstream response"}`, want: "wecom_media_upload_failed"},
		{name: "unsafe", body: `{"error":"token=do-not-log"}`, want: ""},
		{name: "oversized", body: `{"error":"` + strings.Repeat("a", 97) + `"}`, want: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(observability.TraceHeader) != "0123456789abcdef0123456789abcdef" || r.Header.Get(observability.TaskHeader) != "task-1" || r.Header.Get(observability.RunHeader) != "run-1" || r.Header.Get(observability.DomainUsernameHeader) != "alice" {
					t.Fatalf("missing correlation headers: %+v", r.Header)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(test.body))
			}))
			defer worker.Close()
			client := NewClient(worker.URL, strings.Repeat("w", 32), time.Second)
			ctx := observability.WithCorrelation(context.Background(), observability.Correlation{TraceID: "0123456789abcdef0123456789abcdef", TaskID: "task-1", RunID: "run-1", Username: "alice"})
			_, err := client.Execute(ctx, Request{Argv: []string{"identity", "whoami"}})
			var workerErr *WorkerError
			if !errors.As(err, &workerErr) || workerErr.StatusCode != http.StatusBadGateway || ErrorCode(err) != test.want {
				t.Fatalf("err=%v workerErr=%+v code=%q", err, workerErr, ErrorCode(err))
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token") {
				t.Fatalf("error leaked response body: %v", err)
			}
		})
	}
}

func TestWeComFileBudgetComesFromContextAndCancelsOneRequest(t *testing.T) {
	seen := make(chan int, 1)
	stopped := make(chan struct{})
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		budget, _ := strconv.Atoi(r.Header.Get("X-TuGantry-Wecom-Budget-Ms"))
		_, _ = io.Copy(io.Discard, r.Body)
		seen <- budget
		<-r.Context().Done()
		close(stopped)
	}))
	defer worker.Close()
	client := NewClient(worker.URL, strings.Repeat("w", 32), time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.ExecuteFile(ctx, FileRequest{Argv: []string{"tugantry", "file", "send-staged"}})
		done <- err
	}()
	budget := <-seen
	if budget < 14000 || budget > 15000 {
		t.Fatalf("budget=%d", budget)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("Worker context not cancelled")
	}
}

func TestWeComBudgetCompatibilityAndExhaustion(t *testing.T) {
	seen := make(chan string, 3)
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("X-TuGantry-Wecom-Budget-Ms")
		_, _ = w.Write([]byte(`{"exitCode":0,"stdout":"{}","stderr":""}`))
	}))
	defer worker.Close()
	client := NewClient(worker.URL, strings.Repeat("w", 32), time.Second)
	_, _ = client.ExecuteFile(context.Background(), FileRequest{Argv: []string{"tugantry", "file", "stage"}})
	_, _ = client.Execute(context.Background(), Request{Argv: []string{"identity", "whoami"}})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := client.ExecuteFile(ctx, FileRequest{Argv: []string{"tugantry", "file", "send-staged"}})
	if ErrorCode(err) != "wecom_media_upload_failed" || len(seen) != 2 || <-seen != "50000" || <-seen != "" {
		t.Fatalf("seen=%v err=%v", seen, err)
	}
}
