package storagecontroller

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"tugantry/backend/internal/workspace"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

const (
	ownerLabel      = "tugantry.io/resource-owner"
	managedSelector = "app.kubernetes.io/managed-by=tugantry,app.kubernetes.io/name=pi-runtime"
)

var volumeSnapshotGVR = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}

type Store interface {
	RuntimeStorage(context.Context, string) (workspace.RuntimeStorageLifecycle, error)
	ObserveRuntimeDetached(context.Context, string, string, string, string, string, int64, time.Time) (workspace.RuntimeStorageLifecycle, error)
	LatestReadyRuntimeSnapshot(context.Context, string, int64) (workspace.RuntimeVolumeSnapshot, error)
	ReadyRuntimeSnapshots(context.Context, string) ([]workspace.RuntimeVolumeSnapshot, error)
	RuntimeSnapshotOwners(context.Context, string, int) ([]string, error)
	MarkRuntimeSnapshotDeleted(context.Context, string, time.Time) error
	UpsertRuntimeSnapshot(context.Context, workspace.RuntimeVolumeSnapshot, time.Time) error
	MarkRuntimeSnapshotChecked(context.Context, string, time.Time) error
	BeginRuntimeArchive(context.Context, string, string, string, time.Time) error
	CompleteRuntimeArchive(context.Context, string, time.Time) error
	RuntimeStoragesByState(context.Context, string) ([]workspace.RuntimeStorageLifecycle, error)
	RuntimeHasActivity(context.Context, string) (bool, error)
	AcquireControlLease(context.Context, string, time.Duration) (string, error)
	ReleaseControlLease(context.Context, string, string) error
}

type Config struct {
	Namespace         string
	SnapshotClass     string
	SnapshotWindow    string
	SnapshotSpread    time.Duration
	RuntimeAllowlist  []string
	AllowedCSIDrivers []string
	ScanInterval      time.Duration
	MaxConcurrency    int
	ColdAfter         time.Duration
	DeleteEnabled     bool
	Now               func() time.Time
}

type snapshotPhase string

const (
	snapshotPhaseOutside  snapshotPhase = "outside_window"
	snapshotPhaseSpread   snapshotPhase = "spread"
	snapshotPhaseBackfill snapshotPhase = "backfill"
)

type snapshotInventory struct {
	names   map[string]struct{}
	sources map[string]struct{}
	total   int
	ready   int
	valid   bool
}

type reconcileResult struct {
	outcome string
	err     error
}

type Controller struct {
	kube              kubernetes.Interface
	dynamic           dynamic.Interface
	store             Store
	cfg               Config
	windowStart       int
	windowEnd         int
	spreadMins        int
	allowAll          bool
	allowed           map[string]struct{}
	allowedCSIDrivers map[string]struct{}
	cleanupCursor     string
}

func NewInCluster(cfg Config, store Store) (*Controller, error) {
	restConfig, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("load in-cluster config: %w", err)
	}
	kube, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return nil, err
	}
	return New(kube, dyn, cfg, store)
}

func New(kube kubernetes.Interface, dyn dynamic.Interface, cfg Config, store Store) (*Controller, error) {
	if kube == nil || dyn == nil || store == nil || strings.TrimSpace(cfg.Namespace) == "" || strings.TrimSpace(cfg.SnapshotClass) == "" {
		return nil, errors.New("invalid storage controller configuration")
	}
	start, end, err := parseWindow(cfg.SnapshotWindow)
	if err != nil {
		return nil, err
	}
	if cfg.ScanInterval <= 0 {
		cfg.ScanInterval = time.Minute
	}
	if cfg.MaxConcurrency == 0 {
		cfg.MaxConcurrency = 8
	}
	if cfg.MaxConcurrency < 1 || cfg.MaxConcurrency > 32 {
		return nil, errors.New("runtime storage max concurrency must be between 1 and 32")
	}
	if cfg.SnapshotSpread <= 0 {
		cfg.SnapshotSpread = 50 * time.Minute
	}
	if cfg.SnapshotSpread%time.Minute != 0 {
		return nil, errors.New("snapshot spread must use whole minutes")
	}
	spreadMins := int(cfg.SnapshotSpread / time.Minute)
	if spreadMins < 1 || spreadMins >= end-start {
		return nil, errors.New("snapshot spread must be shorter than the snapshot window")
	}
	if cfg.ColdAfter < 24*time.Hour {
		return nil, errors.New("runtime cold-after must be at least 24 hours")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	allowed := make(map[string]struct{}, len(cfg.RuntimeAllowlist))
	allowAll := false
	for _, value := range cfg.RuntimeAllowlist {
		name := strings.TrimSpace(value)
		if name == "" {
			continue
		}
		if name == "*" {
			allowAll = true
			continue
		}
		allowed[name] = struct{}{}
	}
	if allowAll && len(allowed) != 0 {
		return nil, errors.New("runtime storage allowlist cannot combine * with runtime names")
	}
	if !allowAll && len(allowed) == 0 {
		return nil, errors.New("runtime storage allowlist is required")
	}
	csiDrivers := cfg.AllowedCSIDrivers
	if len(csiDrivers) == 0 {
		csiDrivers = []string{
			"ebs.csi.volcengine.com",
			"com.tencent.cloud.csi.cbs",
			"diskplugin.csi.alibabacloud.com",
			"ebs.csi.amazonaws.com",
		}
	}
	allowedCSIDrivers := make(map[string]struct{}, len(csiDrivers))
	for _, value := range csiDrivers {
		driver := strings.TrimSpace(value)
		if driver == "" {
			continue
		}
		if driver == "*" {
			return nil, errors.New("runtime storage CSI driver allowlist cannot use wildcard *")
		}
		allowedCSIDrivers[driver] = struct{}{}
	}
	if len(allowedCSIDrivers) == 0 {
		return nil, errors.New("runtime storage CSI driver allowlist is empty")
	}
	return &Controller{kube: kube, dynamic: dyn, store: store, cfg: cfg, windowStart: start, windowEnd: end, spreadMins: spreadMins, allowAll: allowAll, allowed: allowed, allowedCSIDrivers: allowedCSIDrivers}, nil
}

func (c *Controller) csiDriverAllowed(csi *corev1.CSIPersistentVolumeSource) bool {
	if csi == nil {
		return false
	}
	_, ok := c.allowedCSIDrivers[strings.TrimSpace(csi.Driver)]
	return ok
}

func (c *Controller) runtimeAllowed(name string) bool {
	if c.allowAll {
		return true
	}
	_, ok := c.allowed[name]
	return ok
}

func parseWindow(value string) (int, int, error) {
	parts := strings.Split(value, "-")
	if len(parts) != 2 {
		return 0, 0, errors.New("snapshot window must use HH:MM-HH:MM")
	}
	parse := func(v string) (int, error) {
		parsed, err := time.Parse("15:04", strings.TrimSpace(v))
		if err != nil {
			return 0, err
		}
		return parsed.Hour()*60 + parsed.Minute(), nil
	}
	start, err := parse(parts[0])
	if err != nil {
		return 0, 0, err
	}
	end, err := parse(parts[1])
	if err != nil || end <= start {
		return 0, 0, errors.New("snapshot window must not cross midnight")
	}
	return start, end, nil
}

func (c *Controller) Run(ctx context.Context) {
	c.reconcile(ctx)
	ticker := time.NewTicker(c.cfg.ScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.reconcile(ctx)
		}
	}
}

func (c *Controller) reconcile(ctx context.Context) {
	// Independent of StatefulSets, PVCs, the snapshot window and scan failures.
	defer c.cleanupSnapshotPage(ctx)
	started := c.cfg.Now()
	phase := c.snapshotPhase(started)
	outcomes := make(map[string]int)
	failed := 0
	if err := c.resumeArchives(ctx); err != nil {
		slog.Error("resume runtime storage archives", "error", err)
		failed++
	}
	sets, err := c.kube.AppsV1().StatefulSets(c.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: managedSelector})
	if err != nil {
		slog.Error("list detached runtimes", "error", err)
		c.logReconcileSummary(started, phase, 0, 0, 0, 0, failed+1, outcomes, snapshotInventory{}, snapshotInventory{})
		return
	}
	candidates := make([]*appsv1.StatefulSet, 0, len(sets.Items))
	for i := range sets.Items {
		set := &sets.Items[i]
		if !c.runtimeAllowed(set.Name) {
			continue
		}
		if set.Spec.Replicas != nil && *set.Spec.Replicas != 0 {
			continue
		}
		candidates = append(candidates, set)
	}

	before := snapshotInventory{}
	var inventoryErr error
	if phase != snapshotPhaseOutside {
		before, inventoryErr = c.snapshotInventory(ctx, started)
		if inventoryErr != nil {
			slog.Warn("read runtime snapshot inventory", "error", inventoryErr)
			failed++
		}
	}
	gapCount := 0
	if phase == snapshotPhaseBackfill && inventoryErr == nil {
		pvcNames, pvcErr := c.runtimePVCNames(ctx)
		if pvcErr != nil {
			slog.Warn("read runtime PVC inventory for backfill", "error", pvcErr)
			failed++
			c.sortSnapshotCandidates(candidates)
		} else {
			candidates, gapCount = c.prioritizeBackfillCandidates(candidates, before.sources, pvcNames)
		}
	} else if phase == snapshotPhaseSpread {
		candidates = c.dueSnapshotCandidates(started, candidates)
		c.sortSnapshotCandidates(candidates)
	} else {
		c.sortSnapshotCandidates(candidates)
	}

	results := c.reconcileCandidates(ctx, candidates)
	for _, result := range results {
		if result.err != nil {
			failed++
			slog.Warn("reconcile detached runtime storage", "outcome", result.outcome, "error", result.err)
			continue
		}
		outcomes[result.outcome]++
	}
	after := snapshotInventory{}
	if phase != snapshotPhaseOutside {
		afterInventory, afterErr := c.snapshotInventory(ctx, c.cfg.Now())
		if afterErr != nil {
			slog.Warn("read runtime snapshot inventory after reconcile", "error", afterErr)
			failed++
		} else {
			after = afterInventory
		}
	}
	c.logReconcileSummary(started, phase, len(sets.Items), len(candidates), len(results), gapCount, failed, outcomes, before, after)
}

func (c *Controller) reconcileCandidates(ctx context.Context, candidates []*appsv1.StatefulSet) []reconcileResult {
	if len(candidates) == 0 {
		return nil
	}
	workers := c.cfg.MaxConcurrency
	if workers > len(candidates) {
		workers = len(candidates)
	}
	jobs := make(chan *appsv1.StatefulSet)
	results := make(chan reconcileResult, len(candidates))
	var group sync.WaitGroup
	group.Add(workers)
	for range workers {
		go func() {
			defer group.Done()
			for set := range jobs {
				reconcileCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
				outcome, err := c.reconcileDetachedWithOutcome(reconcileCtx, set)
				cancel()
				results <- reconcileResult{outcome: outcome, err: err}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, set := range candidates {
			select {
			case jobs <- set:
			case <-ctx.Done():
				return
			}
		}
	}()
	group.Wait()
	close(results)
	collected := make([]reconcileResult, 0, len(candidates))
	for result := range results {
		collected = append(collected, result)
	}
	return collected
}

func (c *Controller) reconcileDetached(ctx context.Context, set *appsv1.StatefulSet) error {
	_, err := c.reconcileDetachedWithOutcome(ctx, set)
	return err
}

func (c *Controller) reconcileDetachedWithOutcome(ctx context.Context, set *appsv1.StatefulSet) (string, error) {
	owner := set.Labels[ownerLabel]
	if owner == "" {
		return "invalid", errors.New("runtime owner label is missing")
	}
	pods, err := c.kube.CoreV1().Pods(c.cfg.Namespace).List(ctx, metav1.ListOptions{LabelSelector: ownerLabel + "=" + owner + ",app.kubernetes.io/name=pi-runtime"})
	if err != nil {
		return "pod_check_failed", err
	}
	if len(pods.Items) != 0 {
		return "pod_present", nil
	}
	claimName := "workspace-" + set.Name + "-0"
	claim, err := c.kube.CoreV1().PersistentVolumeClaims(c.cfg.Namespace).Get(ctx, claimName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if _, lifecycleErr := c.store.RuntimeStorage(ctx, set.Name); errors.Is(lifecycleErr, sql.ErrNoRows) {
			return "runtime_not_materialized", nil
		} else if lifecycleErr != nil {
			return "lifecycle_check_failed", lifecycleErr
		}
		return "pvc_missing", nil
	}
	if err != nil {
		return "pvc_check_failed", err
	}
	if claim.Status.Phase != corev1.ClaimBound || claim.Spec.VolumeName == "" {
		return "pvc_unbound", nil
	}
	attached, err := c.volumeAttached(ctx, claim.Spec.VolumeName)
	if err != nil {
		return "attachment_check_failed", err
	}
	if attached {
		return "volume_attached", nil
	}
	size := claim.Spec.Resources.Requests.Storage().Value()
	storageClass := ""
	if claim.Spec.StorageClassName != nil {
		storageClass = *claim.Spec.StorageClassName
	}
	engine := set.Annotations["tugantry.io/runtime-engine"]
	if engine == "" {
		engine = "pi"
	}
	lifecycle, err := c.store.ObserveRuntimeDetached(ctx, set.Name, engine, string(claim.UID), claim.Spec.VolumeName, storageClass, size, c.cfg.Now())
	if err != nil {
		return "observe_failed", err
	}
	if lifecycle.State != workspace.RuntimeStorageDetached {
		return "lifecycle_not_detached", nil
	}

	leaseCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	lockName := set.Name + "/engine"
	holder, err := c.store.AcquireControlLease(leaseCtx, lockName, 2*time.Minute)
	if err != nil {
		return "control_lease_busy", nil
	}
	defer c.store.ReleaseControlLease(context.WithoutCancel(ctx), lockName, holder)
	active, err := c.store.RuntimeHasActivity(ctx, set.Name)
	if err != nil {
		return "activity_check_failed", err
	}
	if active {
		return "runtime_active", nil
	}
	if attached, err = c.volumeAttached(ctx, claim.Spec.VolumeName); err != nil {
		return "attachment_recheck_failed", err
	} else if attached {
		return "volume_attached", nil
	}

	snapshot, err := c.reconcileGenerationSnapshot(ctx, lifecycle, claim)
	if err != nil {
		return "snapshot_failed", err
	}
	if snapshot.ID == "" {
		return "snapshot_not_due", nil
	}
	if snapshot.State != "ready" {
		return "snapshot_pending", nil
	}
	if err = c.store.MarkRuntimeSnapshotChecked(ctx, set.Name, c.cfg.Now()); err != nil {
		return "snapshot_record_failed", err
	}
	detachedAt, err := time.Parse(time.RFC3339Nano, lifecycle.DetachedAt)
	if err != nil || c.cfg.Now().Sub(detachedAt) < c.cfg.ColdAfter || !c.cfg.DeleteEnabled {
		return "snapshot_ready", err
	}
	if snapshot.SourcePVCUID != string(claim.UID) || snapshot.MountGeneration != lifecycle.MountGeneration {
		return "archive_blocked", errors.New("snapshot does not cover current detached generation")
	}
	active, err = c.store.RuntimeHasActivity(ctx, set.Name)
	if err != nil {
		return "activity_recheck_failed", err
	}
	if active {
		return "runtime_active", nil
	}
	if err = c.store.BeginRuntimeArchive(ctx, set.Name, snapshot.ID, string(claim.UID), c.cfg.Now()); err != nil {
		return "archive_begin_failed", err
	}
	if err = c.continueArchive(ctx, lifecycle); err != nil {
		return "archive_failed", err
	}
	return "archive_started", nil
}

// cleanupSnapshots keeps every recovery point from the last seven days and one
// existing recovery point for each of the preceding four ISO weeks. It never
// deletes a pinned archive and never creates a second "weekly" snapshot.
func (c *Controller) cleanupSnapshots(ctx context.Context, runtimeName string) error {
	lifecycle, err := c.store.RuntimeStorage(ctx, runtimeName)
	if err != nil {
		return err // Unknown lifecycle must never authorize deletion.
	}
	snapshots, err := c.store.ReadyRuntimeSnapshots(ctx, runtimeName)
	if err != nil {
		return err
	}
	now := c.cfg.Now().UTC()
	weekly := map[string]bool{}
	for _, snapshot := range snapshots {
		if snapshot.Pinned || snapshot.ID == lifecycle.ArchiveSnapshotID {
			continue
		}
		created, parseErr := time.Parse(time.RFC3339Nano, snapshot.CreatedAt)
		if parseErr != nil {
			return parseErr
		}
		keep := now.Sub(created) <= 7*24*time.Hour
		if !keep {
			year, week := created.ISOWeek()
			key := fmt.Sprintf("%04d-%02d", year, week)
			if !weekly[key] && len(weekly) < 4 {
				weekly[key], keep = true, true
			}
		}
		if keep {
			continue
		}
		err = c.dynamic.Resource(volumeSnapshotGVR).Namespace(c.cfg.Namespace).Delete(ctx, snapshot.SnapshotName, metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		if err = c.store.MarkRuntimeSnapshotDeleted(ctx, snapshot.ID, c.cfg.Now()); err != nil {
			return err
		}
	}
	return nil
}

func (c *Controller) reconcileGenerationSnapshot(ctx context.Context, lifecycle workspace.RuntimeStorageLifecycle, claim *corev1.PersistentVolumeClaim) (workspace.RuntimeVolumeSnapshot, error) {
	name := snapshotName(lifecycle.RuntimeName, string(claim.UID), lifecycle.MountGeneration, c.cfg.Now())
	ready, err := c.store.LatestReadyRuntimeSnapshot(ctx, lifecycle.RuntimeName, lifecycle.MountGeneration)
	if err == nil && ready.SnapshotName == name {
		object, getErr := c.dynamic.Resource(volumeSnapshotGVR).Namespace(c.cfg.Namespace).Get(ctx, ready.SnapshotName, metav1.GetOptions{})
		if getErr == nil {
			readyToUse, _, _ := unstructured.NestedBool(object.Object, "status", "readyToUse")
			sourceClaim, _, _ := unstructured.NestedString(object.Object, "spec", "source", "persistentVolumeClaimName")
			if readyToUse && sourceClaim == claim.Name {
				return ready, nil
			}
			ready.State = "creating"
			if err = c.store.UpsertRuntimeSnapshot(ctx, ready, c.cfg.Now()); err != nil {
				return workspace.RuntimeVolumeSnapshot{}, err
			}
			return ready, nil
		}
		if !apierrors.IsNotFound(getErr) {
			return workspace.RuntimeVolumeSnapshot{}, getErr
		}
		if err = c.store.MarkRuntimeSnapshotDeleted(ctx, ready.ID, c.cfg.Now()); err != nil {
			return workspace.RuntimeVolumeSnapshot{}, err
		}
		err = sql.ErrNoRows
	} else if err == nil {
		// The latest ready point belongs to an earlier local day. Keep it for
		// retention, but create or reconcile today's incremental point.
		err = sql.ErrNoRows
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return workspace.RuntimeVolumeSnapshot{}, err
	}
	resourceClient := c.dynamic.Resource(volumeSnapshotGVR).Namespace(c.cfg.Namespace)
	object, err := resourceClient.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		if !c.snapshotDue(c.cfg.Now(), lifecycle.RuntimeName) {
			return workspace.RuntimeVolumeSnapshot{}, nil
		}
		object = &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot",
			"metadata": map[string]any{"name": name, "labels": map[string]any{"app.kubernetes.io/name": "tugantry-runtime-snapshot", "app.kubernetes.io/managed-by": "tugantry", ownerLabel: claim.Labels[ownerLabel]}},
			"spec":     map[string]any{"volumeSnapshotClassName": c.cfg.SnapshotClass, "source": map[string]any{"persistentVolumeClaimName": claim.Name}},
		}}
		object, err = resourceClient.Create(ctx, object, metav1.CreateOptions{})
	}
	if err != nil {
		return workspace.RuntimeVolumeSnapshot{}, err
	}
	snapshot := workspace.RuntimeVolumeSnapshot{ID: name, RuntimeName: lifecycle.RuntimeName, MountGeneration: lifecycle.MountGeneration, Kind: "generation", SnapshotName: name, SourcePVCUID: string(claim.UID), State: "creating"}
	readyToUse, _, _ := unstructured.NestedBool(object.Object, "status", "readyToUse")
	if readyToUse {
		snapshot.State = "ready"
		snapshot.ReadyAt = c.cfg.Now().UTC().Format(time.RFC3339Nano)
		if value, found, _ := unstructured.NestedString(object.Object, "status", "restoreSize"); found {
			if quantity, parseErr := resource.ParseQuantity(value); parseErr == nil {
				snapshot.RestoreSize = quantity.Value()
			}
		}
	}
	if err = c.store.UpsertRuntimeSnapshot(ctx, snapshot, c.cfg.Now()); err != nil {
		return workspace.RuntimeVolumeSnapshot{}, err
	}
	return snapshot, nil
}

func (c *Controller) inSnapshotWindow(now time.Time) bool {
	local := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	minute := local.Hour()*60 + local.Minute()
	return minute >= c.windowStart && minute < c.windowEnd
}

func (c *Controller) snapshotDue(now time.Time, runtimeName string) bool {
	if !c.inSnapshotWindow(now) {
		return false
	}
	local := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	minuteInWindow := local.Hour()*60 + local.Minute() - c.windowStart
	sum := sha256.Sum256([]byte(runtimeName))
	// Spread new snapshot requests only across the leading part of the window.
	// The remaining minutes are intentionally reserved for subsequent scans to
	// finish slow CSI operations and retry runtimes missed by an earlier pass.
	offset := int(sum[0]) % c.spreadMins
	return minuteInWindow >= offset
}

func (c *Controller) snapshotPhase(now time.Time) snapshotPhase {
	if !c.inSnapshotWindow(now) {
		return snapshotPhaseOutside
	}
	local := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	minuteInWindow := local.Hour()*60 + local.Minute() - c.windowStart
	if minuteInWindow >= c.spreadMins {
		return snapshotPhaseBackfill
	}
	return snapshotPhaseSpread
}

func (c *Controller) sortSnapshotCandidates(candidates []*appsv1.StatefulSet) {
	sort.SliceStable(candidates, func(i, j int) bool {
		left := int(sha256.Sum256([]byte(candidates[i].Name))[0]) % c.spreadMins
		right := int(sha256.Sum256([]byte(candidates[j].Name))[0]) % c.spreadMins
		if left == right {
			return candidates[i].Name < candidates[j].Name
		}
		return left < right
	})
}

func (c *Controller) dueSnapshotCandidates(now time.Time, candidates []*appsv1.StatefulSet) []*appsv1.StatefulSet {
	result := make([]*appsv1.StatefulSet, 0, len(candidates))
	for _, set := range candidates {
		if c.snapshotDue(now, set.Name) {
			result = append(result, set)
		}
	}
	return result
}

// prioritizeBackfillCandidates is the explicit reserve-window gap scan. It
// moves PVCs without a snapshot object from the current Shanghai day ahead of
// already-covered PVCs. Every candidate is still reconciled, so a remounted
// generation sharing the same PVC cannot be hidden by this fast inventory.
func (c *Controller) prioritizeBackfillCandidates(candidates []*appsv1.StatefulSet, snapshotSources, pvcNames map[string]struct{}) ([]*appsv1.StatefulSet, int) {
	gaps := make([]*appsv1.StatefulSet, 0, len(candidates))
	covered := make([]*appsv1.StatefulSet, 0, len(candidates))
	for _, set := range candidates {
		claimName := "workspace-" + set.Name + "-0"
		_, pvcExists := pvcNames[claimName]
		if _, coveredToday := snapshotSources[claimName]; coveredToday || !pvcExists {
			covered = append(covered, set)
		} else {
			gaps = append(gaps, set)
		}
	}
	c.sortSnapshotCandidates(gaps)
	c.sortSnapshotCandidates(covered)
	return append(gaps, covered...), len(gaps)
}

func (c *Controller) runtimePVCNames(ctx context.Context) (map[string]struct{}, error) {
	claims, err := c.kube.CoreV1().PersistentVolumeClaims(c.cfg.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: managedSelector,
	})
	if err != nil {
		return nil, err
	}
	result := make(map[string]struct{}, len(claims.Items))
	for i := range claims.Items {
		result[claims.Items[i].Name] = struct{}{}
	}
	return result, nil
}

func (c *Controller) snapshotInventory(ctx context.Context, now time.Time) (snapshotInventory, error) {
	result := snapshotInventory{names: map[string]struct{}{}, sources: map[string]struct{}{}}
	items, err := c.dynamic.Resource(volumeSnapshotGVR).Namespace(c.cfg.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/name=tugantry-runtime-snapshot,app.kubernetes.io/managed-by=tugantry",
	})
	if err != nil {
		return result, err
	}
	zone := time.FixedZone("Asia/Shanghai", 8*60*60)
	day := now.In(zone).Format("2006-01-02")
	for i := range items.Items {
		item := &items.Items[i]
		created := item.GetCreationTimestamp().Time
		if created.IsZero() || created.In(zone).Format("2006-01-02") != day {
			continue
		}
		result.names[item.GetName()] = struct{}{}
		if source, found, _ := unstructured.NestedString(item.Object, "spec", "source", "persistentVolumeClaimName"); found && source != "" {
			result.sources[source] = struct{}{}
		}
		result.total++
		if ready, found, _ := unstructured.NestedBool(item.Object, "status", "readyToUse"); found && ready {
			result.ready++
		}
	}
	result.valid = true
	return result, nil
}

func (c *Controller) logReconcileSummary(started time.Time, phase snapshotPhase, discovered, candidates, processed, gapCount, failed int, outcomes map[string]int, before, after snapshotInventory) {
	created := -1
	total := -1
	ready := -1
	pending := -1
	if before.valid && after.valid {
		created = 0
		for name := range after.names {
			if _, existed := before.names[name]; !existed {
				created++
			}
		}
		total = after.total
		ready = after.ready
		pending = after.total - after.ready
	}
	slog.Info("runtime storage reconcile summary",
		"phase", phase,
		"snapshot_inventory_available", before.valid && after.valid,
		"duration_ms", c.cfg.Now().Sub(started).Milliseconds(),
		"max_concurrency", c.cfg.MaxConcurrency,
		"statefulsets_discovered", discovered,
		"detached_candidates", candidates,
		"processed", processed,
		"backfill_gap_candidates", gapCount,
		"failed", failed,
		"snapshots_created", created,
		"today_snapshots_total", total,
		"today_snapshots_ready", ready,
		"today_snapshots_pending", pending,
		"outcomes", outcomes,
	)
}

func snapshotName(runtimeName, pvcUID string, generation int64, now time.Time) string {
	localDay := now.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("20060102")
	sum := sha256.Sum256([]byte(runtimeName + "\x00" + pvcUID + fmt.Sprintf("\x00%d\x00%s", generation, localDay)))
	return "np-runtime-" + hex.EncodeToString(sum[:])[:20]
}

func (c *Controller) volumeAttached(ctx context.Context, pvName string) (bool, error) {
	attachments, err := c.kube.StorageV1().VolumeAttachments().List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	for _, attachment := range attachments.Items {
		if attachment.Spec.Source.PersistentVolumeName != nil && *attachment.Spec.Source.PersistentVolumeName == pvName {
			return true, nil
		}
	}
	return false, nil
}

func (c *Controller) resumeArchives(ctx context.Context) error {
	items, err := c.store.RuntimeStoragesByState(ctx, workspace.RuntimeStorageArchiving)
	if err != nil {
		return err
	}
	for _, item := range items {
		if !c.runtimeAllowed(item.RuntimeName) {
			continue
		}
		archiveCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		if archiveErr := c.continueArchive(archiveCtx, item); archiveErr != nil {
			slog.Warn("continue runtime archive", "runtime", item.RuntimeName, "error", archiveErr)
		}
		cancel()
	}
	return nil
}

func (c *Controller) continueArchive(ctx context.Context, lifecycle workspace.RuntimeStorageLifecycle) error {
	name := lifecycle.RuntimeName
	if !c.runtimeAllowed(name) {
		return errors.New("runtime is not in storage controller allowlist")
	}
	fresh, err := c.store.RuntimeStorage(ctx, name)
	if err != nil {
		return err
	}
	if fresh.State != workspace.RuntimeStorageArchiving || fresh.ArchiveSnapshotID == "" {
		return errors.New("runtime archive state is incomplete")
	}
	lifecycle = fresh
	claimName := "workspace-" + name + "-0"
	recoveryPoint, err := c.dynamic.Resource(volumeSnapshotGVR).Namespace(c.cfg.Namespace).Get(ctx, lifecycle.ArchiveSnapshotID, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("load pinned recovery point: %w", err)
	}
	readyToUse, _, _ := unstructured.NestedBool(recoveryPoint.Object, "status", "readyToUse")
	if !readyToUse {
		return errors.New("pinned recovery point is not ready")
	}
	set, err := c.kube.AppsV1().StatefulSets(c.cfg.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		if set.Labels["app.kubernetes.io/managed-by"] != "tugantry" || set.Labels["app.kubernetes.io/name"] != "pi-runtime" || set.Labels[ownerLabel] == "" {
			return errors.New("refuse to archive an unmanaged StatefulSet")
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	claim, claimErr := c.kube.CoreV1().PersistentVolumeClaims(c.cfg.Namespace).Get(ctx, claimName, metav1.GetOptions{})
	if claimErr == nil {
		if string(claim.UID) != lifecycle.PVCUID || claim.Spec.VolumeName != lifecycle.PVName || claim.Labels["app.kubernetes.io/managed-by"] != "tugantry" || claim.Labels["app.kubernetes.io/name"] != "pi-runtime" || claim.Labels[ownerLabel] == "" {
			return errors.New("refuse to archive an unrelated PVC")
		}
	} else if !apierrors.IsNotFound(claimErr) {
		return claimErr
	}
	if err := c.kube.AppsV1().StatefulSets(c.cfg.Namespace).Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	pv, err := c.kube.CoreV1().PersistentVolumes().Get(ctx, lifecycle.PVName, metav1.GetOptions{})
	if err == nil {
		if pv.Spec.ClaimRef == nil || pv.Spec.ClaimRef.Namespace != c.cfg.Namespace || pv.Spec.ClaimRef.Name != claimName || string(pv.Spec.ClaimRef.UID) != lifecycle.PVCUID || !c.csiDriverAllowed(pv.Spec.CSI) {
			return errors.New("refuse to patch an unrelated persistent volume")
		}
		patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"persistentVolumeReclaimPolicy": "Delete"}})
		if _, err = c.kube.CoreV1().PersistentVolumes().Patch(ctx, pv.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
			return err
		}
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	if err = c.kube.CoreV1().PersistentVolumeClaims(c.cfg.Namespace).Delete(ctx, claimName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if _, err = c.kube.CoreV1().PersistentVolumeClaims(c.cfg.Namespace).Get(ctx, claimName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		return err
	}
	if _, err = c.kube.CoreV1().PersistentVolumes().Get(ctx, lifecycle.PVName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		return err
	}
	return c.store.CompleteRuntimeArchive(ctx, name, c.cfg.Now())
}
