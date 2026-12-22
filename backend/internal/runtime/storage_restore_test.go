package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tugantry/backend/internal/workspace"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

func restoreRuntimeFixture(t *testing.T, owners ...string) (*Kubernetes, *workspace.Store, *fake.Clientset, string, string, string) {
	t.Helper()
	store, err := workspace.Open("file:" + t.Name() + "?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	ctx, now := context.Background(), time.Now()
	principal := "restore-owner"
	if len(owners) > 0 {
		principal = owners[0]
	}
	name := runtimeName(principal)
	life, err := store.ObserveRuntimeDetached(ctx, name, "pi", "source-uid", "source-pv", "retain", 10<<30, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.UpsertRuntimeSnapshot(ctx, workspace.RuntimeVolumeSnapshot{ID: "source-snapshot", RuntimeName: name, MountGeneration: life.MountGeneration, Kind: "generation", SnapshotName: "source-snapshot", SourcePVCUID: "source-uid", State: "ready"}, now); err != nil {
		t.Fatal(err)
	}
	if err = store.BeginRuntimeArchive(ctx, name, "source-snapshot", "source-uid", now); err != nil {
		t.Fatal(err)
	}
	if err = store.CompleteRuntimeArchive(ctx, name, now); err != nil {
		t.Fatal(err)
	}
	client := fake.NewSimpleClientset()
	k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "test", PiImage: "runtime:new", StorageLifecycleEnabled: true, Coordinator: store})
	k.readRecoverySnapshot = func(context.Context, string) (recoverySnapshotInfo, error) {
		return recoverySnapshotInfo{UID: "snapshot-uid", Owner: principal, ClaimName: "workspace-" + name + "-0", Ready: true}, nil
	}
	holder, err := store.AcquireControlLease(ctx, name+"/engine", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return k, store, client, principal, name, holder
}

func TestStorageRecoveryRequiresVerificationWithoutAnOptIn(t *testing.T) {
	k, store, _, principal, _, _ := restoreRuntimeFixture(t)
	status, err := k.PrepareWarm(context.Background(), principal)
	if err != nil || status.State != "storage_restoring" || status.AttemptID == "" {
		t.Fatalf("default restore did not register a verified attempt: %+v %v", status, err)
	}
	// A coordinator with only the former lifecycle contract must not silently
	// restore using the old project-count condition.
	k.coordinator = struct {
		RuntimeCoordinator
		RuntimeStorageCoordinator
	}{store, store}
	if _, err = k.PrepareWarm(context.Background(), principal); restoreErrorCode(err) != "restore_unavailable" {
		t.Fatalf("incomplete restore coordinator was accepted: %v", err)
	}
}

func restoredClaim(principal, name, allocation string) *corev1.PersistentVolumeClaim {
	group := "snapshot.storage.k8s.io"
	return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "workspace-" + name + "-0", Namespace: "test", UID: types.UID("restored-uid"), Labels: map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName, restoreAllocationLabel: allocation}},
		Spec: corev1.PersistentVolumeClaimSpec{VolumeName: "restored-pv", DataSource: &corev1.TypedLocalObjectReference{APIGroup: &group, Kind: "VolumeSnapshot", Name: "source-snapshot"}}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
}

func TestVerifiedRestoreAcceptsEmptyWorkspaceAndBindsFreshClaim(t *testing.T) {
	k, store, client, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	r, restoring, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
	if err != nil || !restoring || !r.evidence.FreshClaimPending {
		t.Fatalf("prepare=%+v %v", r, err)
	}
	if _, err = client.CoreV1().PersistentVolumeClaims("test").Create(ctx, restoredClaim(principal, name, r.lifecycle.RestoreAttemptID), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	activations := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-TuGantry-Principal") != principal || req.Header.Get("X-TuGantry-Restore-Attempt") != r.lifecycle.RestoreAttemptID || req.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("restore identity was not bound")
		}
		activated := req.Method == http.MethodPost
		if activated {
			activations++
		}
		_ = json.NewEncoder(w).Encode(workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Digest: strings.Repeat("a", 64), AttemptID: r.lifecycle.RestoreAttemptID, Activated: activated})
	}))
	defer server.Close()
	if err = k.finishVerifiedRestore(ctx, principal, name, r, NewBridge(server.URL, "test-token", time.Second)); err != nil {
		t.Fatal(err)
	}
	final, _ := store.RuntimeStorage(ctx, name)
	if final.State != workspace.RuntimeStorageHot || final.PVCUID != "restored-uid" || final.MountGeneration != 2 || activations != 1 {
		t.Fatalf("final=%+v activations=%d", final, activations)
	}
}

func TestLegacyEmptyRestoreRequiresSnapshotComparisonBeforeActivation(t *testing.T) {
	k, store, client, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	_, _ = client.CoreV1().PersistentVolumeClaims("test").Create(ctx, restoredClaim(principal, name, ""), metav1.CreateOptions{})
	r, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Error("unverified legacy workspace was activated")
		}
		_ = json.NewEncoder(w).Encode(workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Digest: strings.Repeat("a", 64), AttemptID: r.lifecycle.RestoreAttemptID})
	}))
	defer server.Close()
	err = k.finishVerifiedRestore(ctx, principal, name, r, NewBridge(server.URL, "test", time.Second))
	if restoreErrorCode(err) != "restore_verification_required" {
		t.Fatalf("error=%v", err)
	}
	lifecycle, _ := store.RuntimeStorage(ctx, name)
	if lifecycle.State == workspace.RuntimeStorageHot {
		t.Fatal("unverified legacy workspace became hot")
	}
}

func TestLegacyRestoreWithNavigationRecordsContinuesAndSurvivesRestart(t *testing.T) {
	for _, archived := range []bool{false, true} {
		t.Run(map[bool]string{false: "active_projects", true: "archived_projects_only"}[archived], func(t *testing.T) {
			k, store, client, principal, name, holder := restoreRuntimeFixture(t)
			ctx := context.Background()
			if _, err := client.CoreV1().PersistentVolumeClaims("test").Create(ctx, restoredClaim(principal, name, ""), metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			r, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
			if err != nil {
				t.Fatal(err)
			}
			var activations atomic.Int32
			var activated atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/readyz" {
					_ = json.NewEncoder(w).Encode(RuntimeEngineState{Engine: "pi", RestoreProtocolVersion: 1, RestoreRequired: true, RestoreActivated: activated.Load()})
					return
				}
				if req.Method == http.MethodPost {
					activations.Add(1)
					activated.Store(true)
				}
				report := workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 1, Integrity: "ok", Digest: strings.Repeat("a", 64), AttemptID: r.lifecycle.RestoreAttemptID, Activated: activated.Load()}
				if archived {
					report.ArchivedProjects, report.ArchivedTasks = 2, 13
				} else {
					report.Projects, report.Tasks = 1, 1
				}
				_ = json.NewEncoder(w).Encode(report)
			}))
			defer server.Close()
			if err = k.finishVerifiedRestore(ctx, principal, name, r, NewBridge(server.URL, "test", time.Second)); err != nil {
				t.Fatal(err)
			}
			life, err := store.RuntimeStorage(ctx, name)
			if err != nil || life.State != workspace.RuntimeStorageHot || life.PVCUID != "restored-uid" || life.MountGeneration != 2 || activations.Load() != 1 {
				t.Fatalf("legacy restore did not complete: lifecycle=%+v activations=%d error=%v", life, activations.Load(), err)
			}
			evidence, err := workspace.DecodeRuntimeRestoreEvidence(life.RestoreEvidence)
			if err != nil || evidence.FreshClaim || evidence.ApprovedDigest != "" || evidence.ApprovedAt != "" || evidence.FilesDigest != "" {
				t.Fatalf("automatic recovery fabricated allocation or approval: %+v %v", evidence, err)
			}
			activated.Store(false) // A restarted Runtime has lost its in-memory activation.
			for range 2 {
				if err = k.resumeCompletedRestore(ctx, principal, name, NewBridge(server.URL, "test", time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			afterRestart, err := store.RuntimeStorage(ctx, name)
			if err != nil || afterRestart.MountGeneration != life.MountGeneration || afterRestart.RestoreAttemptID != life.RestoreAttemptID || activations.Load() != 2 {
				t.Fatalf("restart lost or repeated recovery: lifecycle=%+v activations=%d error=%v", afterRestart, activations.Load(), err)
			}
		})
	}
}

func TestLegacyRestoreDoesNotIgnoreConflictingOrIncompleteApproval(t *testing.T) {
	for _, mismatched := range []bool{false, true} {
		t.Run(map[bool]string{false: "incomplete", true: "different_digest"}[mismatched], func(t *testing.T) {
			k, store, client, principal, name, holder := restoreRuntimeFixture(t)
			ctx := context.Background()
			if _, err := client.CoreV1().PersistentVolumeClaims("test").Create(ctx, restoredClaim(principal, name, ""), metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			r, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
			if err != nil {
				t.Fatal(err)
			}
			r.evidence.ApprovedDigest = strings.Repeat("a", 64)
			if mismatched {
				r.evidence.ApprovedDigest = strings.Repeat("b", 64)
				r.evidence.ApprovedAt = time.Now().UTC().Format(time.RFC3339Nano)
				r.evidence.FilesDigest = strings.Repeat("c", 64)
			}
			var activations atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodPost {
					activations.Add(1)
				}
				_ = json.NewEncoder(w).Encode(workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Projects: 1, Digest: strings.Repeat("a", 64), AttemptID: r.lifecycle.RestoreAttemptID, Activated: req.Method == http.MethodPost})
			}))
			defer server.Close()
			err = k.finishVerifiedRestore(ctx, principal, name, r, NewBridge(server.URL, "test", time.Second))
			if restoreErrorCode(err) != "restore_verification_required" || activations.Load() != 0 {
				t.Fatalf("approval problem was ignored before activation: error=%v activations=%d", err, activations.Load())
			}
		})
	}
}

func TestRestoreStatusStaysClosedAcrossBackendReplicasUntilDurableCompletion(t *testing.T) {
	k, store, client, principal, name, _ := restoreRuntimeFixture(t)
	ctx := context.Background()
	life, _, _ := store.PrepareRuntimeRestore(ctx, name, time.Now())
	labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName, appsv1.ControllerRevisionHashLabelKey: "revision"}
	sts := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", Generation: 1}, Spec: appsv1.StatefulSetSpec{Replicas: intptr(1), Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:new"}}}}}, Status: appsv1.StatefulSetStatus{ObservedGeneration: 1, CurrentRevision: "revision", UpdateRevision: "revision", ReadyReplicas: 1, UpdatedReplicas: 1}}
	_, _ = client.AppsV1().StatefulSets("test").Create(ctx, sts, metav1.CreateOptions{})
	_, _ = client.CoreV1().Pods("test").Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "test", Labels: labels}, Spec: sts.Spec.Template.Spec, Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "pi-agent", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}, metav1.CreateOptions{})
	second := newKubernetesWithClient(client, k.cfg)
	for _, backend := range []*Kubernetes{k, second} {
		backend.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
			return RuntimeEngineState{Engine: "pi"}, nil
		}
		backend.setWarmStatus(name, RuntimeStatus{State: "ready", Progress: 100})
		status, err := backend.RuntimeStatus(ctx, principal)
		if err != nil || status.State != "storage_verifying" || status.AttemptID != life.RestoreAttemptID {
			t.Fatalf("status=%+v %v", status, err)
		}
	}
}

func TestRestoreSourceRejectsWrongOwnerSnapshotAndReplacedPVC(t *testing.T) {
	k, store, client, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	claim := restoredClaim("another-owner", name, "")
	_, _ = client.CoreV1().PersistentVolumeClaims("test").Create(ctx, claim, metav1.CreateOptions{})
	if _, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store); restoreErrorCode(err) != "restore_source_mismatch" {
		t.Fatalf("owner mismatch=%v", err)
	}
	e := workspace.RuntimeRestoreEvidence{TargetPVCUID: "previous-uid"}
	if err := bindRestoreClaim(&e, restoredClaim(principal, name, ""), principal, "source-snapshot"); restoreErrorCode(err) != "restore_source_mismatch" {
		t.Fatalf("replaced PVC=%v", err)
	}
}

func TestRestoreTransportRejectsOldRuntimeAndMalformedProof(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"version":1,"integrity":"ok"}`))
			}))
			defer server.Close()
			_, err := NewBridge(server.URL, "test", time.Second).CheckWorkspaceRestore(context.Background(), "owner", strings.Repeat("a", 32))
			want := "restore_invalid_response"
			if status == http.StatusNotFound {
				want = "restore_upgrade_required"
			}
			if restoreErrorCode(err) != want {
				t.Fatalf("error=%v", err)
			}
		})
	}
}

func TestRestoreStatusIgnoresPreviousFailureWhileNewAttemptWaitsForPod(t *testing.T) {
	k, store, client, principal, name, _ := restoreRuntimeFixture(t)
	ctx := context.Background()
	lifecycle, _, err := store.PrepareRuntimeRestore(ctx, name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.AppsV1().StatefulSets("test").Create(ctx, &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test"}, Spec: appsv1.StatefulSetSpec{Replicas: intptr(0)}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	k.setWarmStatus(name, RuntimeStatus{State: "failed", Progress: 0})
	status, err := k.RuntimeStatus(ctx, principal)
	if err != nil || status.State != "storage_restoring" || status.AttemptID != lifecycle.RestoreAttemptID {
		t.Fatalf("old cache overrode durable attempt: %+v %v", status, err)
	}
}

func TestRestoreAllocationIdentitySurvivesRetryBeforePVCExists(t *testing.T) {
	k, store, _, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	first, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.FailVerifiedRuntimeRestore(ctx, name, first.lifecycle.RestoreAttemptID, holder, "restore_unavailable", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.PrepareRuntimeRestore(ctx, name, time.Now()); err != nil {
		t.Fatal(err)
	}
	next, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
	if err != nil {
		t.Fatal(err)
	}
	if first.lifecycle.RestoreAttemptID == next.lifecycle.RestoreAttemptID || next.evidence.AllocationAttempt != first.evidence.AllocationAttempt {
		t.Fatalf("attempt/allocation not separated: first=%+v next=%+v", first.lifecycle, next.lifecycle)
	}
}

func TestQueuedRestoreWorkerCannotReopenFailedAttempt(t *testing.T) {
	k, store, _, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	first, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.FailVerifiedRuntimeRestore(ctx, name, first.lifecycle.RestoreAttemptID, holder, "navigation_missing", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = k.prepareVerifiedRestore(WithRestoreAttempt(ctx, first.lifecycle.RestoreAttemptID), principal, name, holder, store); restoreErrorCode(err) != "restore_attempt_finished" {
		t.Fatalf("queued worker=%v", err)
	}
	current, _ := store.RuntimeStorage(ctx, name)
	if current.State != workspace.RuntimeStorageFailed || current.RestoreAttemptID != first.lifecycle.RestoreAttemptID {
		t.Fatal("queued worker restarted a terminal attempt")
	}
	if _, _, err = store.PrepareRuntimeRestore(ctx, name, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = k.prepareVerifiedRestore(WithRestoreAttempt(ctx, first.lifecycle.RestoreAttemptID), principal, name, holder, store); restoreErrorCode(err) != "restore_attempt_changed" {
		t.Fatalf("old admitted worker=%v", err)
	}
}

func TestColdRestoreTemplateBindsGateAndFreshAllocation(t *testing.T) {
	k, store, client, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	r, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = k.ConfigureModel(ctx, principal, ModelConfig{Provider: "deepseek", ModelID: "deepseek-flash", APIKey: "isolated-test-key"}); err != nil {
		t.Fatal(err)
	}
	if err = k.ensure(ctx, name, principal, "pi"); err != nil {
		t.Fatal(err)
	}
	set, err := client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if findEnv(t, set.Spec.Template.Spec.Containers[0].Env, "TUGANTRY_STORAGE_RESTORE_REQUIRED").Value != "1" {
		t.Fatal("new restoration lacks the pre-open gate")
	}
	claim := set.Spec.VolumeClaimTemplates[0]
	if claim.Labels[restoreAllocationLabel] != r.evidence.AllocationAttempt || claim.Spec.DataSource == nil || claim.Spec.DataSource.Name != r.point.SnapshotName {
		t.Fatal("claim template lost the bound allocation or recovery point")
	}
	if set.Spec.Replicas == nil || *set.Spec.Replicas != 0 {
		t.Fatal("template creation prematurely started a Pod")
	}
}

func TestRestoreStatusExposesOnlyReviewedFailureCategories(t *testing.T) {
	status := restoreStatus(workspace.RuntimeStorageLifecycle{ErrorCode: "private path or upstream response"}, "failed", 0)
	if status.ErrorCode != "restore_unavailable" || strings.Contains(status.Message, "private") {
		t.Fatalf("unsafe status: %+v", status)
	}
	if publicRestoreErrorCode("navigation_missing") != "navigation_missing" {
		t.Fatal("known error classification was lost")
	}
}

func TestPendingRestoreCanStopWithoutOpeningUnverifiedAuthorizationState(t *testing.T) {
	for _, activated := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "activated"}[activated], func(t *testing.T) {
			ctx := context.Background()
			principal := "restore-owner"
			name := runtimeName(principal)
			labels := map[string]string{ownerLabel: principal, appNameLabel: runtimeAppName}
			set := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "test", Labels: labels}, Spec: appsv1.StatefulSetSpec{Replicas: intptr(1), Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "pi-agent", Image: "runtime:new", Env: []corev1.EnvVar{{Name: "TUGANTRY_STORAGE_RESTORE_REQUIRED", Value: "1"}}}}}}}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name + "-0", Namespace: "test", Labels: labels}, Spec: set.Spec.Template.Spec, Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "pi-agent", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}}}
			client := fake.NewSimpleClientset(set, pod)
			installStatefulSetScaleReactors(t, client)
			k := newKubernetesWithClient(client, KubernetesConfig{Namespace: "test", PiImage: "runtime:new"})
			k.runtimeProbe = func(context.Context, string) (RuntimeEngineState, error) {
				return RuntimeEngineState{Engine: "pi", RestoreProtocolVersion: 1, RestoreRequired: true, RestoreActivated: activated}, nil
			}
			snapshots := 0
			k.dingTalkSnapshot = func(context.Context, string, string) (bridgeDingTalkAuthSettings, error) {
				snapshots++
				return bridgeDingTalkAuthSettings{}, errors.New("snapshot must complete before stopping an activated runtime")
			}
			err := k.stopIdleRuntime(ctx, name, principal, "restore-verification", nil)
			result, getErr := client.AppsV1().StatefulSets("test").Get(ctx, name, metav1.GetOptions{})
			if getErr != nil {
				t.Fatal(getErr)
			}
			if !activated && (err != nil || snapshots != 0 || *result.Spec.Replicas != 0) {
				t.Fatalf("pending stop: %v snapshots=%d replicas=%d", err, snapshots, *result.Spec.Replicas)
			}
			if activated && (err == nil || snapshots != 1 || *result.Spec.Replicas != 1) {
				t.Fatalf("activated stop bypassed auth persistence: %v snapshots=%d replicas=%d", err, snapshots, *result.Spec.Replicas)
			}
		})
	}
}

func TestStaleRestoreWarmDoesNotPublishNewFailure(t *testing.T) {
	k, store, _, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	first, _, err := store.PrepareRuntimeRestore(ctx, name, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.FailVerifiedRuntimeRestore(ctx, name, first.RestoreAttemptID, holder, "navigation_missing", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.PrepareRuntimeRestore(ctx, name, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = store.ReleaseControlLease(ctx, name+"/engine", holder); err != nil {
		t.Fatal(err)
	}
	err = k.Warm(WithRestoreAttempt(ctx, first.RestoreAttemptID), principal)
	if !errors.Is(err, workspace.ErrRestoreAttemptChanged) {
		t.Fatalf("stale warm=%v", err)
	}
	if status := k.getWarmStatus(name); status.State == "failed" {
		t.Fatalf("stale worker published failure: %+v", status)
	}
}

func TestRestoreUnknownActivationIsReadBackWithoutRepeatingWrite(t *testing.T) {
	k, store, client, principal, name, holder := restoreRuntimeFixture(t)
	ctx := context.Background()
	r, _, err := k.prepareVerifiedRestore(ctx, principal, name, holder, store)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = client.CoreV1().PersistentVolumeClaims("test").Create(ctx, restoredClaim(principal, name, r.lifecycle.RestoreAttemptID), metav1.CreateOptions{})
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			writes.Add(1)
			connection, _, hijackErr := w.(http.Hijacker).Hijack()
			if hijackErr != nil {
				t.Error(hijackErr)
				return
			}
			_ = connection.Close()
			return
		}
		_ = json.NewEncoder(w).Encode(workspace.RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Digest: strings.Repeat("a", 64), AttemptID: r.lifecycle.RestoreAttemptID, Activated: writes.Load() > 0})
	}))
	defer server.Close()
	if err = k.finishVerifiedRestore(ctx, principal, name, r, NewBridge(server.URL, "test", time.Second)); err != nil {
		t.Fatal(err)
	}
	if writes.Load() != 1 {
		t.Fatalf("activation repeated %d times", writes.Load())
	}
	life, _ := store.RuntimeStorage(ctx, name)
	if life.State != workspace.RuntimeStorageHot {
		t.Fatalf("state=%s", life.State)
	}
}

func TestRestoreTransportDoesNotFollowRedirects(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { redirected.Add(1); w.WriteHeader(200) }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	_, err := NewBridge(server.URL, "test-secret", time.Second).CheckWorkspaceRestore(context.Background(), "owner", strings.Repeat("a", 32))
	if err == nil || redirected.Load() != 0 {
		t.Fatalf("redirect accepted: error=%v requests=%d", err, redirected.Load())
	}
}
