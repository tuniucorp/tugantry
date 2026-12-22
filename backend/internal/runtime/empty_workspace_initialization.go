package runtime

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"tugantry/backend/internal/workspace"
)

var emptyWorkspaceAttemptPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
var emptyWorkspaceDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type EmptyWorkspaceInitializer interface {
	InitializeEmptyWorkspace(context.Context, workspace.WorkspaceInitializationIdentity, string) (RuntimeStatus, error)
}

type emptyWorkspaceCoordinator interface {
	verifiedStorageCoordinator
	BeginEmptyWorkspaceInitialization(context.Context, string, string, string, workspace.WorkspaceInitializationIdentity, time.Time) error
	RequireEmptyWorkspaceReferences(context.Context, workspace.WorkspaceInitializationIdentity) error
}

type emptyWorkspaceInitialization struct {
	who     workspace.WorkspaceInitializationIdentity
	attempt string
}

func (k *Kubernetes) InitializeEmptyWorkspace(ctx context.Context, who workspace.WorkspaceInitializationIdentity, attempt string) (RuntimeStatus, error) {
	if who.ResourceKey == "" || who.Subject == "" || !emptyWorkspaceAttemptPattern.MatchString(attempt) {
		return RuntimeStatus{}, restoreError("workspace_initialization_invalid")
	}
	storage, err := k.verifiedRestoreStore()
	if err != nil || storage == nil {
		return RuntimeStatus{}, restoreError("workspace_initialization_ineligible")
	}
	life, err := storage.RuntimeStorage(ctx, runtimeName(who.ResourceKey))
	if err != nil {
		return RuntimeStatus{}, err
	}
	_, err = k.startBridgeForEngineInitialization(ctx, who.ResourceKey, runtimeName(who.ResourceKey), life.Engine, false, false, &emptyWorkspaceInitialization{who: who, attempt: attempt})
	if err != nil {
		return RuntimeStatus{}, err
	}
	return RuntimeStatus{State: "ready", Progress: 100, AttemptID: attempt}, nil
}

func (k *Kubernetes) admitEmptyWorkspaceInitialization(ctx context.Context, name, holder string, init *emptyWorkspaceInitialization) (bool, error) {
	storage, ok := k.coordinator.(emptyWorkspaceCoordinator)
	if !ok {
		return false, restoreError("workspace_initialization_ineligible")
	}
	life, err := storage.RuntimeStorage(ctx, name)
	if err != nil {
		return false, err
	}
	e, err := workspace.DecodeRuntimeRestoreEvidence(life.RestoreEvidence)
	if err != nil {
		return false, err
	}
	if life.State == workspace.RuntimeStorageHot && life.RestoreAttemptID == init.attempt && e.Version == 2 && e.InitializationComplete(init.attempt) {
		return true, nil // A double click must not initialize or advance generation again.
	}
	busy, err := k.coordinator.RuntimeHasActivity(ctx, name)
	if err != nil {
		return false, err
	}
	if busy {
		return false, restoreError("workspace_initialization_busy")
	}
	return false, storage.BeginEmptyWorkspaceInitialization(ctx, name, init.attempt, holder, init.who, time.Now())
}

func (k *Kubernetes) initializeVerifiedEmptyWorkspace(ctx context.Context, principal, name, model string, init *emptyWorkspaceInitialization, r *verifiedRestore, bridge *Bridge) error {
	storage, ok := k.coordinator.(emptyWorkspaceCoordinator)
	if !ok || r == nil || r.evidence.Version != 1 || r.evidence.Initialization != nil || r.lifecycle.RestoreAttemptID != init.attempt {
		return restoreError("workspace_initialization_ineligible")
	}
	state, err := bridge.RuntimeEngineState(ctx)
	if err != nil {
		return err
	}
	if state.EmptyInitializationVersion != 1 || !state.RestoreRequired {
		return restoreError("restore_upgrade_required")
	}
	if state.RestoreActivated || state.Active != 0 || state.Queued != 0 {
		return restoreError("workspace_initialization_busy")
	}
	if _, err = bridge.CheckWorkspaceRestore(ctx, principal, init.attempt); restoreErrorCode(err) != "navigation_missing" {
		return restoreError("workspace_initialization_ineligible")
	}
	if _, err := k.client.AppsV1().StatefulSets(k.cfg.Namespace).Get(ctx, name, metav1.GetOptions{}); err != nil {
		return err
	}
	if err = storage.RequireEmptyWorkspaceReferences(ctx, init.who); err != nil {
		return err
	}
	if err = k.verifyRestoreSource(ctx, principal, name, r); err != nil {
		return err
	}
	point, err := storage.RuntimeRecoveryPoint(ctx, name)
	if err != nil || point.ID != r.point.ID || point.SourcePVCUID != r.point.SourcePVCUID || point.MountGeneration != r.point.MountGeneration || point.SnapshotName != r.point.SnapshotName || r.evidence.TargetPVName == "" {
		return restoreError("restore_source_mismatch")
	}
	if err = k.verifyEmptyInitializationMount(ctx, principal, name, r.evidence.TargetPVCUID); err != nil {
		return err
	}
	// Old Backends only understand version 1, so they cannot discard consent or
	// activate an incomplete version 2 initialization during a mixed rollout.
	r.evidence.Version = 2
	r.evidence.Initialization = &workspace.WorkspaceInitializationReceipt{
		AttemptID: init.attempt, ConfirmedBy: init.who.Subject, ConfirmedAt: time.Now().UTC().Format(time.RFC3339Nano),
		NoticeVersion: 1, TargetPVCUID: r.evidence.TargetPVCUID,
	}
	// The save immediately before dispatch fences a changed attempt or lost lease.
	if err = storage.SaveRuntimeRestoreEvidence(ctx, name, init.attempt, r.holder, r.evidence, time.Now()); err != nil {
		return err
	}
	slog.InfoContext(ctx, "empty_workspace_initialization_confirmed", "resource_key", principal, "attempt_id", init.attempt, "target_pvc_uid", r.evidence.TargetPVCUID, "notice_version", 1)
	var result struct {
		Report          workspace.RestoreNavigationReport `json:"report"`
		InventoryDigest string                            `json:"inventoryDigest"`
	}
	err = bridge.workspaceRestoreJSON(ctx, principal, init.attempt, http.MethodPost, "/v1/storage/initialize-empty", map[string]string{"attemptId": init.attempt, "modelId": model}, &result)
	if err != nil {
		return err
	} // Unknown outcomes are not replayed or cleared.
	if !result.Report.Valid() || result.Report.AttemptID != init.attempt || result.Report.Activated || result.Report.Projects != 1 || result.Report.Tasks != 1 || result.Report.ArchivedProjects != 0 || result.Report.ArchivedTasks != 0 || !emptyWorkspaceDigestPattern.MatchString(result.InventoryDigest) {
		return restoreError("restore_invalid_response")
	}
	if err = storage.RequireEmptyWorkspaceReferences(ctx, init.who); err != nil {
		return err
	}
	r.evidence.Initialization.InventoryDigest = result.InventoryDigest
	r.evidence.Initialization.NavigationDigest = result.Report.Digest
	r.evidence.Report = &result.Report
	if err = storage.SaveRuntimeRestoreEvidence(ctx, name, init.attempt, r.holder, r.evidence, time.Now()); err != nil {
		return err
	}
	slog.InfoContext(ctx, "empty_workspace_initialization_installed", "resource_key", principal, "attempt_id", init.attempt, "navigation_digest", result.Report.Digest, "inventory_digest", result.InventoryDigest)
	return nil
}

// Validate the currently serving container's actual mount, not only the PVC
// recorded in the control plane. Reject subpaths and overlays hiding old data.
func (k *Kubernetes) verifyEmptyInitializationMount(ctx context.Context, principal, name, uid string) error {
	claimName := "workspace-" + name + "-0"
	claim, err := k.client.CoreV1().PersistentVolumeClaims(k.cfg.Namespace).Get(ctx, claimName, metav1.GetOptions{})
	if err != nil || string(claim.UID) != uid || claim.Status.Phase != corev1.ClaimBound {
		return restoreError("restore_source_mismatch")
	}
	pod, err := k.client.CoreV1().Pods(k.cfg.Namespace).Get(ctx, name+"-0", metav1.GetOptions{})
	if err != nil || pod.DeletionTimestamp != nil || pod.Labels[ownerLabel] != principal || pod.Labels[appNameLabel] != runtimeAppName {
		return restoreError("restore_source_mismatch")
	}
	for _, container := range pod.Spec.Containers {
		if container.Name != "pi-agent" {
			continue
		}
		mountName := ""
		for _, mount := range container.VolumeMounts {
			if strings.HasPrefix(mount.MountPath, "/workspace/") {
				return restoreError("restore_source_mismatch")
			}
			if mount.MountPath == "/workspace" {
				if mountName != "" || mount.SubPath != "" || mount.SubPathExpr != "" || mount.ReadOnly {
					return restoreError("restore_source_mismatch")
				}
				mountName = mount.Name
			}
		}
		for _, volume := range pod.Spec.Volumes {
			if mountName != "" && volume.Name == mountName && volume.PersistentVolumeClaim != nil && !volume.PersistentVolumeClaim.ReadOnly && volume.PersistentVolumeClaim.ClaimName == claimName {
				return nil
			}
		}
	}
	return restoreError("restore_source_mismatch")
}

func EmptyWorkspaceInitializationFailure(err error) (string, string) {
	code := restoreErrorCode(err)
	if errors.Is(err, workspace.ErrWorkspaceInitializationHasData) {
		code = "workspace_initialization_has_data"
	}
	if errors.Is(err, workspace.ErrWorkspaceInitializationIneligible) {
		code = "workspace_initialization_ineligible"
	}
	message := "初始化未完成，现有文件和备份已保留，请联系管理员核对。"
	switch code {
	case "workspace_initialization_has_data":
		message = "检测到已有工作内容或历史记录，不能初始化。请联系管理员恢复原工作空间。"
	case "restore_attempt_changed", "restore_attempt_mismatch":
		message = "工作空间状态已变化，请刷新后重新检查。"
	case "workspace_initialization_busy":
		message = "工作空间仍有活动，请稍后重试。"
	case "restore_upgrade_required":
		message = "运行环境需要更新后才能初始化，请联系管理员。"
	case "workspace_initialization_ineligible":
		message = "当前工作空间不符合初始化条件，请联系管理员核对。"
	}
	return code, message
}
