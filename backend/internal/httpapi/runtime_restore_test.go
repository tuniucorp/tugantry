package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/config"
	"tugantry/backend/internal/runtime"
)

type preparingRestoreAgent struct {
	fakeAgent
	prepareErr error
}

func (a *preparingRestoreAgent) PrepareWarm(_ context.Context, _ string) (runtime.RuntimeStatus, error) {
	return runtime.RuntimeStatus{State: "storage_restoring", Progress: 20, AttemptID: strings.Repeat("a", 32)}, a.prepareErr
}

func TestRuntimeInitializeReturnsNewAttemptInsteadOfPreviousFailure(t *testing.T) {
	agent := &preparingRestoreAgent{fakeAgent: fakeAgent{runtimeStatus: runtime.RuntimeStatus{State: "failed", Progress: 0}, warmStarted: make(chan string, 1)}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialize", nil)
	req.Header.Set("Origin", "http://tugantry.test")
	req.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"state":"storage_restoring"`) || !strings.Contains(response.Body.String(), `"attemptId"`) {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	select {
	case <-agent.warmStarted:
	case <-time.After(time.Second):
		t.Fatal("worker not started")
	}
}

func TestRuntimeInitializeDoesNotStartWorkerWhenDurablePreparationFails(t *testing.T) {
	agent := &preparingRestoreAgent{fakeAgent: fakeAgent{runtimeStatus: runtime.RuntimeStatus{State: "failed"}, warmStarted: make(chan string, 1)}, prepareErr: errors.New("private database failure")}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/runtime/initialize", nil)
	req.Header.Set("Origin", "http://tugantry.test")
	req.AddCookie(cookie)
	response := httptest.NewRecorder()
	s.Handler().ServeHTTP(response, req)
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "private database") {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	select {
	case <-agent.warmStarted:
		t.Fatal("worker started after failed admission")
	default:
	}
}

func TestRuntimeWarmupDeadlinePreservesConfiguredColdRestoreBudget(t *testing.T) {
	cfg := config.Config{RuntimeStartTimeout: 3 * time.Minute, RuntimeRestoreTimeout: 30 * time.Minute, RuntimeStorageEnabled: true}
	if got := runtimeWarmupTimeout(cfg); got != 30*time.Minute+30*time.Second {
		t.Fatalf("restore timeout=%v", got)
	}
	cfg.RuntimeStorageEnabled = false
	if got := runtimeWarmupTimeout(cfg); got != 3*time.Minute+30*time.Second {
		t.Fatalf("normal timeout=%v", got)
	}
}
