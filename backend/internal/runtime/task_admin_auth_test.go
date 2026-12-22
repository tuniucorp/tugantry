package runtime

import (
	"context"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"testing"
	"time"
)

func TestEmployeeRuntimeCredentialIsolation(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", BridgeToken: "test-platform-root-secret", RequestTimeout: time.Second})
	for _, owner := range []string{"employee-a", "employee-b"} {
		if err := k.ensureRuntimeTokens(ctx, owner); err != nil {
			t.Fatal(err)
		}
	}
	a, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-a"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	admin := string(a.Data["task-admin-runtime-token"])
	bridge := string(a.Data["bridge-runtime-token"])
	if len(admin) < 32 || len(bridge) < 32 || admin == bridge || bridge == k.cfg.BridgeToken {
		t.Fatal("credentials must be distinct and nonempty")
	}
	if bridge != k.runtimeBridge(runtimeName("employee-a")).token || bridge == k.runtimeBridge(runtimeName("employee-b")).token {
		t.Fatal("bridge credential must match only its own Runtime")
	}
	for _, tc := range []struct {
		owner, token string
		want         bool
	}{
		{"employee-a", admin, true}, {"employee-b", admin, false}, {"missing", admin, false}, {"", admin, false},
		{"employee-a", bridge, false}, {"employee-a", k.cfg.BridgeToken, false}, {"employee-a", "", false},
		{"employee-a", string(a.Data["scm-runtime-token"]), false},
	} {
		if got := k.AuthenticateTaskAdminRuntime(ctx, tc.owner, tc.token); got != tc.want {
			t.Errorf("unexpected authorization for %q: %v", tc.owner, got)
		}
	}
	for _, owner := range []string{"employee-a", "employee-b"} {
		env := k.runtimeEnv(owner, true, "pi")
		for _, name := range []string{"BRIDGE_TOKEN", "TUGANTRY_TASK_ADMIN_TOKEN"} {
			v := findEnv(t, env, name)
			if v.Value != "" || v.ValueFrom == nil || v.ValueFrom.SecretKeyRef.Name != modelSecretName(owner) {
				t.Fatalf("%s must reference its owner's Secret", name)
			}
		}
	}
	if err := k.ensureRuntimeTokens(ctx, "employee-a"); err != nil {
		t.Fatal(err)
	}
	again, _ := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-a"), metav1.GetOptions{})
	if string(again.Data["task-admin-runtime-token"]) != admin {
		t.Fatal("reconciliation rotated stable token")
	}
	// Removing a stored credential immediately revokes outbound authorization.
	delete(again.Data, "task-admin-runtime-token")
	if _, err := client.CoreV1().Secrets("tugantry").Update(ctx, again, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if k.AuthenticateTaskAdminRuntime(ctx, "employee-a", admin) {
		t.Fatal("revoked credential accepted")
	}
	if err := k.ensureRuntimeTokens(ctx, "employee-a"); err != nil {
		t.Fatal(err)
	}
	if k.AuthenticateTaskAdminRuntime(ctx, "employee-a", admin) {
		t.Fatal("old credential accepted after regeneration")
	}
}

func TestLocalBridgeRequiresExplicitPrincipal(t *testing.T) {
	b := NewBridge("http://localhost:8787", "local-test-token", time.Second)
	if b.AuthenticateTaskAdminRuntime(context.Background(), "employee-a", "local-test-token") {
		t.Fatal("unbound Bridge accepted identity")
	}
	b.SetRuntimePrincipal("employee-a")
	for _, authenticate := range []func(context.Context, string, string) bool{b.AuthenticateTaskAdminRuntime, b.AuthenticateSCMRuntime, b.AuthenticateBrowserRuntime} {
		if !authenticate(context.Background(), "employee-a", "local-test-token") || authenticate(context.Background(), "employee-b", "local-test-token") {
			t.Fatal("local identity binding failed")
		}
	}
}
