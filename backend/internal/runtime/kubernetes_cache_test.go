package runtime

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestKubernetesSecretSingleflightCoalescesAndRevokesImmediately(t *testing.T) {
	const principal = "employee-cache-1"
	const ns = "tugantry"
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: modelSecretName(principal), Namespace: ns},
		Data: map[string][]byte{
			"dreamina-runtime-token": []byte("token-v1-012345678901234567890123"),
			"ocr-runtime-token":      []byte("ocr-v1-01234567890123456789012345"),
		},
	}
	client := fake.NewSimpleClientset(secret)
	var getCount atomic.Int32
	gate := make(chan struct{})
	firstEntered := make(chan struct{})
	client.PrependReactor("get", "secrets", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		if getCount.Add(1) == 1 {
			close(firstEntered)
			<-gate
		}
		return false, nil, nil
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: ns})
	ctx := context.Background()

	// Concurrent token checks for the same employee coalesce into a single Secret Get.
	var wg sync.WaitGroup
	results := make([]bool, 6)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				results[idx] = k.AuthenticateDreaminaRuntime(ctx, principal, "token-v1-012345678901234567890123")
			} else {
				results[idx] = k.AuthenticateOCRRuntime(ctx, principal, "ocr-v1-01234567890123456789012345")
			}
		}(i)
	}
	<-firstEntered
	time.Sleep(15 * time.Millisecond)
	close(gate)
	wg.Wait()
	for i, ok := range results {
		if !ok {
			t.Fatalf("concurrent auth call %d rejected valid token", i)
		}
	}
	if got := getCount.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced Secret Get for concurrent burst, got %d", got)
	}

	// Removing or rotating a token in Kubernetes revokes it immediately (0ms window).
	revoked := secret.DeepCopy()
	delete(revoked.Data, "dreamina-runtime-token")
	if _, err := client.CoreV1().Secrets(ns).Update(ctx, revoked, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if k.AuthenticateDreaminaRuntime(ctx, principal, "token-v1-012345678901234567890123") {
		t.Fatal("revoked dreamina token was accepted")
	}
}

func TestKubernetesInformersServeRuntimeStatusReadsWithoutAPICalls(t *testing.T) {
	const principal = "employee-inf-1"
	const ns = "tugantry"
	name := runtimeName(principal)
	replicas := int32(0)
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: ns,
			Labels:    map[string]string{ownerLabel: principal},
		},
		Spec: appsv1.StatefulSetSpec{Replicas: &replicas},
	}
	client := fake.NewSimpleClientset(sts)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: ns})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	k.StartInformers(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		k.informerMu.RLock()
		synced := k.stsSynced != nil && k.stsSynced() && k.podSynced != nil && k.podSynced()
		k.informerMu.RUnlock()
		if synced {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	client.ClearActions()

	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "idle" {
		t.Fatalf("RuntimeStatus=%+v err=%v", status, err)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() == "get" && action.GetResource().Resource == "statefulsets" {
			t.Fatalf("RuntimeStatus unexpectedly hit K8s API instead of synced informer: %+v", action)
		}
	}
}
