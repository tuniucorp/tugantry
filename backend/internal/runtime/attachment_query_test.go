package runtime

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	"tugantry/backend/internal/workspace"
)

func TestControlLockWaitHonorsCancellation(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{})
	release, err := k.acquireControlLock(context.Background(), "employee/navigation")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		unlock, err := k.acquireControlLock(ctx, "employee/navigation")
		if unlock != nil {
			unlock()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err=%v", err)
		}
	case <-time.After(150 * time.Millisecond):
		t.Fatal("control lock ignored cancellation")
	}
}

type queryLeaseCoordinator struct {
	*workspace.Store
	loseRenewal bool
	slowCleanup bool
}

func (c *queryLeaseCoordinator) RenewControlLease(ctx context.Context, name, holder string, ttl time.Duration) error {
	if c.loseRenewal {
		_ = c.Store.ReleaseControlLease(ctx, name, holder)
		return workspace.ErrControlLeaseLost
	}
	return c.Store.RenewControlLease(ctx, name, holder, ttl)
}
func (c *queryLeaseCoordinator) ReleaseControlLease(ctx context.Context, name, holder string) error {
	if c.slowCleanup {
		<-ctx.Done()
		return ctx.Err()
	}
	return c.Store.ReleaseControlLease(ctx, name, holder)
}
func (c *queryLeaseCoordinator) EndRuntimeActivity(ctx context.Context, name, holder string) error {
	if c.slowCleanup {
		<-ctx.Done()
		return ctx.Err()
	}
	return c.Store.EndRuntimeActivity(ctx, name, holder)
}

func TestNavigationBridgeUsesLeaseCancellationContext(t *testing.T) {
	store, err := workspace.Open("file:query-lost-lease?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry"})
	k.coordinator = &queryLeaseCoordinator{Store: store, loseRenewal: true}
	k.controlRenewInterval = time.Millisecond
	parent := MarkRuntimeReady(context.Background(), "employee-owner")
	ctx, _, done, err := k.navigationBridge(parent, "employee-owner")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("navigation did not inherit lease-loss cancellation")
	}
	if parent.Err() != nil {
		t.Fatal("lease loss cancelled unrelated parent request")
	}
}

func TestAttachmentQuerySlowCleanupReleasesLocalLocksAndRetainsUncertainLease(t *testing.T) {
	store, err := workspace.Open("file:query-slow-cleanup?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry"})
	k.coordinator = &queryLeaseCoordinator{Store: store, slowCleanup: true}
	ctx, q := newAttachmentQuery(context.Background(), time.Second, 2*time.Second, 25*time.Millisecond)
	defer q.Close()
	ctx = MarkRuntimeReady(ctx, "employee-owner")
	_, _, done, err := k.navigationBridge(ctx, "employee-owner")
	if err != nil {
		t.Fatal(err)
	}
	q.Finish()
	started := time.Now()
	done()
	done()
	if elapsed := time.Since(started); elapsed > 150*time.Millisecond {
		t.Fatalf("cleanup reset per release: %s", elapsed)
	}
	name := runtimeName("employee-owner")
	lockCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	lock := k.lock(name + "/navigation")
	if err := lock.LockContext(lockCtx); err != nil {
		t.Fatal("local lock retained after uncertain cleanup")
	}
	lock.Unlock()
	k.mu.Lock()
	active := k.active[name]
	k.mu.Unlock()
	if active != 0 {
		t.Fatalf("local active=%d", active)
	}
	if active, err := store.RuntimeHasActivity(context.Background(), name); err != nil || !active {
		t.Fatalf("uncertain activity should retain its TTL: active=%v err=%v", active, err)
	}
}

func TestAttachmentQuerySharesCleanupDeadlineAfterCancellation(t *testing.T) {
	ctx, query := newAttachmentQuery(context.Background(), 200*time.Millisecond, 300*time.Millisecond, 25*time.Millisecond)
	defer query.Close()
	query.Finish()
	started := time.Now()
	for i := 0; i < 3; i++ {
		cleanup, cancel := CleanupContext(ctx)
		<-cleanup.Done()
		cancel()
	}
	if elapsed := time.Since(started); elapsed > 100*time.Millisecond {
		t.Fatalf("nested cleanup reset its budget: %s", elapsed)
	}
}

func TestAttachmentQueryCancellationLimitsCleanupAndClosesResources(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	ctx, query := newAttachmentQuery(parent, time.Second, 2*time.Second, 20*time.Millisecond)
	cleanup, closeCleanup := CleanupContext(ctx)
	defer closeCleanup()
	cancel()
	select {
	case <-cleanup.Done():
	case <-time.After(100 * time.Millisecond):
		t.Fatal("cleanup did not share cancellation grace")
	}
	query.Close()
	if ctx.Err() == nil || query.cleanup.Err() == nil {
		t.Fatal("query resources remained live")
	}
}

func TestAttachmentQueryNeverStartsRuntimeOrSyncsPersonalModel(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry"})
	ctx, query := NewAttachmentQuery(context.Background())
	defer query.Close()
	if _, err := k.ResolveTask(ctx, "employee-owner", "task"); !errors.Is(err, ErrAttachmentRuntimeNotReady) {
		t.Fatalf("err=%v", err)
	}
	for _, action := range k.client.(*fake.Clientset).Actions() {
		if action.GetVerb() != "get" && action.GetVerb() != "list" {
			t.Fatalf("discovery mutated Kubernetes: %v", action)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-TuGantry-OpenAI-Model") != "" {
			t.Error("read synced personal model")
		}
		_, _ = io.WriteString(w, `{"id":"task","projectKey":"aaaa","key":"bbbb","engine":"pi"}`)
	}))
	defer server.Close()
	bridge := NewBridge(server.URL, "test", time.Second)
	bridge.ConfigurePersonalModelResolver(func(context.Context, string) (string, string, error) {
		t.Error("read resolved personal model")
		return "", "", nil
	})
	if _, err := bridge.ResolveTask(ctx, strings.Repeat("a", 32), "task"); err != nil {
		t.Fatal(err)
	}
}
