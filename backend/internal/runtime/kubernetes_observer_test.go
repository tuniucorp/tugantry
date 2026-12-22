package runtime

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
)

type observerTransport func(*http.Request) (*http.Response, error)

func (f observerTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTaskObserversReadWhileExecutionLockIsHeld(t *testing.T) {
	// No tests in this package run in parallel. Keep all requests in memory;
	// production Runtime routes must never be contacted by this regression.
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	for _, engine := range []string{"pi", "codex"} {
		t.Run(engine, func(t *testing.T) {
			k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry", BridgeToken: "test-observer-bridge-token", RequestTimeout: time.Second})
			const owner = "observer-owner"
			name := runtimeName(owner)
			task := TaskRef{ProjectKey: "abcd", Key: "ef12", Engine: engine, RunID: "0123456789abcdef0123456789abcdef"}
			http.DefaultTransport = observerTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("X-TuGantry-Principal") != owner || r.Header.Get("Authorization") == "" {
					return nil, errors.New("missing owner authentication")
				}
				k.mu.Lock()
				active := k.active[name]
				k.mu.Unlock()
				if active < 1 {
					return nil, errors.New("missing observer activity")
				}
				body := `{"turns":[],"hasMore":false}`
				if strings.HasSuffix(r.URL.Path, "/events") {
					body = "{\"seq\":7,\"type\":\"text_delta\",\"data\":\"still running\"}\n{\"seq\":8,\"type\":\"done\",\"data\":{},\"terminal\":true}\n"
				} else if !strings.HasSuffix(r.URL.Path, "/history") {
					return nil, errors.New("unexpected observer side effect")
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			unlock, err := k.acquireControlLock(context.Background(), name+"/"+task.Key)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(MarkRuntimeReady(context.Background(), owner))
			defer cancel()
			result := make(chan error, 1)
			go func() {
				if _, err := k.TaskHistory(ctx, owner, task); err != nil {
					result <- err
					return
				}
				seen := false
				err := k.ResumeTask(ctx, owner, task, func(event Event) error {
					if event.Sequence == 7 {
						seen = true
					}
					return nil
				})
				if !seen {
					result <- errors.New("journal did not replay while Turn lock was held")
					return
				}
				result <- err
			}()
			select {
			case err := <-result:
				unlock()
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				cancel()
				unlock()
				<-result
				t.Fatal("observer blocked on execution lock")
			}
		})
	}
}

// A live Turn owns this lock until completion. Even a disconnected observer
// must not wait for that Turn to finish before it can release its resources.
func TestTaskObserversDoNotWaitForExecutingTurn(t *testing.T) {
	for _, operation := range []string{"history", "resume"} {
		t.Run(operation, func(t *testing.T) {
			k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{
				Namespace: "tugantry", BridgeToken: "test-observer-bridge-token", RequestTimeout: time.Second,
			})
			const owner = "observer-owner"
			task := TaskRef{ProjectKey: "abcd", Key: "ef12", Engine: "codex", RunID: "0123456789abcdef0123456789abcdef"}
			unlock, err := k.acquireControlLock(context.Background(), runtimeName(owner)+"/"+task.Key)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(MarkRuntimeReady(context.Background(), owner))
			cancel()
			result := make(chan error, 1)
			go func() {
				if operation == "history" {
					_, err := k.TaskHistory(ctx, owner, task)
					result <- err
				} else {
					result <- k.ResumeTask(ctx, owner, task, func(Event) error { return ctx.Err() })
				}
			}()
			select {
			case err := <-result:
				unlock()
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected cancellation, got %v", err)
				}
			case <-time.After(time.Second):
				unlock()
				<-result
				t.Fatal("observer waited for the executing Turn control lock")
			}
			k.mu.Lock()
			active := k.active[runtimeName(owner)]
			k.mu.Unlock()
			if active != 0 {
				t.Fatalf("observer leaked %d activity registrations", active)
			}
		})
	}
}
