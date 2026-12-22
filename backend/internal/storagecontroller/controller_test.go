package storagecontroller

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"tugantry/backend/internal/workspace"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDetachedRuntimeCreatesOneSnapshotPerLocalDay(t *testing.T) {
	ctx := context.Background()
	store, err := workspace.Open("file:storage-controller?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 8, 2, 3, 59, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	set, claim, pv := detachedObjects()
	kube := fake.NewSimpleClientset(set, claim, pv)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour, Now: func() time.Time { return now }}, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = controller.reconcileDetached(ctx, set); err != nil {
		t.Fatal(err)
	}
	items, err := dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").List(ctx, metav1.ListOptions{})
	if err != nil || len(items.Items) != 1 {
		t.Fatalf("snapshots=%d err=%v", len(items.Items), err)
	}
	object := items.Items[0].DeepCopy()
	if err = unstructured.SetNestedField(object.Object, true, "status", "readyToUse"); err != nil {
		t.Fatal(err)
	}
	if err = unstructured.SetNestedField(object.Object, "10Gi", "status", "restoreSize"); err != nil {
		t.Fatal(err)
	}
	if _, err = dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").Update(ctx, object, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = controller.reconcileDetached(ctx, set); err != nil {
		t.Fatal(err)
	}
	lifecycle, err := store.RuntimeStorage(ctx, set.Name)
	if err != nil || lifecycle.LastSnapshotCheck == "" {
		t.Fatalf("lifecycle=%+v err=%v", lifecycle, err)
	}
	items, _ = dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").List(ctx, metav1.ListOptions{})
	if len(items.Items) != 1 {
		t.Fatalf("duplicate snapshots=%d", len(items.Items))
	}
	now = now.Add(24 * time.Hour)
	if err = controller.reconcileDetached(ctx, set); err != nil {
		t.Fatal(err)
	}
	items, _ = dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").List(ctx, metav1.ListOptions{})
	if len(items.Items) != 2 {
		t.Fatalf("next-day snapshots=%d", len(items.Items))
	}
}

func TestMissingPVCFromNeverMaterializedRuntimeIsNotReportedAsLost(t *testing.T) {
	ctx := context.Background()
	store, err := workspace.Open("file:storage-controller-never-materialized?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	set, _, _ := detachedObjectsNamed("pi-never-materialized", "employee-new", "unused", "unused")
	kube := fake.NewSimpleClientset(set)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour}, store)
	if err != nil {
		t.Fatal(err)
	}

	outcome, err := controller.reconcileDetachedWithOutcome(ctx, set)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != "runtime_not_materialized" {
		t.Fatalf("outcome=%q, want runtime_not_materialized", outcome)
	}
}

func TestMissingPVCFromPreviouslyMountedRuntimeRemainsActionable(t *testing.T) {
	ctx := context.Background()
	store, err := workspace.Open("file:storage-controller-missing-pvc?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	set, _, _ := detachedObjectsNamed("pi-missing-pvc", "employee-existing", "unused", "unused")
	if err = store.MarkRuntimeMounted(ctx, set.Name, time.Now()); err != nil {
		t.Fatal(err)
	}
	kube := fake.NewSimpleClientset(set)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour}, store)
	if err != nil {
		t.Fatal(err)
	}

	outcome, err := controller.reconcileDetachedWithOutcome(ctx, set)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != "pvc_missing" {
		t.Fatalf("outcome=%q, want pvc_missing", outcome)
	}
}

func TestArchivePatchesOnlyCandidatePVAndWaitsForDeletion(t *testing.T) {
	ctx := context.Background()
	store, err := workspace.Open("file:storage-controller-archive?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 8, 10, 3, 59, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	set, claim, pv := detachedObjects()
	lifecycle, err := store.ObserveRuntimeDetached(ctx, set.Name, "pi", string(claim.UID), pv.Name, "volcengine-ebs-retain", 10<<30, now.Add(-8*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	snapshotID := snapshotName(set.Name, string(claim.UID), lifecycle.MountGeneration, now)
	snapshot := workspace.RuntimeVolumeSnapshot{ID: snapshotID, RuntimeName: set.Name, MountGeneration: lifecycle.MountGeneration, Kind: "generation", SnapshotName: snapshotID, SourcePVCUID: string(claim.UID), ReadyAt: now.Format(time.RFC3339Nano), RestoreSize: 10 << 30, State: "ready"}
	if err = store.UpsertRuntimeSnapshot(ctx, snapshot, now.Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	kube := fake.NewSimpleClientset(set, claim, pv)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"}, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot", "metadata": map[string]any{"name": snapshotID, "namespace": "tugantry"}, "spec": map[string]any{"source": map[string]any{"persistentVolumeClaimName": claim.Name}}, "status": map[string]any{"readyToUse": true, "restoreSize": "10Gi"}}})
	controller, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour, DeleteEnabled: true, Now: func() time.Time { return now }}, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = controller.reconcileDetached(ctx, set); err != nil {
		t.Fatal(err)
	}
	updatedPV, err := kube.CoreV1().PersistentVolumes().Get(ctx, pv.Name, metav1.GetOptions{})
	if err != nil || updatedPV.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
		t.Fatalf("pv=%+v err=%v", updatedPV, err)
	}
	state, err := store.RuntimeStorage(ctx, set.Name)
	if err != nil || state.State != workspace.RuntimeStorageArchiving {
		t.Fatalf("state=%+v err=%v", state, err)
	}
	if err = kube.CoreV1().PersistentVolumes().Delete(ctx, pv.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err = controller.resumeArchives(ctx); err != nil {
		t.Fatal(err)
	}
	state, err = store.RuntimeStorage(ctx, set.Name)
	if err != nil || state.State != workspace.RuntimeStorageCold {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}

func TestSnapshotRetentionPromotesExistingWeeklyPointsWithoutDuplicates(t *testing.T) {
	ctx := context.Background()
	store, err := workspace.Open("file:storage-controller-retention?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 8, 23, 3, 30, 0, 0, time.UTC)
	objects := make([]kruntime.Object, 0, 12)
	ages := []int{0, 1, 2, 3, 4, 5, 6, 8, 15, 22, 29, 36}
	for index, age := range ages {
		id := fmt.Sprintf("snap-%02d", index)
		created := now.Add(-time.Duration(age) * 24 * time.Hour)
		snapshot := workspace.RuntimeVolumeSnapshot{ID: id, RuntimeName: "pi-retention", MountGeneration: int64(index + 1), Kind: "generation", SnapshotName: id, SourcePVCUID: fmt.Sprintf("pvc-%02d", index), ReadyAt: created.Format(time.RFC3339Nano), RestoreSize: 10 << 30, State: "ready"}
		if err = store.UpsertRuntimeSnapshot(ctx, snapshot, created); err != nil {
			t.Fatal(err)
		}
		objects = append(objects, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot", "metadata": map[string]any{"name": id, "namespace": "tugantry"}}})
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"}, objects...)
	controller, err := New(fake.NewSimpleClientset(), dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour, Now: func() time.Time { return now }}, store)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.MarkRuntimeMounted(ctx, "pi-retention", now); err != nil {
		t.Fatal(err)
	}
	if err = controller.cleanupSnapshots(ctx, "pi-retention"); err != nil {
		t.Fatal(err)
	}
	remaining, err := store.ReadyRuntimeSnapshots(ctx, "pi-retention")
	if err != nil || len(remaining) != 11 {
		t.Fatalf("remaining=%d err=%v", len(remaining), err)
	}
	items, err := dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").List(ctx, metav1.ListOptions{})
	if err != nil || len(items.Items) != 11 {
		t.Fatalf("snapshot objects=%d err=%v", len(items.Items), err)
	}
}

func TestReconcileOnlyObservesAllowlistedRuntime(t *testing.T) {
	ctx := context.Background()
	store, err := workspace.Open("file:storage-controller-allowlist?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 8, 23, 3, 59, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	allowedSet, allowedClaim, allowedPV := detachedObjectsNamed("pi-allowed", "employee-a", "pvc-allowed", "pv-allowed")
	blockedSet, blockedClaim, blockedPV := detachedObjectsNamed("pi-blocked", "employee-b", "pvc-blocked", "pv-blocked")
	kube := fake.NewSimpleClientset(allowedSet, allowedClaim, allowedPV, blockedSet, blockedClaim, blockedPV)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"pi-allowed"}, ColdAfter: 7 * 24 * time.Hour, Now: func() time.Time { return now }}, store)
	if err != nil {
		t.Fatal(err)
	}
	controller.reconcile(ctx)
	items, err := dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").List(ctx, metav1.ListOptions{})
	if err != nil || len(items.Items) != 1 {
		t.Fatalf("snapshots=%d err=%v", len(items.Items), err)
	}
	if _, err = store.RuntimeStorage(ctx, "pi-allowed"); err != nil {
		t.Fatalf("allowlisted runtime was not observed: %v", err)
	}
	if _, err = store.RuntimeStorage(ctx, "pi-blocked"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("blocked runtime entered lifecycle storage: %v", err)
	}
}

func TestRuntimeAllowlistFailsClosed(t *testing.T) {
	store, err := workspace.Open("file:storage-controller-empty-allowlist?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	base := Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", ColdAfter: 7 * 24 * time.Hour}
	if _, err = New(fake.NewSimpleClientset(), dyn, base, store); err == nil {
		t.Fatal("empty runtime allowlist was accepted")
	}
	base.RuntimeAllowlist = []string{"*", "pi-test"}
	if _, err = New(fake.NewSimpleClientset(), dyn, base, store); err == nil {
		t.Fatal("wildcard mixed with a runtime name was accepted")
	}
}

func TestSnapshotSpreadReservesWindowTailForCompletion(t *testing.T) {
	store, err := workspace.Open("file:storage-controller-spread?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(fake.NewSimpleClientset(), dyn, Config{
		Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00",
		SnapshotSpread: 50 * time.Minute, RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour,
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	// This Runtime hashed to minute 59 with the previous full-window spread.
	// It must now be due before the ten-minute completion reserve begins.
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	if !controller.snapshotDue(time.Date(2026, 8, 24, 3, 50, 0, 0, zone), "pi-18101326612fa937b6a4") {
		t.Fatal("snapshot was not due before the completion reserve")
	}
	if controller.snapshotDue(time.Date(2026, 8, 24, 4, 0, 0, 0, zone), "pi-18101326612fa937b6a4") {
		t.Fatal("snapshot remained due after the window")
	}
}

func TestSnapshotSpreadMustLeaveCompletionReserve(t *testing.T) {
	store, err := workspace.Open("file:storage-controller-invalid-spread?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	base := Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour}
	base.SnapshotSpread = time.Hour
	if _, err = New(fake.NewSimpleClientset(), dyn, base, store); err == nil {
		t.Fatal("full-window snapshot spread was accepted")
	}
	base.SnapshotSpread = 30*time.Minute + time.Second
	if _, err = New(fake.NewSimpleClientset(), dyn, base, store); err == nil {
		t.Fatal("sub-minute snapshot spread was accepted")
	}
}

func TestSnapshotPhaseSwitchesToExplicitBackfillAtReserve(t *testing.T) {
	store, err := workspace.Open("file:storage-controller-phase?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(fake.NewSimpleClientset(), dyn, Config{
		Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00",
		SnapshotSpread: 50 * time.Minute, RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour,
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	if phase := controller.snapshotPhase(time.Date(2026, 8, 25, 3, 49, 59, 0, zone)); phase != snapshotPhaseSpread {
		t.Fatalf("phase before reserve=%s", phase)
	}
	if phase := controller.snapshotPhase(time.Date(2026, 8, 25, 3, 50, 0, 0, zone)); phase != snapshotPhaseBackfill {
		t.Fatalf("phase at reserve=%s", phase)
	}
	if phase := controller.snapshotPhase(time.Date(2026, 8, 25, 4, 0, 0, 0, zone)); phase != snapshotPhaseOutside {
		t.Fatalf("phase after window=%s", phase)
	}
}

func TestBackfillPrioritizesPVCsMissingTodaysSnapshot(t *testing.T) {
	store, err := workspace.Open("file:storage-controller-backfill?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(fake.NewSimpleClientset(), dyn, Config{
		Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00",
		SnapshotSpread: 50 * time.Minute, RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour,
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	covered, _, _ := detachedObjectsNamed("pi-covered", "employee-a", "pvc-covered", "pv-covered")
	missingA, _, _ := detachedObjectsNamed("pi-missing-a", "employee-b", "pvc-missing-a", "pv-missing-a")
	missingB, _, _ := detachedObjectsNamed("pi-missing-b", "employee-c", "pvc-missing-b", "pv-missing-b")
	ordered, gaps := controller.prioritizeBackfillCandidates(
		[]*appsv1.StatefulSet{covered, missingA, missingB},
		map[string]struct{}{"workspace-pi-covered-0": {}},
		map[string]struct{}{"workspace-pi-covered-0": {}, "workspace-pi-missing-a-0": {}, "workspace-pi-missing-b-0": {}},
	)
	if gaps != 2 {
		t.Fatalf("gap count=%d", gaps)
	}
	if ordered[2].Name != covered.Name {
		t.Fatalf("covered runtime was not placed after gaps: %v", []string{ordered[0].Name, ordered[1].Name, ordered[2].Name})
	}
}

func TestSpreadOnlySchedulesCandidatesWhoseHashMinuteIsDue(t *testing.T) {
	store, err := workspace.Open("file:storage-controller-due-candidates?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	controller, err := New(fake.NewSimpleClientset(), dyn, Config{
		Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00",
		SnapshotSpread: 50 * time.Minute, RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour,
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	early, _, _ := detachedObjectsNamed("pi-6c93b2a81b0a0277d6bf", "employee-a", "pvc-early", "pv-early") // offset 9
	late, _, _ := detachedObjectsNamed("pi-fc08a1922387c67b13b5", "employee-b", "pvc-late", "pv-late")    // offset 26
	now := time.Date(2026, 8, 25, 3, 10, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	due := controller.dueSnapshotCandidates(now, []*appsv1.StatefulSet{late, early})
	if len(due) != 1 || due[0].Name != early.Name {
		t.Fatalf("due candidates=%v", due)
	}
}

type concurrencyTrackingStore struct {
	*workspace.Store
	mu      sync.Mutex
	active  int
	maximum int
}

func (s *concurrencyTrackingStore) AcquireControlLease(ctx context.Context, name string, ttl time.Duration) (string, error) {
	s.mu.Lock()
	s.active++
	if s.active > s.maximum {
		s.maximum = s.active
	}
	s.mu.Unlock()
	time.Sleep(25 * time.Millisecond)
	s.mu.Lock()
	s.active--
	s.mu.Unlock()
	return s.Store.AcquireControlLease(ctx, name, ttl)
}

func TestReconcileUsesConfiguredBoundedConcurrency(t *testing.T) {
	base, err := workspace.Open("file:storage-controller-concurrency?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	store := &concurrencyTrackingStore{Store: base}
	objects := make([]kruntime.Object, 0, 18)
	for index := range 6 {
		set, claim, pv := detachedObjectsNamed(fmt.Sprintf("pi-worker-%d", index), fmt.Sprintf("employee-%d", index), fmt.Sprintf("pvc-%d", index), fmt.Sprintf("pv-%d", index))
		objects = append(objects, set, claim, pv)
	}
	kube := fake.NewSimpleClientset(objects...)
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	now := time.Date(2026, 8, 25, 3, 59, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))
	controller, err := New(kube, dyn, Config{
		Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00",
		SnapshotSpread: 50 * time.Minute, RuntimeAllowlist: []string{"*"}, MaxConcurrency: 2,
		ColdAfter: 7 * 24 * time.Hour, Now: func() time.Time { return now },
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	controller.reconcile(context.Background())
	if store.maximum != 2 {
		t.Fatalf("maximum concurrency=%d, want 2", store.maximum)
	}
}

func TestSnapshotConcurrencyMustBeBounded(t *testing.T) {
	store, err := workspace.Open("file:storage-controller-invalid-concurrency?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"})
	base := Config{Namespace: "tugantry", SnapshotClass: "tugantry-ebs-snapshots", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour}
	base.MaxConcurrency = 33
	if _, err = New(fake.NewSimpleClientset(), dyn, base, store); err == nil {
		t.Fatal("concurrency above safety bound was accepted")
	}
}

func detachedObjects() (*appsv1.StatefulSet, *corev1.PersistentVolumeClaim, *corev1.PersistentVolume) {
	return detachedObjectsNamed("pi-test", "employee-a", "pvc-uid", "pv-test")
}

func TestArchiveSupportsTencentCBSAndRejectsUnapprovedCSIDriver(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 8, 10, 3, 59, 0, 0, time.FixedZone("Asia/Shanghai", 8*60*60))

	t.Run("tencent cbs csi succeeds", func(t *testing.T) {
		store, err := workspace.Open("file:storage-controller-tke-cbs?mode=memory&cache=shared")
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		set, claim, pv := detachedObjectsNamed("pi-tke", "employee-tke", "pvc-uid-tke", "pv-tke")
		class := "tugantry-cbs-retain"
		claim.Spec.StorageClassName = &class
		pv.Spec.CSI.Driver = "com.tencent.cloud.csi.cbs"
		lifecycle, err := store.ObserveRuntimeDetached(ctx, set.Name, "pi", string(claim.UID), pv.Name, class, 10<<30, now.Add(-8*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		snapshotID := snapshotName(set.Name, string(claim.UID), lifecycle.MountGeneration, now)
		if err = store.UpsertRuntimeSnapshot(ctx, workspace.RuntimeVolumeSnapshot{ID: snapshotID, RuntimeName: set.Name, MountGeneration: lifecycle.MountGeneration, Kind: "generation", SnapshotName: snapshotID, SourcePVCUID: string(claim.UID), ReadyAt: now.Format(time.RFC3339Nano), RestoreSize: 10 << 30, State: "ready"}, now.Add(-7*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		kube := fake.NewSimpleClientset(set, claim, pv)
		dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"}, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot", "metadata": map[string]any{"name": snapshotID, "namespace": "tugantry"}, "spec": map[string]any{"source": map[string]any{"persistentVolumeClaimName": claim.Name}}, "status": map[string]any{"readyToUse": true, "restoreSize": "10Gi"}}})
		controller, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-cbs-snapshot", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour, DeleteEnabled: true, Now: func() time.Time { return now }}, store)
		if err != nil {
			t.Fatal(err)
		}
		if err = controller.reconcileDetached(ctx, set); err != nil {
			t.Fatal(err)
		}
		updatedPV, err := kube.CoreV1().PersistentVolumes().Get(ctx, pv.Name, metav1.GetOptions{})
		if err != nil || updatedPV.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
			t.Fatalf("pv=%+v err=%v", updatedPV, err)
		}
	})

	t.Run("unapproved csi fails closed", func(t *testing.T) {
		store, err := workspace.Open("file:storage-controller-bad-csi?mode=memory&cache=shared")
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		set, claim, pv := detachedObjectsNamed("pi-bad-csi", "employee-bad", "pvc-uid-bad", "pv-bad")
		pv.Spec.CSI.Driver = "evil.csi.example.com"
		lifecycle, err := store.ObserveRuntimeDetached(ctx, set.Name, "pi", string(claim.UID), pv.Name, "custom-retain", 10<<30, now.Add(-8*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		snapshotID := snapshotName(set.Name, string(claim.UID), lifecycle.MountGeneration, now)
		if err = store.UpsertRuntimeSnapshot(ctx, workspace.RuntimeVolumeSnapshot{ID: snapshotID, RuntimeName: set.Name, MountGeneration: lifecycle.MountGeneration, Kind: "generation", SnapshotName: snapshotID, SourcePVCUID: string(claim.UID), ReadyAt: now.Format(time.RFC3339Nano), RestoreSize: 10 << 30, State: "ready"}, now.Add(-7*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		kube := fake.NewSimpleClientset(set, claim, pv)
		dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"}, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot", "metadata": map[string]any{"name": snapshotID, "namespace": "tugantry"}, "spec": map[string]any{"source": map[string]any{"persistentVolumeClaimName": claim.Name}}, "status": map[string]any{"readyToUse": true, "restoreSize": "10Gi"}}})
		controller, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "tugantry-cbs-snapshot", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: []string{"*"}, ColdAfter: 7 * 24 * time.Hour, DeleteEnabled: true, Now: func() time.Time { return now }}, store)
		if err != nil {
			t.Fatal(err)
		}
		if err = controller.reconcileDetached(ctx, set); err == nil {
			t.Fatal("expected unapproved CSI driver to fail closed")
		}
	})
}

func detachedObjectsNamed(runtimeName, owner, pvcUID, pvName string) (*appsv1.StatefulSet, *corev1.PersistentVolumeClaim, *corev1.PersistentVolume) {
	zero := int32(0)
	labels := map[string]string{"app.kubernetes.io/name": "pi-runtime", "app.kubernetes.io/managed-by": "tugantry", ownerLabel: owner}
	set := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: runtimeName, Namespace: "tugantry", Labels: labels, Annotations: map[string]string{"tugantry.io/runtime-engine": "pi"}}, Spec: appsv1.StatefulSetSpec{Replicas: &zero}}
	class := "volcengine-ebs-retain"
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "workspace-" + runtimeName + "-0", Namespace: "tugantry", UID: types.UID(pvcUID), Labels: labels}, Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class, VolumeName: pvName, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}}}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound}}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: pvName}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain, ClaimRef: &corev1.ObjectReference{Namespace: "tugantry", Name: claim.Name, UID: claim.UID}, PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "ebs.csi.volcengine.com", VolumeHandle: "vol-test"}}}}
	return set, claim, pv
}
