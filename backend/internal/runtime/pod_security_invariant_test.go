package runtime

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func assertHardenedContainer(t *testing.T, scope string, c corev1.Container) {
	t.Helper()
	sc := c.SecurityContext
	if sc == nil {
		t.Fatalf("%s container %q missing SecurityContext", scope, c.Name)
	}
	if sc.Privileged != nil && *sc.Privileged {
		t.Errorf("%s container %q must not be privileged", scope, c.Name)
	}
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Errorf("%s container %q must set AllowPrivilegeEscalation=false", scope, c.Name)
	}
	if sc.ReadOnlyRootFilesystem == nil || *sc.ReadOnlyRootFilesystem {
		if sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem {
			t.Errorf("%s container %q must set ReadOnlyRootFilesystem=true", scope, c.Name)
		}
	}
	if sc.Capabilities == nil || len(sc.Capabilities.Drop) == 0 || sc.Capabilities.Drop[0] != "ALL" {
		t.Errorf("%s container %q must drop ALL capabilities, got %+v", scope, c.Name, sc.Capabilities)
	}
	if sc.Capabilities != nil && len(sc.Capabilities.Add) > 0 {
		t.Errorf("%s container %q must not add Linux capabilities: %+v", scope, c.Name, sc.Capabilities.Add)
	}
	for _, m := range c.VolumeMounts {
		if strings.Contains(m.MountPath, "docker.sock") {
			t.Errorf("%s container %q must not mount docker.sock", scope, c.Name)
		}
	}
}

func assertHardenedPodSpec(t *testing.T, scope string, spec corev1.PodSpec) {
	t.Helper()
	if spec.HostNetwork || spec.HostPID || spec.HostIPC {
		t.Errorf("%s must not enable hostNetwork/hostPID/hostIPC", scope)
	}
	if spec.HostUsers != nil && !*spec.HostUsers {
		t.Errorf("%s must not set hostUsers=false", scope)
	}
	if spec.RuntimeClassName != nil {
		t.Errorf("%s must not set RuntimeClassName=%q", scope, *spec.RuntimeClassName)
	}
	if spec.SecurityContext == nil {
		t.Fatalf("%s missing PodSecurityContext", scope)
	}
	if spec.SecurityContext.RunAsNonRoot == nil || !*spec.SecurityContext.RunAsNonRoot {
		t.Errorf("%s must set RunAsNonRoot=true", scope)
	}
	if spec.SecurityContext.SeccompProfile == nil || spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Errorf("%s must set SeccompProfile=RuntimeDefault, got %+v", scope, spec.SecurityContext.SeccompProfile)
	}
	for _, v := range spec.Volumes {
		if v.HostPath != nil {
			t.Errorf("%s must not mount hostPath volume %q (%s)", scope, v.Name, v.HostPath.Path)
		}
	}
	for _, c := range spec.InitContainers {
		assertHardenedContainer(t, scope+"/init", c)
	}
	for _, c := range spec.Containers {
		assertHardenedContainer(t, scope, c)
	}
}

// TestEmployeeRuntimeStatefulSetSecurityInvariants enforces the Pod security,
// PVC retention, and non-root/no-hostPath invariants directly against the real
// StatefulSet builder for both Pi and Codex engines.
func TestEmployeeRuntimeStatefulSetSecurityInvariants(t *testing.T) {
	for _, engine := range []string{"pi", "codex"} {
		t.Run(engine, func(t *testing.T) {
			client := fake.NewSimpleClientset()
			k := newKubernetesWithClient(client, KubernetesConfig{
				Namespace:        "tugantry",
				PiImage:          "pi-runtime:test",
				CodexImage:       "codex-runtime:test",
				FileBrowserImage: "filebrowser:test",
				BridgeToken:      strings.Repeat("b", 32),
				BridgeSecret:     "backend-secrets",
				ModelSecret:      "model-secrets",
			})
			principal := "employee-sec-" + engine
			name := runtimeName(principal)
			if err := k.ensure(context.Background(), name, principal, engine); err != nil {
				t.Fatalf("ensure(%s): %v", engine, err)
			}
			sts, err := client.AppsV1().StatefulSets("tugantry").Get(context.Background(), name, metav1.GetOptions{})
			if err != nil {
				t.Fatalf("get statefulset: %v", err)
			}
			if sts.Spec.PersistentVolumeClaimRetentionPolicy == nil ||
				sts.Spec.PersistentVolumeClaimRetentionPolicy.WhenDeleted != appsv1.RetainPersistentVolumeClaimRetentionPolicyType ||
				sts.Spec.PersistentVolumeClaimRetentionPolicy.WhenScaled != appsv1.RetainPersistentVolumeClaimRetentionPolicyType {
				t.Errorf("StatefulSet must retain PVC on delete and scale: %+v", sts.Spec.PersistentVolumeClaimRetentionPolicy)
			}
			if len(sts.Spec.VolumeClaimTemplates) != 1 {
				t.Fatalf("expected 1 PVC template, got %d", len(sts.Spec.VolumeClaimTemplates))
			}
			assertHardenedPodSpec(t, "runtime-"+engine, sts.Spec.Template.Spec)
		})
	}
}

// TestBrowserPodSecurityInvariants enforces that task Browser Pods remain
// stateless (no PVC, no Secret volume, no SA token) and hardened.
func TestBrowserPodSecurityInvariants(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace:          "tugantry",
		BrowserImage:       "browser:test",
		BrowserIdle:        time.Hour,
		BrowserMaxLifetime: 24 * time.Hour,
	})
	pod := k.browserPod("owner-sec", "browser-0123456789abcdef", "browser-sec", strings.Repeat("t", 43))
	assertHardenedPodSpec(t, "browser", pod.Spec)
	if pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Errorf("browser pod must disable automountServiceAccountToken")
	}
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			t.Errorf("browser pod must not mount PVC %q", v.Name)
		}
		if v.Secret != nil {
			t.Errorf("browser pod must not mount Secret %q", v.Name)
		}
	}
}
