package runtime

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"tugantry/backend/internal/litellm"
	"tugantry/backend/internal/workspace"
	"tugantry/backend/internal/xhsworker"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv1 "k8s.io/api/autoscaling/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func assertContainerCPUTotal(t *testing.T, containers []corev1.Container, wantRequest, wantLimit string) {
	t.Helper()
	request, limit := resource.MustParse("0"), resource.MustParse("0")
	for _, container := range containers {
		request.Add(*container.Resources.Requests.Cpu())
		limit.Add(*container.Resources.Limits.Cpu())
	}
	if request.String() != wantRequest || limit.String() != wantLimit {
		t.Fatalf("pod cpu request/limit=%s/%s, want %s/%s", request.String(), limit.String(), wantRequest, wantLimit)
	}
}

func findEnv(t *testing.T, envs []corev1.EnvVar, name string) corev1.EnvVar {
	t.Helper()
	for _, env := range envs {
		if env.Name == name {
			return env
		}
	}
	t.Fatalf("environment variable %s is missing", name)
	return corev1.EnvVar{}
}

func installStatefulSetScaleReactors(t *testing.T, client *fake.Clientset) {
	t.Helper()
	resource := appsv1.SchemeGroupVersion.WithResource("statefulsets")
	client.Fake.PrependReactor("get", "statefulsets", func(action k8stesting.Action) (bool, kruntime.Object, error) {
		if action.GetSubresource() != "scale" {
			return false, nil, nil
		}
		get := action.(k8stesting.GetAction)
		object, err := client.Tracker().Get(resource, action.GetNamespace(), get.GetName())
		if err != nil {
			return true, nil, err
		}
		sts := object.(*appsv1.StatefulSet)
		replicas := int32(0)
		if sts.Spec.Replicas != nil {
			replicas = *sts.Spec.Replicas
		}
		return true, &autoscalingv1.Scale{
			ObjectMeta: metav1.ObjectMeta{Name: sts.Name, Namespace: sts.Namespace, ResourceVersion: sts.ResourceVersion},
			Spec:       autoscalingv1.ScaleSpec{Replicas: replicas},
		}, nil
	})
	client.Fake.PrependReactor("update", "statefulsets", func(action k8stesting.Action) (bool, kruntime.Object, error) {
		if action.GetSubresource() != "scale" {
			return false, nil, nil
		}
		update := action.(k8stesting.UpdateAction)
		scale := update.GetObject().(*autoscalingv1.Scale)
		object, err := client.Tracker().Get(resource, action.GetNamespace(), scale.Name)
		if err != nil {
			return true, nil, err
		}
		sts := object.(*appsv1.StatefulSet).DeepCopy()
		sts.Spec.Replicas = intptr(scale.Spec.Replicas)
		if err = client.Tracker().Update(resource, sts, action.GetNamespace()); err != nil {
			return true, nil, err
		}
		return true, scale, nil
	})
}

func TestScaleReplicasRetriesResourceConflict(t *testing.T) {
	ctx := context.Background()
	zero := int32(0)
	set := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "pi-conflict", Namespace: "tugantry", ResourceVersion: "1"},
		Spec:       appsv1.StatefulSetSpec{Replicas: &zero},
	}
	client := fake.NewSimpleClientset(set)
	installStatefulSetScaleReactors(t, client)
	attempts := 0
	client.Fake.PrependReactor("update", "statefulsets", func(action k8stesting.Action) (bool, kruntime.Object, error) {
		if action.GetSubresource() != "scale" {
			return false, nil, nil
		}
		attempts++
		if attempts == 1 {
			return true, nil, apierrors.NewConflict(
				schema.GroupResource{Group: "apps", Resource: "statefulsets"},
				set.Name,
				errors.New("the object has been modified"),
			)
		}
		return false, nil, nil
	})

	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.scaleReplicas(ctx, set.Name, 1); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("scale update attempts=%d, want 2", attempts)
	}
	scale, err := client.AppsV1().StatefulSets("tugantry").GetScale(ctx, set.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if scale.Spec.Replicas != 1 {
		t.Fatalf("replicas=%d, want 1", scale.Spec.Replicas)
	}
}

func TestRuntimeStatusTracksPodInitializationStages(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName, appsv1.ControllerRevisionHashLabelKey: "revision-ready"}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Labels: labels, Generation: 1},
		Spec:       appsv1.StatefulSetSpec{Replicas: &one},
		Status: appsv1.StatefulSetStatus{
			ObservedGeneration: 1, CurrentRevision: "revision-ready", UpdateRevision: "revision-ready",
			ReadyReplicas: 1, UpdatedReplicas: 1,
		},
	}
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "workspace-" + name + "-0", Namespace: "tugantry", Labels: labels}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels, CreationTimestamp: metav1.NewTime(time.Now())}, Spec: corev1.PodSpec{InitContainers: []corev1.Container{{Name: "prepare-workspace"}, {Name: "restore-auth"}}, Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}}}, Status: corev1.PodStatus{
		Phase:                 corev1.PodRunning,
		Conditions:            []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}, {Type: corev1.PodReady, Status: corev1.ConditionFalse}},
		InitContainerStatuses: []corev1.ContainerStatus{{Name: "restore-dingtalk-auth", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}}},
		ContainerStatuses:     []corev1.ContainerStatus{{Name: "pi-agent", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
	}}
	client := fake.NewSimpleClientset(sts, claim, pod)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
		return RuntimeEngineState{Engine: "pi"}, nil
	}
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "initializing" || status.Progress != 67 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	pod.Status.InitContainerStatuses = append(pod.Status.InitContainerStatuses, corev1.ContainerStatus{Name: "restore-auth", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}})
	if _, err = client.CoreV1().Pods("tugantry").UpdateStatus(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, err = k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "connecting" || status.Progress != 90 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	pod.Status.Conditions[1].Status = corev1.ConditionTrue
	pod.Status.ContainerStatuses[0].Ready = true
	if _, err = client.CoreV1().Pods("tugantry").UpdateStatus(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, err = k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "ready" || status.Progress != 100 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestApplyRuntimeSnapshotUsesProtectedRecoveryPointAndNeverShrinksClaim(t *testing.T) {
	claim := corev1.PersistentVolumeClaim{Spec: corev1.PersistentVolumeClaimSpec{Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}}}}
	applyRuntimeSnapshot(&claim, workspace.RuntimeVolumeSnapshot{SnapshotName: "np-runtime-safe", RestoreSize: 12 << 30})
	if claim.Spec.DataSource == nil || claim.Spec.DataSource.Kind != "VolumeSnapshot" || claim.Spec.DataSource.Name != "np-runtime-safe" || claim.Spec.DataSource.APIGroup == nil || *claim.Spec.DataSource.APIGroup != "snapshot.storage.k8s.io" {
		t.Fatalf("dataSource=%+v", claim.Spec.DataSource)
	}
	if got := claim.Spec.Resources.Requests.Storage().String(); got != "12Gi" {
		t.Fatalf("storage=%s", got)
	}
}

func TestRuntimeStatusReportsWaitingInitImageAsPulling(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Labels: labels},
		Spec:       appsv1.StatefulSetSpec{Replicas: &one},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels, CreationTimestamp: metav1.NewTime(time.Now())},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "restore-dingtalk-auth"}, {Name: "initialize-file-browser"}},
			Containers:     []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodPending,
			Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}},
			InitContainerStatuses: []corev1.ContainerStatus{{
				Name:  "restore-dingtalk-auth",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "PodInitializing"}},
			}},
		},
	}
	client := fake.NewSimpleClientset(sts, pod)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})

	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "pulling" || status.Progress != 52 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestRuntimeStatusWaitsForTargetRevisionAndBridgeReadiness(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName, appsv1.ControllerRevisionHashLabelKey: "revision-old"}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Generation: 2},
		Spec:       appsv1.StatefulSetSpec{Replicas: &one},
		Status: appsv1.StatefulSetStatus{
			ObservedGeneration: 2, CurrentRevision: "revision-old", UpdateRevision: "revision-new",
			ReadyReplicas: 1, UpdatedReplicas: 0,
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels, CreationTimestamp: metav1.NewTime(time.Now())},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	client := fake.NewSimpleClientset(sts, pod)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	probeCalls := 0
	probeErr := errors.New("connection refused")
	probeEngine := "pi"
	k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
		probeCalls++
		return RuntimeEngineState{Engine: probeEngine}, probeErr
	}

	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "connecting" || probeCalls != 0 {
		t.Fatalf("old revision status=%+v probe_calls=%d err=%v", status, probeCalls, err)
	}

	sts.Status.CurrentRevision = "revision-new"
	sts.Status.UpdatedReplicas = 1
	if _, err = client.AppsV1().StatefulSets("tugantry").UpdateStatus(ctx, sts, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod.Labels[appsv1.ControllerRevisionHashLabelKey] = "revision-new"
	if _, err = client.CoreV1().Pods("tugantry").Update(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, err = k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "connecting" || status.Progress != 92 || probeCalls != 1 {
		t.Fatalf("unreachable bridge status=%+v probe_calls=%d err=%v", status, probeCalls, err)
	}

	probeErr = nil
	probeEngine = "codex"
	status, err = k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "connecting" || status.Progress != 92 || probeCalls != 2 {
		t.Fatalf("wrong engine status=%+v probe_calls=%d err=%v", status, probeCalls, err)
	}

	probeEngine = "pi"
	status, err = k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "ready" || status.Progress != 100 || probeCalls != 3 {
		t.Fatalf("ready target status=%+v probe_calls=%d err=%v", status, probeCalls, err)
	}
}

func TestWaitForRuntimeSupervisorUsesShortIndependentProbeTimeouts(t *testing.T) {
	principal := "opaque-owner"
	name := runtimeName(principal)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name + "-0",
			Namespace: "tugantry",
			Labels: map[string]string{
				ownerLabel:   principal,
				appNameLabel: runtimeAppName,
			},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "pi-agent", Image: "codex:test"}},
		},
		Status: corev1.PodStatus{
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodScheduled, Status: corev1.ConditionTrue},
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
		},
	}
	k := newKubernetesWithClient(fake.NewSimpleClientset(pod, &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Annotations: map[string]string{runtimeEngineAnnotation: "codex"}}, Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "codex:test"}}}}}}), KubernetesConfig{
		Namespace:  "tugantry",
		PiImage:    "pi:test",
		CodexImage: "codex:test",
	})
	k.probeInterval = time.Millisecond
	k.probeTimeout = 20 * time.Millisecond
	probeCalls := 0
	var firstProbeBudget time.Duration
	k.runtimeProbe = func(ctx context.Context, _ string) (RuntimeEngineState, error) {
		probeCalls++
		if probeCalls == 1 {
			if deadline, ok := ctx.Deadline(); ok {
				firstProbeBudget = time.Until(deadline)
			}
			<-ctx.Done()
			return RuntimeEngineState{}, ctx.Err()
		}
		return RuntimeEngineState{Engine: "codex"}, nil
	}
	var events []string
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := k.waitForRuntimeSupervisor(ctx, principal, name, "codex", func(event string) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatal(err)
	}
	if probeCalls != 2 {
		t.Fatalf("probe calls=%d, want 2", probeCalls)
	}
	if firstProbeBudget <= 0 || firstProbeBudget > 50*time.Millisecond {
		t.Fatalf("first probe budget=%s, want an independent short timeout", firstProbeBudget)
	}
	wantEvents := []string{"runtime.target_pod_scheduled", "runtime.target_pod_ready", "runtime.bridge_ready"}
	if strings.Join(events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("events=%v, want %v", events, wantEvents)
	}
}

func TestBeginRuntimeRequestTracksActivityUntilReleased(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	zero := int32(0)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"},
		Spec:       appsv1.StatefulSetSpec{Replicas: &zero},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})

	status, done, err := k.BeginRuntimeRequest(ctx, principal)
	if err != nil || status.State != "idle" {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	k.mu.Lock()
	active, touched := k.active[name], k.last[name]
	k.mu.Unlock()
	if active != 1 || touched.IsZero() {
		t.Fatalf("active=%d touched=%v", active, touched)
	}

	done()
	done()
	k.mu.Lock()
	active, released := k.active[name], k.last[name]
	k.mu.Unlock()
	if active != 0 || released.Before(touched) {
		t.Fatalf("active=%d touched=%v released=%v", active, touched, released)
	}
}

func TestReadyRuntimeRequestSkipsKubernetesReconciliation(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace:      "tugantry",
		BridgeToken:    "012345678901234567890123",
		RequestTimeout: time.Second,
	})
	ctx := MarkRuntimeReady(context.Background(), "opaque-owner")
	bridge, err := k.bridgeForRequest(ctx, "opaque-owner", runtimeName("opaque-owner"))
	if err != nil {
		t.Fatal(err)
	}
	if bridge == nil {
		t.Fatal("expected ready Runtime bridge")
	}
	if actions := client.Actions(); len(actions) != 0 {
		t.Fatalf("ready request unexpectedly reconciled Kubernetes resources: %+v", actions)
	}
}

func TestReadyEngineRequestSkipsKubernetesReconciliation(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace:      "tugantry",
		BridgeToken:    "012345678901234567890123",
		RequestTimeout: time.Second,
	})
	ctx := MarkRuntimeReady(context.Background(), "opaque-owner")
	bridge, err := k.bridgeForEngineRequest(ctx, "opaque-owner", runtimeName("opaque-owner"), "codex")
	if err != nil {
		t.Fatal(err)
	}
	if bridge == nil {
		t.Fatal("expected ready Runtime bridge")
	}
	if actions := client.Actions(); len(actions) != 0 {
		t.Fatalf("ready engine request unexpectedly reconciled Kubernetes resources: %+v", actions)
	}
}

func TestReadyRuntimeMarkerCannotBeReusedAcrossEmployees(t *testing.T) {
	if RuntimeReady(MarkRuntimeReady(context.Background(), "employee-a"), "employee-b") {
		t.Fatal("ready Runtime marker crossed employee ownership")
	}
}

func TestRuntimeStatusIgnoresNewerBrowserPod(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	runtimeLabels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName, appsv1.ControllerRevisionHashLabelKey: "revision-ready"}
	runtimePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: runtimeLabels, CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Minute))},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}}},
		Status:     corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	browserPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "browser-newer", Namespace: "tugantry", Labels: map[string]string{ownerLabel: principal, appNameLabel: "tugantry-browser"}, CreationTimestamp: metav1.NewTime(time.Now())},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "browser", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
	}
	client := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Generation: 1},
			Spec:       appsv1.StatefulSetSpec{Replicas: &one},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 1, CurrentRevision: "revision-ready", UpdateRevision: "revision-ready",
				ReadyReplicas: 1, UpdatedReplicas: 1,
			},
		},
		runtimePod,
		browserPod,
	)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
		return RuntimeEngineState{Engine: "pi"}, nil
	}
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "ready" || status.Progress != 100 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestBrowserPodIsEphemeralAndReceivesNoEmployeeState(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{
		Namespace: "tugantry", BrowserImage: "browser:test", BrowserIdle: 5 * time.Minute, BrowserMaxLifetime: 30 * time.Minute,
	})
	pod := k.browserPod("opaque-owner", "browser-0123456789abcdef", "browser-test", strings.Repeat("t", 43))
	assertContainerCPUTotal(t, pod.Spec.Containers, "200m", "2")
	if pod.Spec.ServiceAccountName != "tugantry-browser" || pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Fatal("browser pod must use the tokenless browser ServiceAccount")
	}
	if pod.Spec.RestartPolicy != corev1.RestartPolicyNever || pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds != 1800 {
		t.Fatal("browser pod must be disposable and lifetime bounded")
	}
	if len(pod.Spec.Volumes) != 2 || pod.Spec.Volumes[0].EmptyDir == nil || pod.Spec.Volumes[1].EmptyDir == nil || len(pod.Spec.Containers[0].VolumeMounts) != 2 || pod.Spec.Containers[0].VolumeMounts[0].MountPath != "/tmp" || pod.Spec.Containers[0].VolumeMounts[1].MountPath != "/dev/shm" {
		t.Fatalf("browser pod may mount only ephemeral /tmp and /dev/shm: %+v", pod.Spec.Volumes)
	}
	security := pod.Spec.Containers[0].SecurityContext
	if security == nil || security.AllowPrivilegeEscalation == nil || *security.AllowPrivilegeEscalation || security.ReadOnlyRootFilesystem == nil || !*security.ReadOnlyRootFilesystem || len(security.Capabilities.Drop) != 1 || security.Capabilities.Drop[0] != "ALL" {
		t.Fatal("browser container security context is not restricted")
	}
	if pod.Spec.SecurityContext == nil || pod.Spec.SecurityContext.SeccompProfile == nil || pod.Spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatal("browser pod must use RuntimeDefault seccomp")
	}
	for _, volume := range pod.Spec.Volumes {
		if volume.Secret != nil || volume.PersistentVolumeClaim != nil || volume.HostPath != nil {
			t.Fatal("browser pod must not receive Secrets, PVCs, or host mounts")
		}
	}
}

func TestCompactResourceProfileCoversRuntimeAndBrowserPods(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{
		Namespace: "tugantry", BrowserImage: "browser:test", BrowserMaxLifetime: 30 * time.Minute, ResourceProfile: "compact",
	})
	assertContainerCPUTotal(t, []corev1.Container{
		{Resources: runtimeAgentResources(k.cfg.ResourceProfile)},
		{Resources: runtimeFileBrowserResources(k.cfg.ResourceProfile)},
	}, "110m", "1")
	pod := k.browserPod("opaque-owner", "browser-0123456789abcdef", "browser-test", strings.Repeat("t", 43))
	assertContainerCPUTotal(t, pod.Spec.Containers, "100m", "1")
	if got := pod.Spec.Containers[0].Resources.Limits.Memory().String(); got != "1Gi" {
		t.Fatalf("compact browser memory limit=%s, want 1Gi", got)
	}
	fileBrowserResources := runtimeFileBrowserResources(k.cfg.ResourceProfile)
	if got := fileBrowserResources.Limits.Memory().String(); got != "256Mi" {
		t.Fatalf("compact file browser memory limit=%s, want 256Mi", got)
	}
}

func TestBrowserReaperDeletesIdleAndExpiredPods(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", BrowserImage: "browser:test", BrowserIdle: 5 * time.Minute, BrowserMaxLifetime: 30 * time.Minute})
	idle := k.browserPod("owner-a", "browser-0123456789abcdef", "browser-idle", strings.Repeat("i", 43))
	idle.Annotations[browserActivity] = time.Now().Add(-6 * time.Minute).UTC().Format(time.RFC3339Nano)
	active := k.browserPod("owner-a", "browser-fedcba9876543210", "browser-active", strings.Repeat("a", 43))
	if _, err := client.CoreV1().Pods("tugantry").Create(context.Background(), idle, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CoreV1().Pods("tugantry").Create(context.Background(), active, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	k.reapBrowsers()
	if _, err := client.CoreV1().Pods("tugantry").Get(context.Background(), idle.Name, metav1.GetOptions{}); err == nil {
		t.Fatal("idle browser pod was not reaped")
	}
	if _, err := client.CoreV1().Pods("tugantry").Get(context.Background(), active.Name, metav1.GetOptions{}); err != nil {
		t.Fatalf("active browser pod was reaped: %v", err)
	}
}

func TestBrowserPodLimitIsEnforcedPerEmployee(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", BrowserImage: "browser:test", BrowserIdle: 5 * time.Minute, BrowserMaxLifetime: 30 * time.Minute})
	for index := 0; index < maxBrowserPerOwner; index++ {
		pod := k.browserPod("owner-a", "browser-0123456789abcde"+string(rune('a'+index)), "browser-existing-"+string(rune('a'+index)), strings.Repeat("t", 43))
		if _, err := client.CoreV1().Pods("tugantry").Create(context.Background(), pod, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := k.ensureBrowserPod(context.Background(), "owner-a", "browser-ffffffffffffffff", "browser-fourth"); err != ErrRuntimeBusy {
		t.Fatalf("expected ErrRuntimeBusy, got %v", err)
	}
}

func TestRuntimeStatusDoesNotExposeContainerFailureDetails(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	client := fake.NewSimpleClientset(
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"}, Spec: appsv1.StatefulSetSpec{Replicas: &one}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}}, Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "pi-agent", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "registry included sensitive diagnostics"}}}}}},
	)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "failed" || status.Progress != 0 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestRuntimeStatusIgnoresFileBrowserCrashWhenAgentIsReady(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName, appsv1.ControllerRevisionHashLabelKey: "revision-ready"}
	client := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Generation: 1},
			Spec:       appsv1.StatefulSetSpec{Replicas: &one},
			Status: appsv1.StatefulSetStatus{
				ObservedGeneration: 1, CurrentRevision: "revision-ready", UpdateRevision: "revision-ready", UpdatedReplicas: 1,
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}, {Name: "file-browser", Image: "filebrowser:test"}}},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}},
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "pi-agent", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
					{Name: "file-browser", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}},
				},
			},
		},
	)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
		return RuntimeEngineState{Engine: "pi"}, nil
	}
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "ready" || status.Progress != 100 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestRuntimeStatusRecoversExpiredEngineSwitchLease(t *testing.T) {
	principal := "opaque-owner"
	name := runtimeName(principal)
	zero := int32(0)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "tugantry",
			Annotations: map[string]string{
				runtimeEngineAnnotation:        "pi",
				runtimeSwitchAnnotation:        "codex",
				runtimeSwitchStartedAnnotation: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano),
			},
		},
		Spec: appsv1.StatefulSetSpec{Replicas: &zero},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", StartTimeout: time.Minute})
	status, err := k.RuntimeStatus(context.Background(), principal)
	if err != nil || status.State != "idle" {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil || sts.Annotations[runtimeSwitchAnnotation] != "" || sts.Annotations[runtimeSwitchStartedAnnotation] != "" {
		t.Fatalf("expired switch lease was not cleared: annotations=%v err=%v", sts.Annotations, err)
	}
}

func TestRuntimeStatusReportsEngineSwitchProgressFromTargetPod(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "tugantry",
			Annotations: map[string]string{
				runtimeEngineAnnotation:        "codex",
				runtimeSwitchAnnotation:        "codex",
				runtimeSwitchStartedAnnotation: time.Now().UTC().Format(time.RFC3339Nano),
			},
		},
		Spec: appsv1.StatefulSetSpec{Replicas: &one},
	}
	client := fake.NewSimpleClientset(sts)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", PiImage: "pi:test", CodexImage: "codex:test"})
	probeCalls := 0
	k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
		probeCalls++
		return RuntimeEngineState{}, errors.New("connection refused")
	}

	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "switching" || status.Progress != 40 || probeCalls != 0 {
		t.Fatalf("waiting target pod status=%+v probe_calls=%d err=%v", status, probeCalls, err)
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels, CreationTimestamp: metav1.NewTime(time.Now())},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "prepare-workspace"}, {Name: "restore-auth"}},
			Containers:     []corev1.Container{{Name: "pi-agent", Image: "codex:test"}},
		},
		Status: corev1.PodStatus{
			Conditions:            []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}, {Type: corev1.PodReady, Status: corev1.ConditionFalse}},
			InitContainerStatuses: []corev1.ContainerStatus{{Name: "prepare-workspace", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}}},
		},
	}
	if _, err = client.CoreV1().Pods("tugantry").Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, err = k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "switching" || status.Progress != 67 || probeCalls != 0 {
		t.Fatalf("initializing target pod status=%+v probe_calls=%d err=%v", status, probeCalls, err)
	}

	pod.Status.InitContainerStatuses = append(pod.Status.InitContainerStatuses, corev1.ContainerStatus{Name: "restore-auth", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0}}})
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "pi-agent", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}
	if _, err = client.CoreV1().Pods("tugantry").UpdateStatus(ctx, pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	status, err = k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "switching" || status.Progress != 84 || probeCalls != 0 {
		t.Fatalf("starting target runtime status=%+v probe_calls=%d err=%v", status, probeCalls, err)
	}
}

func TestRuntimeImageIsSelectedByFixedTaskEngine(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{
		Namespace:  "tugantry",
		PiImage:    "pi-runtime:test",
		CodexImage: "codex-runtime:test",
	})
	for engine, want := range map[string]string{"pi": "pi-runtime:test", "codex": "codex-runtime:test"} {
		got, err := k.imageForEngine(engine)
		if err != nil || got != want {
			t.Fatalf("imageForEngine(%q)=%q, %v; want %q", engine, got, err, want)
		}
	}
	if _, err := k.imageForEngine("unknown"); err == nil {
		t.Fatal("unknown task engine must fail closed")
	}
	codexEnv := k.runtimeEnv("opaque-owner", true, "codex")
	codexKey := findEnv(t, codexEnv, "TUGANTRY_LITELLM_CODEX_API_KEY")
	if codexKey.ValueFrom.SecretKeyRef.Name != modelSecretName("opaque-owner") || codexKey.ValueFrom.SecretKeyRef.Key != "litellm-api-key" || codexKey.ValueFrom.SecretKeyRef.Optional != nil {
		t.Fatal("Codex Runtime must receive the required employee Virtual Key")
	}
	for _, env := range codexEnv {
		if env.Name == "TUGANTRY_LITELLM_API_KEY" || env.Name == "TUGANTRY_DEEPSEEK_API_KEY" || env.Name == "TUGANTRY_MODEL_API_KEY" {
			t.Fatalf("Pi model credential leaked into Codex Runtime: %s", env.Name)
		}
	}
}

func TestTaskRequestCannotImplicitlySwitchRuntimeEngine(t *testing.T) {
	principal := "opaque-owner"
	name := runtimeName(principal)
	zero := int32(0)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   "tugantry",
			Annotations: map[string]string{runtimeEngineAnnotation: "pi"},
		},
		Spec: appsv1.StatefulSetSpec{Replicas: &zero},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace:  "tugantry",
		PiImage:    "pi-runtime:test",
		CodexImage: "codex-runtime:test",
	})
	err := k.activateCurrentEngine(context.Background(), name, principal, "codex")
	if !errors.Is(err, ErrRuntimeEngineMismatch) {
		t.Fatalf("task request must reject the mismatched Runtime, got %v", err)
	}
	sts, getErr := client.AppsV1().StatefulSets("tugantry").Get(context.Background(), name, metav1.GetOptions{})
	if getErr != nil {
		t.Fatal(getErr)
	}
	if statefulSetEngine(sts) != "pi" || sts.Annotations[runtimeSwitchAnnotation] != "" {
		t.Fatalf("task request mutated Runtime state: annotations=%v", sts.Annotations)
	}
}

func TestEnsureCreatesScaledDownOwnedRuntime(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", PiImage: "pi-runtime:test", CodexImage: "codex-runtime:test", FileBrowserImage: "filebrowser:test", BridgeToken: "012345678901234567890123", BridgeSecret: "backend-secrets", ModelSecret: "model-secrets", LiteLLMBaseURL: "https://litellm.example.test/v1", LiteLLMModels: []string{"deepseek-flash"}})
	if err := k.ConfigureModel(context.Background(), "opaque-owner", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash", APIKey: "not-logged"}); err != nil {
		t.Fatal(err)
	}
	if err := k.ensure(context.Background(), "pi-test", "opaque-owner", "pi"); err != nil {
		t.Fatal(err)
	}
	service, err := client.CoreV1().Services("tugantry").Get(context.Background(), "pi-test", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(service.Spec.Selector) != 2 || service.Spec.Selector[ownerLabel] != "opaque-owner" || service.Spec.Selector[appNameLabel] != runtimeAppName {
		t.Fatalf("runtime service selector must exclude employee browser pods: %+v", service.Spec.Selector)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(context.Background(), "pi-test", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		t.Fatal("new runtime must start scaled to zero")
	}
	if sts.Annotations[runtimeEngineAnnotation] != "pi" || sts.Spec.Template.Spec.Containers[0].Image != "pi-runtime:test" {
		t.Fatalf("Pi task must create the Pi-only Runtime image: annotations=%v image=%q", sts.Annotations, sts.Spec.Template.Spec.Containers[0].Image)
	}
	var runtimeEngine corev1.EnvVar
	for _, env := range sts.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "TUGANTRY_RUNTIME_ENGINE" {
			runtimeEngine = env
			break
		}
	}
	if runtimeEngine.Value != "pi" {
		t.Fatalf("Runtime engine env=%q, want pi", runtimeEngine.Value)
	}
	if sts.Spec.Template.Spec.Containers[0].WorkingDir != "/workspace" {
		t.Fatal("PVC is not the Pi working directory")
	}
	if sts.Spec.Template.Spec.RuntimeClassName != nil || sts.Spec.Template.Spec.HostUsers != nil {
		t.Fatal("in-process Playwright must not require a RuntimeClass or Pod user namespace")
	}
	if sts.Spec.Template.Spec.SecurityContext == nil || sts.Spec.Template.Spec.SecurityContext.SeccompProfile == nil || sts.Spec.Template.Spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatal("runtime must retain RuntimeDefault seccomp")
	}
	piSecurity := sts.Spec.Template.Spec.Containers[0].SecurityContext
	if piSecurity == nil || piSecurity.AllowPrivilegeEscalation == nil || *piSecurity.AllowPrivilegeEscalation || piSecurity.ReadOnlyRootFilesystem == nil || !*piSecurity.ReadOnlyRootFilesystem || len(piSecurity.Capabilities.Drop) != 1 || piSecurity.Capabilities.Drop[0] != "ALL" {
		t.Fatal("runtime must retain its non-escalating container security context")
	}
	runtimeEnv := sts.Spec.Template.Spec.Containers[0].Env
	bridgeEnv := findEnv(t, runtimeEnv, "BRIDGE_TOKEN")
	if bridgeEnv.Value != "" || bridgeEnv.ValueFrom == nil || bridgeEnv.ValueFrom.SecretKeyRef.Name != modelSecretName("opaque-owner") || bridgeEnv.ValueFrom.SecretKeyRef.Key != "bridge-runtime-token" {
		t.Fatal("bridge credential must be referenced from a Secret")
	}
	providerEnv := findEnv(t, runtimeEnv, "TUGANTRY_MODEL_PROVIDER")
	if providerEnv.Value != "" || providerEnv.ValueFrom.SecretKeyRef.Name != modelSecretName("opaque-owner") || providerEnv.ValueFrom.SecretKeyRef.Key != "provider" {
		t.Fatal("model provider must come from the employee Secret")
	}
	modelEnv := findEnv(t, runtimeEnv, "TUGANTRY_MODEL_ID")
	if modelEnv.Value != "" || modelEnv.ValueFrom.SecretKeyRef.Name != modelSecretName("opaque-owner") {
		t.Fatal("model must come from the employee Secret")
	}
	deepseekEnv := findEnv(t, runtimeEnv, "TUGANTRY_DEEPSEEK_API_KEY")
	if deepseekEnv.Name != "TUGANTRY_DEEPSEEK_API_KEY" || deepseekEnv.ValueFrom.SecretKeyRef.Name != "model-secrets" || deepseekEnv.ValueFrom.SecretKeyRef.Key != "deepseek-api-key" {
		t.Fatal("external DeepSeek credential must use the platform Secret")
	}
	litellmURL := findEnv(t, runtimeEnv, "TUGANTRY_LITELLM_BASE_URL")
	litellmModels := findEnv(t, runtimeEnv, "TUGANTRY_LITELLM_MODELS")
	litellmKey := findEnv(t, runtimeEnv, "TUGANTRY_LITELLM_API_KEY")
	if litellmURL.Value != "https://litellm.example.test/v1" || litellmModels.Value != "deepseek-flash" || litellmKey.ValueFrom.SecretKeyRef.Name != modelSecretName("opaque-owner") || litellmKey.ValueFrom.SecretKeyRef.Key != "litellm-api-key" || litellmKey.ValueFrom.SecretKeyRef.Optional != nil {
		t.Fatal("LiteLLM must use the fixed endpoint, reviewed model aliases, and required employee Virtual Key")
	}
	for _, env := range runtimeEnv {
		if env.Name == "TUGANTRY_LITELLM_CODEX_API_KEY" {
			t.Fatal("Pi Runtime must not receive the Codex Virtual Key")
		}
	}
	var qichachaURL, qichachaPrincipal, qichachaToken, gcxURL, gcxPrincipal, gcxToken, zhihuURL, zhihuPrincipal, zhihuToken corev1.EnvVar
	for _, env := range sts.Spec.Template.Spec.Containers[0].Env {
		switch env.Name {
		case "TUGANTRY_QICHACHA_URL":
			qichachaURL = env
		case "TUGANTRY_QICHACHA_PRINCIPAL":
			qichachaPrincipal = env
		case "TUGANTRY_QICHACHA_TOKEN":
			qichachaToken = env
		case "TUGANTRY_GCX_URL":
			gcxURL = env
		case "TUGANTRY_GCX_PRINCIPAL":
			gcxPrincipal = env
		case "TUGANTRY_GCX_TOKEN":
			gcxToken = env
		case "TUGANTRY_ZHIHU_URL":
			zhihuURL = env
		case "TUGANTRY_ZHIHU_PRINCIPAL":
			zhihuPrincipal = env
		case "TUGANTRY_ZHIHU_TOKEN":
			zhihuToken = env
		}
	}
	if qichachaURL.Value != "http://tugantry-backend.tugantry.svc:8080/internal/v1/qichacha/execute" || qichachaPrincipal.Value != "opaque-owner" || qichachaToken.ValueFrom.SecretKeyRef.Key != "qichacha-runtime-token" {
		t.Fatal("Qichacha Runtime must receive only its Backend proxy endpoint and employee-scoped token")
	}
	if gcxURL.Value != "http://tugantry-backend.tugantry.svc:8080/internal/v1/gcx/execute" || gcxPrincipal.Value != "opaque-owner" || gcxToken.ValueFrom.SecretKeyRef.Key != "gcx-runtime-token" {
		t.Fatal("GCX Runtime must receive only its Backend proxy endpoint and employee-scoped token")
	}
	if zhihuURL.Value != "http://tugantry-backend.tugantry.svc:8080/internal/v1/zhihu/execute" || zhihuPrincipal.Value != "opaque-owner" || zhihuToken.ValueFrom.SecretKeyRef.Key != "zhihu-runtime-token" {
		t.Fatal("Zhihu Runtime must receive only its Backend proxy endpoint and employee-scoped token")
	}
	for _, env := range sts.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "QICHACHA_API_KEY" {
			t.Fatalf("shared worker credential leaked into employee Runtime: %s", env.Name)
		}
	}
	var ocrURL, ocrPrincipal, ocrToken corev1.EnvVar
	for _, env := range sts.Spec.Template.Spec.Containers[0].Env {
		switch env.Name {
		case "TUGANTRY_OCR_URL":
			ocrURL = env
		case "TUGANTRY_OCR_PRINCIPAL":
			ocrPrincipal = env
		case "TUGANTRY_OCR_TOKEN":
			ocrToken = env
		}
	}
	if ocrURL.Value != "http://tugantry-backend.tugantry.svc:8080/internal/v1/ocr/recognize" || ocrPrincipal.Value != "opaque-owner" {
		t.Fatal("OCR must use the Backend proxy and verified employee principal")
	}
	if ocrToken.ValueFrom == nil || ocrToken.ValueFrom.SecretKeyRef.Key != "ocr-runtime-token" || ocrToken.Value != "" {
		t.Fatal("OCR must use an employee-scoped Runtime token")
	}
	var mediaURL, mediaPrincipal, mediaToken corev1.EnvVar
	for _, env := range sts.Spec.Template.Spec.Containers[0].Env {
		switch env.Name {
		case "TUGANTRY_MEDIA_URL":
			mediaURL = env
		case "TUGANTRY_MEDIA_PRINCIPAL":
			mediaPrincipal = env
		case "TUGANTRY_MEDIA_TOKEN":
			mediaToken = env
		}
	}
	if mediaURL.Value != "http://tugantry-backend.tugantry.svc:8080/internal/v1/media/process" || mediaPrincipal.Value != "opaque-owner" {
		t.Fatal("media processing must use the Backend proxy and verified employee principal")
	}
	if mediaToken.ValueFrom == nil || mediaToken.ValueFrom.SecretKeyRef.Key != "media-runtime-token" || mediaToken.Value != "" {
		t.Fatal("media processing must use an employee-scoped Runtime token")
	}
	for _, env := range sts.Spec.Template.Spec.Containers[0].Env {
		if strings.HasPrefix(env.Name, "TUGANTRY_OFFICE_") {
			t.Fatal("local Office must not receive proxy credentials")
		}
	}
	if got := sts.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests.Storage().String(); got != "10Gi" {
		t.Fatalf("storage=%s", got)
	}
	if sts.Spec.PersistentVolumeClaimRetentionPolicy.WhenScaled != "Retain" {
		t.Fatal("PVC is not retained when scaled")
	}
	if len(sts.Spec.Template.Spec.InitContainers) != 3 || sts.Spec.Template.Spec.InitContainers[0].Name != "restore-dingtalk-auth" || sts.Spec.Template.Spec.InitContainers[1].Name != "restore-openai-auth" || sts.Spec.Template.Spec.InitContainers[2].Name != "initialize-file-browser" {
		t.Fatal("runtime must restore employee auth and initialize File Browser")
	}
	if len(sts.Spec.Template.Spec.Containers) != 2 || sts.Spec.Template.Spec.Containers[1].Name != "file-browser" || sts.Spec.Template.Spec.Containers[1].Image != "filebrowser:test" {
		t.Fatal("runtime must include the pinned File Browser sidecar")
	}
	assertContainerCPUTotal(t, sts.Spec.Template.Spec.Containers, "200m", "2")
	if sts.Spec.Template.Spec.Containers[1].Command[0] != "/bin/filebrowser" || sts.Spec.Template.Spec.InitContainers[2].Command[0] != "/bin/sh" {
		t.Fatal("File Browser must use the executable path provided by the pinned image")
	}
	fileBrowserMount := sts.Spec.Template.Spec.Containers[1].VolumeMounts[0]
	if fileBrowserMount.ReadOnly || fileBrowserMount.SubPath != "projects" {
		t.Fatal("File Browser must receive only the writable project Main root")
	}
	fileBrowserDatabaseMount := sts.Spec.Template.Spec.Containers[1].VolumeMounts[1]
	if fileBrowserDatabaseMount.Name != "workspace" || fileBrowserDatabaseMount.MountPath != "/database" || fileBrowserDatabaseMount.SubPath != ".tugantry/filebrowser" {
		t.Fatal("File Browser database must use the employee PVC")
	}
	foundWorkspaceMount := false
	for _, mount := range sts.Spec.Template.Spec.InitContainers[0].VolumeMounts {
		foundWorkspaceMount = foundWorkspaceMount || mount.Name == "workspace" && mount.MountPath == "/workspace"
	}
	if !foundWorkspaceMount || !strings.Contains(sts.Spec.Template.Spec.InitContainers[2].Args[0], "if [ ! -f /database/filebrowser.db ]") {
		t.Fatal("platform init must prepare the workspace before File Browser preserves or initializes its database")
	}
	fileBrowserArgs := strings.Join(sts.Spec.Template.Spec.InitContainers[2].Args, " ")
	if !strings.Contains(fileBrowserArgs, "--perm.create=true") || !strings.Contains(fileBrowserArgs, "--perm.modify=true") || !strings.Contains(fileBrowserArgs, "--perm.delete=true") || !strings.Contains(fileBrowserArgs, "--perm.rename=true") {
		t.Fatal("File Browser write permissions are not constrained as expected")
	}
	if !strings.Contains(fileBrowserArgs, "--perm.download=false") || !strings.Contains(fileBrowserArgs, "users update") || !strings.Contains(fileBrowserArgs, "users add") || !strings.Contains(fileBrowserArgs, "--perm.download=true") {
		t.Fatal("File Browser must disable employee downloads and provision the internal preview reader")
	}
	if len(sts.Spec.Template.Spec.InitContainers[2].Env) != 2 || sts.Spec.Template.Spec.InitContainers[2].Env[0].Name != "TUGANTRY_FILE_BROWSER_USER" || sts.Spec.Template.Spec.InitContainers[2].Env[0].Value != "opaque-owner" || sts.Spec.Template.Spec.InitContainers[2].Env[1].Name != "TUGANTRY_FILE_BROWSER_PREVIEW_USER" || sts.Spec.Template.Spec.InitContainers[2].Env[1].Value != "tugantry-preview-reader" {
		t.Fatal("File Browser init must reconcile the authenticated proxy user")
	}
	if !strings.Contains(fileBrowserArgs, "--locale zh-cn") {
		t.Fatal("File Browser must default to Simplified Chinese")
	}
	if sts.Spec.Template.Spec.Containers[0].ReadinessProbe.InitialDelaySeconds != 0 || sts.Spec.Template.Spec.Containers[0].ReadinessProbe.PeriodSeconds != 1 ||
		sts.Spec.Template.Spec.Containers[1].ReadinessProbe.InitialDelaySeconds != 0 || sts.Spec.Template.Spec.Containers[1].ReadinessProbe.PeriodSeconds != 1 {
		t.Fatal("Runtime and File Browser readiness must begin immediately and poll every second")
	}
	for _, mount := range sts.Spec.Template.Spec.Containers[0].VolumeMounts {
		if mount.Name == "dws-auth" || mount.Name == "xhs-auth" {
			t.Fatal("portable authorization bundles must not be mounted into the Agent container")
		}
	}
	foundDWSSecret, foundXHSSecret := false, false
	for _, volume := range sts.Spec.Template.Spec.Volumes {
		if volume.Name == "dws-auth" && volume.Secret != nil && volume.Secret.SecretName == modelSecretName("opaque-owner") {
			foundDWSSecret = true
		}
		if volume.Name == "xhs-auth" && volume.Secret != nil && volume.Secret.SecretName == modelSecretName("opaque-owner") {
			foundXHSSecret = true
		}
	}
	if !foundDWSSecret || foundXHSSecret {
		t.Fatal("xiaohongshu cookies must remain in the Backend Secret and never be mounted into the employee Runtime")
	}
	for _, volume := range sts.Spec.Template.Spec.Volumes {
		if volume.Name == "file-browser-data" {
			t.Fatal("File Browser database must not use Pod-local EmptyDir")
		}
	}
}

func TestRuntimeReceivesOnlyTheNamespaceGatewayEndpoint(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{
		Namespace:          "tugantry",
		Environment:        "vat",
		OTelTracesEndpoint: "http://tugantry-otel-gateway:4318/v1/traces",
	})
	for _, engine := range []string{"pi", "codex"} {
		env := k.runtimeEnv("opaque-owner", true, engine)
		if got := findEnv(t, env, "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT").Value; got != "http://tugantry-otel-gateway:4318/v1/traces" {
			t.Fatalf("%s endpoint=%q", engine, got)
		}
		if got := findEnv(t, env, "OTEL_RESOURCE_ATTRIBUTES").Value; got != "deployment.environment.name=vat" {
			t.Fatalf("%s resource attributes=%q", engine, got)
		}
		wantService := "tugantry-pi-runtime"
		if engine == "codex" {
			wantService = "tugantry-" + engine + "-runtime"
		}
		if got := findEnv(t, env, "OTEL_SERVICE_NAME").Value; got != wantService {
			t.Fatalf("%s service=%q, want %q", engine, got, wantService)
		}
		for _, item := range env {
			if strings.Contains(item.Name, "CERTIFICATE") || strings.Contains(item.Name, "CLIENT_KEY") {
				t.Fatalf("%s Runtime must not receive Gateway mTLS material: %s", engine, item.Name)
			}
		}
	}
}

func TestEnsureRepairsLegacyOwnerOnlyRuntimeServiceSelector(t *testing.T) {
	principal := "opaque-owner"
	name := runtimeName(principal)
	client := fake.NewSimpleClientset(&corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"},
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{ownerLabel: principal},
			Ports:    []corev1.ServicePort{{Name: "bridge", Port: 8787, TargetPort: intstr.FromInt32(8787)}},
		},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test", FileBrowserImage: "filebrowser:test", BridgeSecret: "backend-secrets", ModelSecret: "model-secrets"})
	if err := k.ensure(context.Background(), name, principal, "pi"); err != nil {
		t.Fatal(err)
	}
	service, err := client.CoreV1().Services("tugantry").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(service.Spec.Selector) != 2 || service.Spec.Selector[ownerLabel] != principal || service.Spec.Selector[appNameLabel] != runtimeAppName {
		t.Fatalf("legacy service selector was not repaired: %+v", service.Spec.Selector)
	}
}

func TestScaleDownRecordsRuntimeNodeBeforeReleasingPVC(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	one := int32(1)
	client := fake.NewSimpleClientset(
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"},
			Spec:       appsv1.StatefulSetSpec{Replicas: &one},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry"},
			Spec:       corev1.PodSpec{NodeName: "runtime-node-2"},
		},
	)
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})

	if err := k.stopIdleRuntime(ctx, name, principal, "test", nil); err != nil {
		t.Fatal(err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sts.Annotations[runtimeLastNodeAnnotation] != "runtime-node-2" {
		t.Fatalf("last runtime node=%q", sts.Annotations[runtimeLastNodeAnnotation])
	}
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		t.Fatalf("runtime replicas=%v, want 0", sts.Spec.Replicas)
	}
	if sts.Spec.Template.Spec.Affinity != nil {
		t.Fatal("recording the last node must not mutate the running Pod template")
	}
}

func TestScaleDownWithoutPodStillReleasesRuntime(t *testing.T) {
	ctx := context.Background()
	name := runtimeName("opaque-owner")
	one := int32(1)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"},
		Spec:       appsv1.StatefulSetSpec{Replicas: &one},
	})
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})

	if err := k.stopIdleRuntime(ctx, name, "opaque-owner", "test", nil); err != nil {
		t.Fatal(err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil || sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		t.Fatalf("runtime was not scaled down without a Pod: replicas=%v err=%v", sts.Spec.Replicas, err)
	}
}

func TestEnsureAddsSoftPreferenceForLastRuntimeNode(t *testing.T) {
	ctx := context.Background()
	principal := "opaque-owner"
	name := runtimeName(principal)
	zero := int32(0)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   "tugantry",
			Annotations: map[string]string{runtimeEngineAnnotation: "pi", runtimeLastNodeAnnotation: "runtime-node-3"},
		},
		Spec: appsv1.StatefulSetSpec{
			Replicas: &zero,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "pi-agent"}},
			}},
		},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace: "tugantry", PiImage: "pi-runtime:test", FileBrowserImage: "filebrowser:test",
		BridgeSecret: "backend-secrets", ModelSecret: "model-secrets",
	})

	if err := k.ensure(ctx, name, principal, "pi"); err != nil {
		t.Fatal(err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	affinity := sts.Spec.Template.Spec.Affinity
	if affinity == nil || affinity.NodeAffinity == nil {
		t.Fatal("last Runtime node did not produce node affinity")
	}
	if affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil {
		t.Fatal("last Runtime node must never become a required scheduling constraint")
	}
	preferred := affinity.NodeAffinity.PreferredDuringSchedulingIgnoredDuringExecution
	if len(preferred) != 1 || !runtimeNodePreferenceMatches(preferred[0], "runtime-node-3") {
		t.Fatalf("unexpected preferred node affinity: %+v", preferred)
	}
	if sts.Spec.Template.Annotations[runtimePreferredNodeAnnotation] != "runtime-node-3" {
		t.Fatalf("preferred node marker=%q", sts.Spec.Template.Annotations[runtimePreferredNodeAnnotation])
	}
}

func TestRuntimeNodePreferenceReplacesOnlyItsPreviousTerm(t *testing.T) {
	other := corev1.PreferredSchedulingTerm{
		Weight: 25,
		Preference: corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{{
			Key: "topology.kubernetes.io/zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"zone-a"},
		}}},
	}
	template := corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{runtimePreferredNodeAnnotation: "runtime-node-1"}},
		Spec: corev1.PodSpec{Affinity: &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
				MatchExpressions: []corev1.NodeSelectorRequirement{{
					Key: "node-role.kubernetes.io/worker", Operator: corev1.NodeSelectorOpExists,
				}},
			}}},
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{
				runtimeNodePreference("runtime-node-1"),
				other,
			},
		}}},
	}

	applyRuntimeNodePreference(&template, "runtime-node-2")

	affinity := template.Spec.Affinity.NodeAffinity
	if affinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatal("existing required node affinity was removed")
	}
	if len(affinity.PreferredDuringSchedulingIgnoredDuringExecution) != 2 {
		t.Fatalf("preferred terms=%+v", affinity.PreferredDuringSchedulingIgnoredDuringExecution)
	}
	if !runtimeNodePreferenceMatches(affinity.PreferredDuringSchedulingIgnoredDuringExecution[1], "runtime-node-2") {
		t.Fatalf("new Runtime node preference missing: %+v", affinity.PreferredDuringSchedulingIgnoredDuringExecution)
	}
	if affinity.PreferredDuringSchedulingIgnoredDuringExecution[0].Preference.MatchExpressions[0].Key != "topology.kubernetes.io/zone" {
		t.Fatal("unrelated node preference was removed")
	}
}

func TestEnsureRemovesLegacyFileBrowserEmptyDir(t *testing.T) {
	principal := "opaque-owner"
	name := runtimeName(principal)
	zero := int32(0)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Annotations: map[string]string{
			runtimeSwitchAnnotation:        "pi",
			runtimeSwitchStartedAnnotation: time.Now().UTC().Format(time.RFC3339Nano),
		}},
		Spec: appsv1.StatefulSetSpec{
			Replicas: &zero,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "pi-agent"}, {Name: "file-browser"}},
				Volumes:    []corev1.Volume{{Name: "file-browser-data", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}},
			}},
		},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test", FileBrowserImage: "filebrowser:test", BridgeSecret: "backend-secrets", ModelSecret: "model-secrets"})
	if err := k.ensure(context.Background(), name, principal, "pi"); err != nil {
		t.Fatal(err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sts.Annotations[runtimeSwitchAnnotation] != "pi" {
		t.Fatal("ensure must retain the cross-Backend switch lease until the target Runtime is ready")
	}
	if err := k.clearRuntimeSwitch(context.Background(), name, "pi"); err != nil {
		t.Fatal(err)
	}
	sts, err = client.AppsV1().StatefulSets("tugantry").Get(context.Background(), name, metav1.GetOptions{})
	if err != nil || sts.Annotations[runtimeSwitchAnnotation] != "" || sts.Annotations[runtimeSwitchStartedAnnotation] != "" {
		t.Fatalf("ready Runtime switch lease was not cleared: annotations=%v err=%v", sts.Annotations, err)
	}
	for _, volume := range sts.Spec.Template.Spec.Volumes {
		if volume.Name == "file-browser-data" {
			t.Fatal("legacy File Browser EmptyDir was not removed")
		}
	}
	if got := sts.Spec.Template.Spec.Containers[1].VolumeMounts[1]; got.Name != "workspace" || got.SubPath != ".tugantry/filebrowser" {
		t.Fatalf("database mount=%+v", got)
	}
	if sts.Spec.Template.Spec.RuntimeClassName != nil || sts.Spec.Template.Spec.HostUsers != nil {
		t.Fatal("existing runtimes must keep RuntimeClass and Pod user namespace disabled")
	}
	if len(sts.Spec.Template.Spec.InitContainers) != 3 || sts.Spec.Template.Spec.InitContainers[0].Name != "restore-dingtalk-auth" || sts.Spec.Template.Spec.InitContainers[1].Name != "restore-openai-auth" || sts.Spec.Template.Spec.InitContainers[2].Name != "initialize-file-browser" {
		t.Fatalf("existing Runtime auth migration is incomplete: %+v", sts.Spec.Template.Spec.InitContainers)
	}
	foundOpenAIAuth := false
	for _, volume := range sts.Spec.Template.Spec.Volumes {
		if volume.Name == "openai-auth" && volume.Secret != nil && volume.Secret.SecretName == modelSecretName(principal) {
			foundOpenAIAuth = true
		}
	}
	if !foundOpenAIAuth {
		t.Fatal("existing Runtime must receive the Backend-managed OpenAI auth volume")
	}
	assertContainerCPUTotal(t, sts.Spec.Template.Spec.Containers, "200m", "2")
}

func TestModelConfigurationNeverReturnsAPIKey(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.ConfigureModel(context.Background(), "employee", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash", APIKey: "super-secret-key"}); err != nil {
		t.Fatal(err)
	}
	settings, err := k.Model(context.Background(), "employee")
	if err != nil {
		t.Fatal(err)
	}
	if !settings.Configured || settings.Provider != "deepseek" || settings.ModelID != "deepseek-flash" {
		t.Fatalf("settings=%+v", settings)
	}
}

func TestExternalDeepSeekSelectionDoesNotStoreEmployeeAPIKey(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.ConfigureModel(ctx, "employee", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash", APIKey: "must-be-ignored"}); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := secret.Data["api-key"]; exists {
		t.Fatal("external DeepSeek API key must not be stored in the employee Secret")
	}
}

func TestLiteLLMSelectionUsesProvisionedEmployeeKeyAndIgnoresSubmittedKey(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName("employee"), Namespace: "tugantry"}, Data: map[string][]byte{"litellm-user-id": []byte("tugantry-employee"), "litellm-api-key": []byte("sk-employee-virtual-key"), "litellm-key-ready": []byte("true")}})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", CompanyDefaultModel: "deepseek-flash", LiteLLMModels: []string{"deepseek-flash"}})
	if err := k.ConfigureModel(ctx, "employee", ModelConfig{Provider: "litellm", ModelID: "deepseek-flash", APIKey: "must-be-ignored"}); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := secret.Data["api-key"]; exists {
		t.Fatal("browser-submitted LiteLLM API key must not be stored")
	}
	if string(secret.Data["litellm-api-key"]) != "sk-employee-virtual-key" {
		t.Fatal("provisioned employee Virtual Key was overwritten")
	}
	settings, err := k.Model(ctx, "employee")
	if err != nil || !settings.Configured || settings.Provider != "litellm" {
		t.Fatalf("settings=%+v err=%v", settings, err)
	}
	k.cfg.LiteLLMModels = nil
	settings, err = k.Model(ctx, "employee")
	if err != nil || settings.Configured {
		t.Fatalf("revoked LiteLLM alias remained configured: settings=%+v err=%v", settings, err)
	}
}

func TestLiteLLMSelectionRequiresProvisionedEmployeeVirtualKey(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry", CompanyDefaultModel: "deepseek-flash", LiteLLMModels: []string{"deepseek-flash"}})
	err := k.ConfigureModel(context.Background(), "employee", ModelConfig{Provider: "litellm", ModelID: "deepseek-flash"})
	if err == nil || !strings.Contains(err.Error(), "Virtual Key") {
		t.Fatalf("expected missing Virtual Key failure, got %v", err)
	}
}

func TestStoresAndReadsEmployeeLiteLLMCredentialWithoutOverwritingModelSettings(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName("employee"), Namespace: "tugantry"}, Data: map[string][]byte{"provider": []byte("litellm"), "model-id": []byte("deepseek-flash")}})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", CompanyDefaultModel: "deepseek-flash", LiteLLMModels: []string{"deepseek-flash"}})
	credential := litellm.Credential{UserID: "tugantry-employee", Key: "sk-employee-virtual-key", PreviousKey: "sk-previous-virtual-key", Ready: false}
	if err := k.StoreLiteLLMCredential(ctx, "employee", credential); err != nil {
		t.Fatal(err)
	}
	got, ok, err := k.LiteLLMCredential(ctx, "employee")
	if err != nil || !ok || got != credential {
		t.Fatalf("credential=%+v ok=%v err=%v", got, ok, err)
	}
	credential.PreviousKey, credential.Ready = "", true
	if err = k.StoreLiteLLMCredential(ctx, "employee", credential); err != nil {
		t.Fatal(err)
	}
	secret, _ := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee"), metav1.GetOptions{})
	if _, exists := secret.Data["litellm-previous-api-key"]; exists {
		t.Fatal("completed rotation retained the previous Virtual Key")
	}
}

func TestReplacingEmployeeLiteLLMCredentialStopsRuntimeUsingOldEnvironment(t *testing.T) {
	ctx := context.Background()
	principal := "employee"
	name := runtimeName(principal)
	one := int32(1)
	client := fake.NewSimpleClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName(principal), Namespace: "tugantry"}, Data: map[string][]byte{
			"litellm-user-id": []byte("tugantry-employee"), "litellm-api-key": []byte("sk-old-employee-virtual-key"), "litellm-key-ready": []byte("true"),
		}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"}, Spec: appsv1.StatefulSetSpec{Replicas: &one}},
	)
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	credential := litellm.Credential{UserID: "tugantry-employee", Key: "sk-new-employee-virtual-key", Ready: false}
	if err := k.StoreLiteLLMCredential(ctx, principal, credential); err != nil {
		t.Fatal(err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		t.Fatal("Runtime using the previous LiteLLM environment was not stopped")
	}
}

func TestReplacingEmployeeLiteLLMCredentialRetriesDeferredRuntimeStop(t *testing.T) {
	ctx := context.Background()
	principal := "employee"
	name := runtimeName(principal)
	one := int32(1)
	client := fake.NewSimpleClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName(principal), Namespace: "tugantry"}, Data: map[string][]byte{
			"litellm-user-id": []byte("tugantry-employee"), "litellm-api-key": []byte("sk-old-employee-virtual-key"), "litellm-key-ready": []byte("true"),
		}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"}, Spec: appsv1.StatefulSetSpec{Replicas: &one}},
	)
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	k.active[name] = 1
	credential := litellm.Credential{UserID: "tugantry-employee", Key: "sk-new-employee-virtual-key", Ready: false}
	if err := k.StoreLiteLLMCredential(ctx, principal, credential); !errors.Is(err, ErrRuntimeBusy) {
		t.Fatalf("active Runtime replacement error=%v", err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil || string(secret.Data["litellm-api-key"]) != "sk-old-employee-virtual-key" || secret.Annotations[liteLLMRestartAnnotation] != "" {
		t.Fatalf("credential changed before the active Runtime could be stopped: secret=%v err=%v", secret, err)
	}
	k.active[name] = 0
	if err = k.StoreLiteLLMCredential(ctx, principal, credential); err != nil {
		t.Fatal(err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil || sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		t.Fatalf("deferred Runtime stop was not completed: replicas=%v err=%v", sts.Spec.Replicas, err)
	}
	secret, err = client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil || secret.Annotations[liteLLMRestartAnnotation] != "" {
		t.Fatalf("completed restart marker was retained: annotations=%v err=%v", secret.Annotations, err)
	}
}

func TestModelReadMarksRetiredSelectionUnconfiguredWithoutMutatingSecret(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName("employee"), Namespace: "tugantry"}, Data: map[string][]byte{
		"provider": []byte("litellm"), "model-id": []byte("claude-fable-5"),
		"litellm-api-key": []byte("sk-employee-virtual-key"), "litellm-key-ready": []byte("true"),
	}})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", CompanyDefaultModel: "deepseek-flash", LiteLLMModels: []string{"deepseek-flash"}})
	settings, err := k.Model(ctx, "employee")
	if err != nil {
		t.Fatal(err)
	}
	if settings.Configured {
		t.Fatalf("retired model must not be marked configured: %+v", settings)
	}
}

func TestModelReadMarksRetiredDirectDeepSeekUnconfigured(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName("employee"), Namespace: "tugantry"}, Data: map[string][]byte{
		"provider": []byte("deepseek"), "model-id": []byte("deepseek-v4-pro"),
	}})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", LiteLLMModels: []string{"deepseek-flash"}})
	settings, err := k.Model(ctx, "employee")
	if err != nil {
		t.Fatal(err)
	}
	if settings.Configured {
		t.Fatalf("retired deepseek model must not be marked configured: %+v", settings)
	}
}

func TestPrepareLiteLLMKeyRotationRejectsActiveRuntime(t *testing.T) {
	ctx := context.Background()
	principal := "employee"
	name := runtimeName(principal)
	one := int32(1)
	client := fake.NewSimpleClientset(&appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry"},
		Spec:       appsv1.StatefulSetSpec{Replicas: &one},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	k.active[name] = 1
	if err := k.PrepareLiteLLMKeyRotation(ctx, principal); err != ErrRuntimeBusy {
		t.Fatalf("active runtime rotation error=%v", err)
	}
	sts, _ := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if sts.Spec.Replicas == nil || *sts.Spec.Replicas != 1 {
		t.Fatal("active runtime was scaled down")
	}
}

func TestClearDevelopmentCacheRejectsActiveRuntime(t *testing.T) {
	ctx := context.Background()
	principal := "employee"
	name := runtimeName(principal)
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry"})
	k.active[name] = 1
	if _, err := k.ClearDevelopmentCache(ctx, principal); err != ErrRuntimeBusy {
		t.Fatalf("active runtime cache cleanup error=%v", err)
	}
}

func TestMissingEmployeeModelConfigurationUsesPlatformDeepSeek(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry"})
	settings, err := k.Model(context.Background(), "new-employee")
	if err != nil || !settings.Configured || settings.Provider != "deepseek" || settings.ModelID != "deepseek-flash" {
		t.Fatalf("settings=%+v err=%v", settings, err)
	}
}

func TestLegacyModelSecretDefaultsToExternalDeepSeek(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.ConfigureModel(ctx, "employee", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash", APIKey: "external-secret"}); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	delete(secret.Data, "provider")
	if _, err = client.CoreV1().Secrets("tugantry").Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	settings, err := k.Model(ctx, "employee")
	if err != nil {
		t.Fatal(err)
	}
	if settings.Provider != "deepseek" || settings.ModelID != "deepseek-flash" || !settings.Configured {
		t.Fatalf("settings=%+v", settings)
	}
}

func TestModelUpdatePreservesEmployeeAuthorizationBundles(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.ConfigureModel(ctx, "employee", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash", APIKey: "model-one"}); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secret.Data["dws-auth-bundle"] = []byte("portable-auth")
	secret.Data["xhs-auth-bundle"] = []byte("portable-xhs-auth")
	if _, err = client.CoreV1().Secrets("tugantry").Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = k.ConfigureModel(ctx, "employee", ModelConfig{Provider: "deepseek-internal", ModelID: "deepseek-v4-flash", APIKey: "model-two"}); err != nil {
		t.Fatal(err)
	}
	secret, err = client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(secret.Data["dws-auth-bundle"]) != "portable-auth" || string(secret.Data["xhs-auth-bundle"]) != "portable-xhs-auth" {
		t.Fatal("model update removed employee authorization bundles")
	}
}

func TestDingTalkBundleIsStoredOnlyInOwnedEmployeeSecret(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.ConfigureModel(ctx, "employee-a", ModelConfig{Provider: "deepseek-internal", ModelID: "deepseek-v4-flash", APIKey: "model"}); err != nil {
		t.Fatal(err)
	}
	bundle := base64.StdEncoding.EncodeToString([]byte("encrypted-portable-auth"))
	if changed, err := k.persistDingTalkBundle(ctx, "employee-a", bundle); err != nil || !changed {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-a"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(secret.Data["dws-auth-bundle"]) != bundle {
		t.Fatal("DingTalk bundle was not stored")
	}
	if _, err = client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-b"), metav1.GetOptions{}); err == nil {
		t.Fatal("authorization leaked to another employee")
	}
}

func TestDingTalkBundlePersistenceIsIdempotentAndPreservesOtherSecretFields(t *testing.T) {
	ctx := context.Background()
	bundle := base64.StdEncoding.EncodeToString([]byte("encrypted-portable-auth"))
	secretName := modelSecretName("employee-a")
	client := fake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: "tugantry"},
		Data: map[string][]byte{
			"dws-auth-bundle": []byte(bundle),
			"mcp-token":       []byte("unrelated-employee-setting"),
		},
	})
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	client.ClearActions()
	changed, err := k.persistDingTalkBundle(ctx, "employee-a", bundle)
	if err != nil || changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() == "update" && action.GetResource().Resource == "secrets" {
			t.Fatal("unchanged DingTalk snapshot caused a Secret update")
		}
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, secretName, metav1.GetOptions{})
	if err != nil || string(secret.Data["mcp-token"]) != "unrelated-employee-setting" {
		t.Fatalf("unrelated Secret field changed: secret=%v err=%v", secret, err)
	}
}

func TestDingTalkBundlePersistenceRetriesSecretConflicts(t *testing.T) {
	ctx := context.Background()
	secretName := modelSecretName("employee-a")
	client := fake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: "tugantry"},
		Data:       map[string][]byte{"provider": []byte("litellm")},
	})
	conflicts := 0
	client.Fake.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, kruntime.Object, error) {
		if action.(k8stesting.UpdateAction).GetObject().(*corev1.Secret).Name == secretName && conflicts == 0 {
			conflicts++
			return true, nil, apierrors.NewConflict(schema.GroupResource{Resource: "secrets"}, secretName, errors.New("simulated conflict"))
		}
		return false, nil, nil
	})
	bundle := base64.StdEncoding.EncodeToString([]byte("refreshed-portable-auth"))
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	changed, err := k.persistDingTalkBundle(ctx, "employee-a", bundle)
	if err != nil || !changed || conflicts != 1 {
		t.Fatalf("changed=%v conflicts=%d err=%v", changed, conflicts, err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, secretName, metav1.GetOptions{})
	if err != nil || string(secret.Data["dws-auth-bundle"]) != bundle || string(secret.Data["provider"]) != "litellm" {
		t.Fatalf("Secret was not safely merged after conflict: secret=%v err=%v", secret, err)
	}
}

func TestDingTalkBundlePersistenceRejectsNonCanonicalOrOversizedBase64(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry"})
	for _, bundle := range []string{"YWJjZA=", strings.Repeat("A", 512*1024+4)} {
		if _, err := k.persistDingTalkBundle(context.Background(), "employee-a", bundle); err == nil {
			t.Fatalf("invalid bundle length=%d was accepted", len(bundle))
		}
	}
}

func TestPostTurnDingTalkSyncRunsForEveryTerminalOutcomeWithoutReplacingIt(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry"})
	sentinel := errors.New("turn failed")
	for _, turnErr := range []error{nil, sentinel, context.Canceled} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		snapshots := 0
		got := k.runWithPostTurnDingTalkSync(ctx, "employee-a", func() error { return turnErr }, func(snapshotCtx context.Context, principal string) (bridgeDingTalkAuthSettings, error) {
			snapshots++
			if snapshotCtx.Err() != nil || principal != "employee-a" {
				t.Fatalf("snapshot context=%v principal=%q", snapshotCtx.Err(), principal)
			}
			return bridgeDingTalkAuthSettings{DingTalkAuthSettings: DingTalkAuthSettings{State: "not_authorized"}}, nil
		})
		if !errors.Is(got, turnErr) || snapshots != 1 {
			t.Fatalf("turnErr=%v got=%v snapshots=%d", turnErr, got, snapshots)
		}
	}
	if got := k.runWithPostTurnDingTalkSync(context.Background(), "employee-a", func() error { return sentinel }, func(context.Context, string) (bridgeDingTalkAuthSettings, error) {
		return bridgeDingTalkAuthSettings{}, errors.New("snapshot unavailable")
	}); !errors.Is(got, sentinel) {
		t.Fatalf("snapshot failure replaced the Turn result: %v", got)
	}
	if got := k.runWithPostTurnDingTalkSync(context.Background(), "employee-a", func() error { return nil }, func(context.Context, string) (bridgeDingTalkAuthSettings, error) {
		return bridgeDingTalkAuthSettings{}, errors.New("snapshot unavailable")
	}); got != nil {
		t.Fatalf("snapshot failure changed a successful Turn result: %v", got)
	}
}

func TestScaleToZeroIsOnlyCalledByUnifiedRuntimeStopFlow(t *testing.T) {
	source, err := os.ReadFile("kubernetes.go")
	if err != nil {
		t.Fatal(err)
	}
	matches := regexp.MustCompile(`scaleReplicas\([^\n]*,\s*0\)`).FindAll(source, -1)
	if len(matches) != 1 || !strings.Contains(string(source), "return k.scaleReplicas(ctx, name, 0)") {
		t.Fatalf("found %d direct scale-to-zero calls; all must remain inside stopIdleRuntimeLocked", len(matches))
	}
}

func TestRuntimeStopPersistsLatestDingTalkSnapshotBeforeScaleDown(t *testing.T) {
	ctx := context.Background()
	principal := "employee-a"
	name := runtimeName(principal)
	one := int32(1)
	oldBundle := base64.StdEncoding.EncodeToString([]byte("old-portable-auth"))
	newBundle := base64.StdEncoding.EncodeToString([]byte("refreshed-portable-auth"))
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}
	client := fake.NewSimpleClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName(principal), Namespace: "tugantry"}, Data: map[string][]byte{"dws-auth-bundle": []byte(oldBundle), "mcp-token": []byte("preserve-me")}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Labels: labels}, Spec: appsv1.StatefulSetSpec{Replicas: &one}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}}}, Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}},
	)
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	k.dingTalkSnapshot = func(_ context.Context, gotName, gotPrincipal string) (bridgeDingTalkAuthSettings, error) {
		if gotName != name || gotPrincipal != principal {
			t.Fatalf("snapshot target name=%q principal=%q", gotName, gotPrincipal)
		}
		return bridgeDingTalkAuthSettings{DingTalkAuthSettings: DingTalkAuthSettings{State: "authorized"}, Bundle: newBundle}, nil
	}
	if err := k.stopIdleRuntime(ctx, name, principal, "test_stop", nil); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil || string(secret.Data["dws-auth-bundle"]) != newBundle || string(secret.Data["mcp-token"]) != "preserve-me" {
		t.Fatalf("latest snapshot was not preserved: secret=%v err=%v", secret, err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil || sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		t.Fatalf("Runtime was not stopped after snapshot persistence: replicas=%v err=%v", sts.Spec.Replicas, err)
	}
}

func TestSnapshotFailureLeavesConfigurationAndReadyRuntimeUnchanged(t *testing.T) {
	ctx := context.Background()
	principal := "employee-a"
	name := runtimeName(principal)
	one := int32(1)
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}
	client := fake.NewSimpleClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName(principal), Namespace: "tugantry"}, Data: map[string][]byte{"provider": []byte("deepseek"), "model-id": []byte("deepseek-flash")}},
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Labels: labels}, Spec: appsv1.StatefulSetSpec{Replicas: &one}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}}}, Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}},
	)
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test"})
	k.dingTalkSnapshot = func(context.Context, string, string) (bridgeDingTalkAuthSettings, error) {
		return bridgeDingTalkAuthSettings{}, errors.New("simulated snapshot failure")
	}
	if err := k.ConfigureModel(ctx, principal, ModelConfig{Provider: "deepseek-internal", ModelID: "deepseek-v4-flash", APIKey: "replacement-model-key"}); err == nil {
		t.Fatal("configuration unexpectedly succeeded after snapshot failure")
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName(principal), metav1.GetOptions{})
	if err != nil || string(secret.Data["provider"]) != "deepseek" || string(secret.Data["model-id"]) != "deepseek-flash" {
		t.Fatalf("model configuration changed despite snapshot failure: secret=%v err=%v", secret, err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil || sts.Spec.Replicas == nil || *sts.Spec.Replicas != 1 {
		t.Fatalf("Runtime stopped despite snapshot failure: replicas=%v err=%v", sts.Spec.Replicas, err)
	}
}

func TestOldRuntimeImageCanScaleDownDuringSnapshotEndpointRollout(t *testing.T) {
	ctx := context.Background()
	principal := "employee-a"
	name := runtimeName(principal)
	one := int32(1)
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}
	client := fake.NewSimpleClientset(
		&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Labels: labels}, Spec: appsv1.StatefulSetSpec{Replicas: &one}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:old"}}}, Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}},
	)
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:new"})
	snapshotCalls := 0
	k.dingTalkSnapshot = func(context.Context, string, string) (bridgeDingTalkAuthSettings, error) {
		snapshotCalls++
		return bridgeDingTalkAuthSettings{}, &bridgeStatusError{status: http.StatusNotFound}
	}
	if err := k.stopIdleRuntime(ctx, name, principal, "test_rollout", nil); err != nil {
		t.Fatal(err)
	}
	if snapshotCalls != 0 {
		t.Fatalf("old Runtime image received %d unsupported snapshot calls", snapshotCalls)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, name, metav1.GetOptions{})
	if err != nil || sts.Spec.Replicas == nil || *sts.Spec.Replicas != 0 {
		t.Fatalf("old Runtime was not reclaimed during rollout: replicas=%v err=%v", sts.Spec.Replicas, err)
	}
}

func TestXiaohongshuBundleIsValidatedAndStoredOnlyInOwnedEmployeeSecret(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.ConfigureModel(ctx, "employee-a", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash"}); err != nil {
		t.Fatal(err)
	}
	bundle := base64.StdEncoding.EncodeToString([]byte(`{"a1":"opaque-a1","web_session":"opaque-session","saved_at":1}`))
	if err := k.persistXiaohongshuBundle(ctx, "employee-a", "", bundle); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-a"), metav1.GetOptions{})
	if err != nil || string(secret.Data["xhs-auth-bundle"]) != bundle {
		t.Fatalf("secret=%v err=%v", secret, err)
	}
	bad := base64.StdEncoding.EncodeToString([]byte(`{"a1":"opaque-a1","web_session":"opaque-session","unexpected":"file"}`))
	if err = k.persistXiaohongshuBundle(ctx, "employee-a", bundle, bad); err == nil {
		t.Fatal("unexpected cookie fields must be rejected")
	}
	badType := base64.StdEncoding.EncodeToString([]byte(`{"a1":{"nested":"value"},"web_session":"opaque-session"}`))
	if err = k.persistXiaohongshuBundle(ctx, "employee-a", bundle, badType); err == nil {
		t.Fatal("non-string cookie values must be rejected")
	}
	if _, err = client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-b"), metav1.GetOptions{}); err == nil {
		t.Fatal("authorization leaked to another employee")
	}
}

func TestXiaohongshuExecutionRequiresEmployeeAuthorizationBundle(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry"})
	if err := k.ConfigureModel(ctx, "employee-a", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash"}); err != nil {
		t.Fatal(err)
	}

	_, err := k.ExecuteXiaohongshu(ctx, "employee-a", xhsworker.ExecuteRequest{Argv: []string{"status"}})
	if !errors.Is(err, xhsworker.ErrNotAuthorized) {
		t.Fatalf("err=%v", err)
	}
}

func TestXiaohongshuAuthorizationAllowsRecoveryFromInvalidStoredBundle(t *testing.T) {
	const token = "01234567890123456789012345678901"
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/status" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatalf("unexpected worker request path=%q authorization=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_bundle"}`))
	}))
	defer worker.Close()

	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", XiaohongshuWorkerURL: worker.URL, XiaohongshuWorkerToken: token})
	if err := k.ConfigureModel(ctx, "employee-a", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash"}); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-a"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	secret.Data["xhs-auth-bundle"] = []byte("obsolete-bundle")
	if _, err = client.CoreV1().Secrets("tugantry").Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}

	status, err := k.XiaohongshuAuthorization(ctx, "employee-a")
	if err != nil || status.State != "not_authorized" {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}

func TestRuntimeNameDoesNotExposePrincipal(t *testing.T) {
	name := runtimeName("employee@example.com")
	if name == "employee@example.com" || len(name) != 23 {
		t.Fatalf("unexpected opaque name %q", name)
	}
}

func TestDreaminaRuntimeTokenIsEmployeeScoped(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test", FileBrowserImage: "filebrowser:test", BridgeToken: "012345678901234567890123"})
	ctx := context.Background()
	if err := k.ensureDreaminaRuntimeToken(ctx, "employee-a"); err != nil {
		t.Fatal(err)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-a"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	token := string(secret.Data["dreamina-runtime-token"])
	if len(token) < 32 || !k.AuthenticateDreaminaRuntime(ctx, "employee-a", token) {
		t.Fatal("employee token was not accepted")
	}
	if k.AuthenticateDreaminaRuntime(ctx, "employee-b", token) || k.AuthenticateDreaminaRuntime(ctx, "employee-a", token+"x") {
		t.Fatal("employee token crossed its ownership boundary")
	}
}

func TestRuntimeTokensAreFilledWithOneEmployeeWrite(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", ModelSecret: "platform-model"})
	if err := k.ConfigureModel(ctx, "employee-a", ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash"}); err != nil {
		t.Fatal(err)
	}
	client.ClearActions()
	if err := k.ensureRuntimeTokens(ctx, "employee-a"); err != nil {
		t.Fatal(err)
	}
	gets, updates := 0, 0
	for _, action := range client.Actions() {
		if action.GetResource().Resource != "secrets" {
			continue
		}
		if action.GetVerb() == "get" {
			gets++
		}
		if action.GetVerb() == "update" {
			updates++
		}
	}
	if gets != 1 || updates != 1 {
		t.Fatalf("first token fill used secret get/update=%d/%d, want 1/1", gets, updates)
	}
	secret, err := client.CoreV1().Secrets("tugantry").Get(ctx, modelSecretName("employee-a"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range employeeRuntimeTokenKeys {
		if len(secret.Data[key]) < 32 {
			t.Fatalf("runtime token %s was not initialized", key)
		}
	}
	client.ClearActions()
	if err := k.ensureRuntimeTokens(ctx, "employee-a"); err != nil {
		t.Fatal(err)
	}
	gets, updates = 0, 0
	for _, action := range client.Actions() {
		if action.GetResource().Resource == "secrets" && action.GetVerb() == "get" {
			gets++
		}
		if action.GetResource().Resource == "secrets" && action.GetVerb() == "update" {
			updates++
		}
	}
	if gets != 1 || updates != 0 {
		t.Fatalf("steady-state token ensure used secret get/update=%d/%d, want 1/0", gets, updates)
	}
}

func TestRejectsUnsupportedRuntimeEngineCreation(t *testing.T) {
	k := newKubernetesWithClient(fake.NewSimpleClientset(), KubernetesConfig{Namespace: "tugantry", CodexImage: "codex-runtime:test"})
	if _, err := k.imageForEngine("open-design"); err == nil {
		t.Fatal("retired runtime can be created")
	}
}

func TestKubernetesResolveSkillCatalogModel(t *testing.T) {
	ctx := context.Background()
	staleSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: modelSecretName("employee-stale"), Namespace: "tugantry"},
		Data:       map[string][]byte{"provider": []byte("deepseek"), "model-id": []byte("deepseek-chat")},
	}
	k := newKubernetesWithClient(fake.NewSimpleClientset(staleSecret), KubernetesConfig{
		Namespace:     "tugantry",
		LiteLLMModels: []string{"deepseek-flash"},
	})
	if got := k.resolveSkillCatalogModel(ctx, "employee-stale", ""); got != "deepseek-flash" {
		t.Fatalf("stale empty model resolved to %q, want deepseek-flash", got)
	}
	if got := k.resolveSkillCatalogModel(ctx, "employee-stale", "bogus-model"); got != "bogus-model" {
		t.Fatalf("explicit invalid model rewritten to %q", got)
	}
	validSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: modelSecretName("employee-valid"), Namespace: "tugantry"},
		Data:       map[string][]byte{"provider": []byte("litellm"), "model-id": []byte("deepseek-flash")},
	}
	k2 := newKubernetesWithClient(fake.NewSimpleClientset(validSecret), KubernetesConfig{
		Namespace:     "tugantry",
		LiteLLMModels: []string{"deepseek-flash"},
	})
	if got := k2.resolveSkillCatalogModel(ctx, "employee-valid", ""); got != "deepseek-flash" {
		t.Fatalf("valid empty model resolved to %q, want deepseek-flash", got)
	}
}

func TestPromptTaskReleasesTaskLockBeforePostTurnAuthSync(t *testing.T) {
	previous := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = previous })
	const owner = "prompt-sync-owner"
	name := runtimeName(owner)
	one := int32(1)
	labels := map[string]string{ownerLabel: owner, appNameLabel: runtimeAppName}
	client := fake.NewSimpleClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: modelSecretName(owner), Namespace: "tugantry"}, Data: map[string][]byte{"provider": []byte("deepseek"), "model-id": []byte("deepseek-flash")}},
		&appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "tugantry", Labels: labels, Annotations: map[string]string{runtimeEngineAnnotation: "pi"}},
			Spec:       appsv1.StatefulSetSpec{Replicas: &one, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}}}}},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "tugantry", Labels: labels},
			Spec:       corev1.PodSpec{NodeName: "runtime-node-1", Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:test"}}},
			Status: corev1.PodStatus{
				Phase:             corev1.PodRunning,
				Conditions:        []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionTrue}, {Type: corev1.PodReady, Status: corev1.ConditionTrue}},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "pi-agent", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}},
			},
		},
	)
	installStatefulSetScaleReactors(t, client)
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "tugantry", Image: "runtime:test", BridgeToken: "test-prompt-bridge-token", RequestTimeout: time.Second, StartTimeout: 2 * time.Second})
	k.probeInterval = 5 * time.Millisecond
	k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
		return RuntimeEngineState{Engine: "pi"}, nil
	}
	snapshotStarted := make(chan struct{})
	releaseSnapshot := make(chan struct{})
	snapshotDone := make(chan struct{})
	var snapshotCalls int
	http.DefaultTransport = observerTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/healthz"):
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true,"engine":"pi","active":0,"queued":0}`)), Request: r}, nil
		case strings.HasSuffix(r.URL.Path, "/turns"):
			body := "{\"seq\":1,\"type\":\"text_delta\",\"data\":\"确认\"}\n{\"seq\":2,\"type\":\"done\",\"data\":{},\"terminal\":true}\n"
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		case strings.HasSuffix(r.URL.Path, "/dingtalk/auth/snapshot"):
			snapshotCalls++
			if snapshotCalls == 1 {
				close(snapshotStarted)
				<-releaseSnapshot
				close(snapshotDone)
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"state":"not_authorized"}`)), Request: r}, nil
		default:
			return nil, errors.New("unexpected bridge request: " + r.URL.Path)
		}
	})
	ctx := context.Background()
	task := TaskRef{ProjectKey: "abcd", Key: "ef12", Engine: "pi", RunID: strings.Repeat("1", 32)}
	if err := k.PromptTask(ctx, owner, task, "先分析", func(Event) error { return nil }); err != nil {
		close(releaseSnapshot)
		t.Fatalf("first PromptTask failed: %v", err)
	}
	<-snapshotStarted
	active, err := k.hasActivity(ctx, name)
	if err != nil || !active {
		close(releaseSnapshot)
		t.Fatalf("expected runtime activity lease to remain held during background post-turn sync: active=%v err=%v", active, err)
	}
	task2 := task
	task2.RunID = strings.Repeat("2", 32)
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- k.PromptTask(ctx, owner, task2, "确定", func(Event) error { return nil })
	}()
	select {
	case err := <-secondDone:
		if err != nil {
			close(releaseSnapshot)
			t.Fatalf("second PromptTask failed while background auth sync was blocked: %v", err)
		}
	case <-time.After(time.Second):
		close(releaseSnapshot)
		t.Fatal("second PromptTask blocked on post-turn DingTalk sync lock")
	}
	close(releaseSnapshot)
	<-snapshotDone
}

func TestDirectSystemLLMK8sPodEnvAndServiceName(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace:           "tugantry",
		BackendServiceName:  "tugantry-backend",
		PiImage:             "tugantry-runtime-pi:test",
		CodexImage:          "tugantry-runtime-codex:test",
		FileBrowserImage:    "filebrowser:test",
		BridgeToken:         "012345678901234567890123",
		BridgeSecret:        "tugantry-backend-secrets",
		ModelSecret:         "tugantry-model-secrets",
		LLMProvider:         "deepseek",
		CompanyDefaultModel: "deepseek-flash",
		LiteLLMBaseURL:      "https://api.deepseek.com/v1",
		LiteLLMModels:       []string{"deepseek-flash"},
		DirectSystemLLM:     true,
	})
	if err := k.ConfigureSystemLLM(ctx, SystemLLMConfig{
		Provider: "deepseek",
		BaseURL:  "https://api.deepseek.com/v1",
		ModelID:  "deepseek-flash",
		Models:   []string{"deepseek-flash"},
		APIKey:   "sk-direct-test-key-12345678",
	}); err != nil {
		t.Fatalf("ConfigureSystemLLM failed: %v", err)
	}
	modelSecret, err := client.CoreV1().Secrets("tugantry").Get(ctx, "tugantry-model-secrets", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected platform model secret to be created: %v", err)
	}
	if string(modelSecret.Data["deepseek-api-key"]) != "sk-direct-test-key-12345678" || string(modelSecret.Data["api-key"]) != "sk-direct-test-key-12345678" {
		t.Fatalf("expected synced deepseek-api-key & api-key in secret, got %+v", modelSecret.Data)
	}
	if err := k.ensure(ctx, "pi-alice", "alice", "pi"); err != nil {
		t.Fatalf("ensure in DirectSystemLLM mode failed: %v", err)
	}
	sts, err := client.AppsV1().StatefulSets("tugantry").Get(ctx, "pi-alice", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected runtime StatefulSet: %v", err)
	}
	if sts.Spec.Template.Spec.ServiceAccountName != "tugantry-runtime" {
		t.Fatalf("expected ServiceAccountName tugantry-runtime, got %q", sts.Spec.Template.Spec.ServiceAccountName)
	}
	if len(sts.Spec.VolumeClaimTemplates) != 1 || sts.Spec.VolumeClaimTemplates[0].Name != "workspace" {
		t.Fatalf("expected workspace PVC template, got %+v", sts.Spec.VolumeClaimTemplates)
	}
	env := sts.Spec.Template.Spec.Containers[0].Env
	liteLLMKey := findEnv(t, env, "TUGANTRY_LITELLM_API_KEY")
	if liteLLMKey.ValueFrom.SecretKeyRef.Optional == nil || !*liteLLMKey.ValueFrom.SecretKeyRef.Optional {
		t.Fatalf("expected TUGANTRY_LITELLM_API_KEY to be optional in DirectSystemLLM mode, got %+v", liteLLMKey.ValueFrom.SecretKeyRef)
	}
	platformKey := findEnv(t, env, "TUGANTRY_PLATFORM_MODEL_API_KEY")
	if platformKey.ValueFrom.SecretKeyRef.Name != "tugantry-model-secrets" || platformKey.ValueFrom.SecretKeyRef.Key != "api-key" {
		t.Fatalf("expected TUGANTRY_PLATFORM_MODEL_API_KEY fallback, got %+v", platformKey)
	}
	taskAdminURL := findEnv(t, env, "TUGANTRY_TASK_ADMIN_URL")
	if taskAdminURL.Value != "http://tugantry-backend:8080/internal/v1/task-admin/execute" && !strings.HasPrefix(taskAdminURL.Value, "http://tugantry-backend.") {
		t.Fatalf("expected configurable BackendServiceName in TUGANTRY_TASK_ADMIN_URL, got %q", taskAdminURL.Value)
	}
	qichachaURL := findEnv(t, env, "TUGANTRY_QICHACHA_URL")
	if qichachaURL.Value != "http://tugantry-backend.tugantry.svc:8080/internal/v1/qichacha/execute" {
		t.Fatalf("expected http://tugantry-backend.tugantry.svc:8080/..., got %q", qichachaURL.Value)
	}
	if _, err := client.CoreV1().Pods("tugantry").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pi-alice-0", Labels: map[string]string{appNameLabel: runtimeAppName}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create fake runtime pod: %v", err)
	}
	if err := k.ConfigureSystemLLM(ctx, SystemLLMConfig{
		Provider: "deepseek",
		BaseURL:  "https://api.deepseek.com/v1",
		ModelID:  "deepseek-flash",
		Models:   []string{"deepseek-flash"},
		APIKey:   "sk-rotated-direct-key-87654321",
	}); err != nil {
		t.Fatalf("ConfigureSystemLLM rotation failed: %v", err)
	}
	if _, err := client.CoreV1().Pods("tugantry").Get(ctx, "pi-alice-0", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected existing runtime pod to be deleted for secret reload, got err=%v", err)
	}
}

func TestRuntimeEnvOmitsLLMKeysInModelProxyMode(t *testing.T) {
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace:           "tugantry",
		BackendServiceName:  "tugantry-backend",
		ModelSecret:         "tugantry-model-secrets",
		LLMProvider:         "deepseek",
		CompanyDefaultModel: "deepseek-flash",
		LiteLLMBaseURL:      "https://api.deepseek.com/v1",
		LiteLLMModels:       []string{"deepseek-flash"},
		DirectSystemLLM:     true,
		RuntimeModelProxy:   true,
		BridgeToken:         strings.Repeat("b", 32),
	})

	for _, engine := range []string{"pi", "codex"} {
		env := k.runtimeEnv("oidc:alice", true, engine)
		if v := findEnv(t, env, "TUGANTRY_MODEL_PROXY_MODE"); v.Value != "1" {
			t.Fatalf("%s: expected TUGANTRY_MODEL_PROXY_MODE=1, got %+v", engine, v)
		}
		if v := findEnv(t, env, "TUGANTRY_LITELLM_BASE_URL"); v.Value != "http://tugantry-backend.tugantry.svc:8080/internal/v1/model-proxy" {
			t.Fatalf("%s: expected internal model proxy base URL, got %+v", engine, v)
		}
		for _, forbidden := range []string{
			"TUGANTRY_MODEL_API_KEY",
			"TUGANTRY_DEEPSEEK_API_KEY",
			"TUGANTRY_LITELLM_API_KEY",
			"TUGANTRY_LITELLM_CODEX_API_KEY",
			"TUGANTRY_PLATFORM_MODEL_API_KEY",
			"TUGANTRY_PLATFORM_LITELLM_API_KEY",
		} {
			for _, item := range env {
				if item.Name == forbidden {
					t.Fatalf("%s: forbidden LLM key env %s mounted in model proxy mode", engine, forbidden)
				}
			}
		}
	}

	gotDerived := EmployeeBridgeToken(strings.Repeat("b", 32), "oidc:alice")
	if gotDerived == "" || gotDerived == strings.Repeat("b", 32) {
		t.Fatalf("expected non-empty derived employee bridge token")
	}
	if err := k.ensureRuntimeTokens(context.Background(), "oidc:alice"); err != nil {
		t.Fatal(err)
	}
	sec, err := client.CoreV1().Secrets("tugantry").Get(context.Background(), modelSecretName("oidc:alice"), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if string(sec.Data["bridge-runtime-token"]) != gotDerived {
		t.Fatalf("EmployeeBridgeToken mismatch against secret data: %q vs %q", gotDerived, string(sec.Data["bridge-runtime-token"]))
	}
}

func TestPreprovisionedBridgeSecretSkipsEmployeeSecretsAndMarksToolRefsOptional(t *testing.T) {
	ctx := context.Background()
	client := fake.NewSimpleClientset()
	client.PrependReactor("*", "secrets", func(_ k8stesting.Action) (bool, kruntime.Object, error) {
		return true, nil, errors.New("secrets API must not be touched when PreprovisionedBridgeSecret is enabled")
	})
	k := newKubernetesWithClient(client, KubernetesConfig{
		Namespace:                  "tugantry",
		BackendServiceName:         "tugantry-backend",
		PiImage:                    "pi-runtime:test",
		CodexImage:                 "codex-runtime:test",
		FileBrowserImage:           "filebrowser:test",
		BridgeSecret:               "tugantry-backend-secrets",
		ModelSecret:                "tugantry-model-secrets",
		LLMProvider:                "deepseek",
		CompanyDefaultModel:        "deepseek-flash",
		LiteLLMModels:              []string{"deepseek-flash"},
		DirectSystemLLM:            true,
		RuntimeModelProxy:          true,
		PreprovisionedBridgeSecret: true,
		BridgeToken:                strings.Repeat("b", 32),
	})

	if err := k.ensure(ctx, runtimeName("oidc:alice"), "oidc:alice", "pi"); err != nil {
		t.Fatalf("expected ensure() to succeed without Secrets RBAC, got %v", err)
	}
	if err := k.ConfigureSystemLLM(ctx, SystemLLMConfig{
		Provider: "deepseek",
		BaseURL:  "https://api.deepseek.com/v1",
		ModelID:  "deepseek-flash",
		Models:   []string{"deepseek-flash"},
		APIKey:   "sk-backend-only-key",
	}); err != nil {
		t.Fatalf("expected ConfigureSystemLLM to skip Secrets mutation in proxy mode, got %v", err)
	}

	env := k.runtimeEnv("oidc:alice", true, "pi")
	bridgeEnv := findEnv(t, env, "BRIDGE_TOKEN")
	if bridgeEnv.ValueFrom == nil || bridgeEnv.ValueFrom.SecretKeyRef == nil || bridgeEnv.ValueFrom.SecretKeyRef.Name != "tugantry-backend-secrets" || bridgeEnv.ValueFrom.SecretKeyRef.Key != "bridge-runtime-token" {
		t.Fatalf("expected BRIDGE_TOKEN to reference pre-provisioned tugantry-backend-secrets, got %+v", bridgeEnv)
	}
	if prov := findEnv(t, env, "TUGANTRY_MODEL_PROVIDER"); prov.Value != "deepseek" || prov.ValueFrom != nil {
		t.Fatalf("expected plain TUGANTRY_MODEL_PROVIDER in secretless mode, got %+v", prov)
	}
	if mid := findEnv(t, env, "TUGANTRY_MODEL_ID"); mid.Value != "deepseek-flash" || mid.ValueFrom != nil {
		t.Fatalf("expected plain TUGANTRY_MODEL_ID in secretless mode, got %+v", mid)
	}
	empSecret := modelSecretName("oidc:alice")
	for _, item := range env {
		if item.ValueFrom != nil && item.ValueFrom.SecretKeyRef != nil && item.ValueFrom.SecretKeyRef.Name == empSecret {
			if item.ValueFrom.SecretKeyRef.Optional == nil || !*item.ValueFrom.SecretKeyRef.Optional {
				t.Fatalf("expected employee Secret ref %s to be optional in PreprovisionedBridgeSecret mode", item.Name)
			}
		}
	}
	if tok := k.employeeBridgeToken(runtimeName("oidc:alice")); tok != strings.Repeat("b", 32) {
		t.Fatalf("expected pre-provisioned runtime bridge token to match BridgeToken, got %q", tok)
	}
}
