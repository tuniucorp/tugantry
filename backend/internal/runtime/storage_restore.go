package runtime

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"tugantry/backend/internal/workspace"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const restoreAllocationLabel = "tugantry.io/restore-allocation"

func runtimeTemplateRequiresRestore(set *appsv1.StatefulSet) bool {
	for _, container := range set.Spec.Template.Spec.Containers {
		if container.Name != "pi-agent" {
			continue
		}
		for _, variable := range container.Env {
			if variable.Name == "TUGANTRY_STORAGE_RESTORE_REQUIRED" && variable.Value == "1" {
				return true
			}
		}
	}
	return false
}

type restoreAttemptContextKey struct{}

// WithRestoreAttempt binds an accepted initialization to its durable attempt;
// callers must use an ID accepted by durable admission, never a raw browser header.
func WithRestoreAttempt(ctx context.Context, attempt string) context.Context {
	return context.WithValue(ctx, restoreAttemptContextKey{}, attempt)
}

type verifiedStorageCoordinator interface {
	RuntimeStorageCoordinator
	PrepareRuntimeRestore(context.Context, string, time.Time) (workspace.RuntimeStorageLifecycle, bool, error)
	RuntimeRecoveryPoint(context.Context, string) (workspace.RuntimeVolumeSnapshot, error)
	SaveRuntimeRestoreEvidence(context.Context, string, string, string, workspace.RuntimeRestoreEvidence, time.Time) error
	FinishRuntimeRestore(context.Context, string, string, string, time.Time) error
	FailVerifiedRuntimeRestore(context.Context, string, string, string, string, time.Time) error
}

type recoverySnapshotInfo struct {
	UID, Owner, ClaimName string
	Ready                 bool
}
type restoreFailure struct{ code string }

func (e *restoreFailure) Error() string { return e.code }
func restoreError(code string) error    { return &restoreFailure{code: code} }
func restoreErrorCode(err error) string {
	var failure *restoreFailure
	if errors.As(err, &failure) {
		return failure.code
	}
	if errors.Is(err, workspace.ErrWorkspaceInitializationHasData) {
		return "workspace_initialization_has_data"
	}
	if errors.Is(err, workspace.ErrWorkspaceInitializationIneligible) {
		return "workspace_initialization_ineligible"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "restore_timeout"
	}
	if errors.Is(err, workspace.ErrRestoreAttemptChanged) || errors.Is(err, workspace.ErrControlLeaseLost) {
		return "restore_attempt_changed"
	}
	return "restore_unavailable"
}

func restoreStatus(lifecycle workspace.RuntimeStorageLifecycle, state string, progress int) RuntimeStatus {
	status := RuntimeStatus{State: state, Progress: progress, AttemptID: lifecycle.RestoreAttemptID}
	if state == "failed" {
		status.ErrorCode = publicRestoreErrorCode(lifecycle.ErrorCode)
		status.Message = "个人工作空间恢复校验未通过，请联系管理员核验恢复数据。"
		if status.ErrorCode == "restore_upgrade_required" {
			status.Message = "运行环境需要更新后继续恢复，请联系管理员。"
		}
		if len(status.ErrorCode) >= len("workspace_initialization_") && status.ErrorCode[:len("workspace_initialization_")] == "workspace_initialization_" {
			_, status.Message = EmptyWorkspaceInitializationFailure(restoreError(status.ErrorCode))
		}
		if status.ErrorCode == "restore_timeout" {
			status.Message = "个人工作空间恢复超时，请稍后重新启动。"
		}
	}
	return status
}

func publicRestoreErrorCode(code string) string {
	switch code {
	case "workspace_initialization_invalid", "workspace_initialization_ineligible", "workspace_initialization_has_data", "workspace_initialization_unsafe", "workspace_initialization_scan_failed", "workspace_initialization_changed", "workspace_initialization_exists", "workspace_initialization_busy", "workspace_initialization_interrupted", "workspace_initialization_incomplete", "restore_failed", "restore_verification_required", "restore_upgrade_required", "restore_source_mismatch", "restore_source_unavailable", "restore_evidence_invalid", "restore_unavailable", "restore_timeout", "restore_invalid_response", "restore_attempt_mismatch", "restore_attempt_changed", "restore_attempt_finished",
		"navigation_missing", "navigation_corrupt", "navigation_schema_unsupported", "navigation_invalid_relations", "navigation_invalid_file", "navigation_too_large", "navigation_changed", "navigation_check_unavailable":
		return code
	default:
		return "restore_unavailable"
	}
}

// Every storage restoration uses verification. An unavailable coordinator is
// an error, never a reason to fall back to project counts or bypass the gate.
func (k *Kubernetes) verifiedRestoreStore() (verifiedStorageCoordinator, error) {
	if !k.cfg.StorageLifecycleEnabled {
		return nil, nil
	}
	storage, ok := k.coordinator.(verifiedStorageCoordinator)
	if !ok {
		return nil, restoreError("restore_unavailable")
	}
	return storage, nil
}

// PrepareWarm runs before the asynchronous worker is launched. The durable
// transition is visible to every Backend before the initialize response.
func (k *Kubernetes) PrepareWarm(ctx context.Context, principal string) (RuntimeStatus, error) {
	name := runtimeName(principal)
	storage, err := k.verifiedRestoreStore()
	if err != nil {
		return RuntimeStatus{}, err
	}
	if storage != nil {
		lifecycle, restoring, err := storage.PrepareRuntimeRestore(ctx, name, time.Now())
		if err != nil {
			return RuntimeStatus{}, err
		}
		if restoring {
			return restoreStatus(lifecycle, "storage_restoring", 20), nil
		}
	}
	return RuntimeStatus{State: "creating", Progress: 5}, nil
}

type verifiedRestore struct {
	store     verifiedStorageCoordinator
	lifecycle workspace.RuntimeStorageLifecycle
	evidence  workspace.RuntimeRestoreEvidence
	point     workspace.RuntimeVolumeSnapshot
	holder    string
}

func (k *Kubernetes) prepareVerifiedRestore(ctx context.Context, principal, name, holder string, storage verifiedStorageCoordinator) (*verifiedRestore, bool, error) {
	current, readErr := storage.RuntimeStorage(ctx, name)
	if readErr != nil && !errors.Is(readErr, sql.ErrNoRows) {
		return nil, false, readErr
	}
	expected, _ := ctx.Value(restoreAttemptContextKey{}).(string)
	if expected != "" && current.RestoreAttemptID != expected {
		return nil, false, workspace.ErrRestoreAttemptChanged
	}
	// A worker that waited behind a failed attempt must not restart it. Only
	// synchronous admission of a new user request may reopen restore_failed.
	if current.State == workspace.RuntimeStorageFailed {
		return nil, false, restoreError("restore_attempt_finished")
	}
	lifecycle, restoring, err := storage.PrepareRuntimeRestore(ctx, name, time.Now())
	if err != nil || !restoring {
		return nil, restoring, err
	}
	r := &verifiedRestore{store: storage, lifecycle: lifecycle, holder: holder}
	point, err := storage.RuntimeRecoveryPoint(ctx, name)
	if err != nil {
		return r, true, restoreError("restore_source_mismatch")
	}
	r.point = point
	if k.readRecoverySnapshot == nil {
		return r, true, restoreError("restore_source_unavailable")
	}
	snapshot, err := k.readRecoverySnapshot(ctx, point.SnapshotName)
	if err != nil || !snapshot.Ready || snapshot.UID == "" || snapshot.Owner != principal || snapshot.ClaimName != "workspace-"+name+"-0" {
		return r, true, restoreError("restore_source_mismatch")
	}
	evidence, err := workspace.DecodeRuntimeRestoreEvidence(lifecycle.RestoreEvidence)
	if err != nil {
		return r, true, restoreError("restore_evidence_invalid")
	}
	if evidence.Version != 0 && (evidence.SnapshotID != point.ID || evidence.SnapshotUID != snapshot.UID || evidence.SourcePVCUID != point.SourcePVCUID || evidence.MountGeneration != point.MountGeneration) {
		return r, true, restoreError("restore_source_mismatch")
	}
	if evidence.Version == 0 {
		evidence = workspace.RuntimeRestoreEvidence{Version: 1, SnapshotID: point.ID, SnapshotUID: snapshot.UID, SourcePVCUID: point.SourcePVCUID, MountGeneration: point.MountGeneration}
	}
	claim, claimErr := k.client.CoreV1().PersistentVolumeClaims(k.cfg.Namespace).Get(ctx, "workspace-"+name+"-0", metav1.GetOptions{})
	if apierrors.IsNotFound(claimErr) {
		if evidence.TargetPVCUID != "" {
			return r, true, restoreError("restore_source_mismatch")
		}
		evidence.FreshClaimPending = true
		if evidence.AllocationAttempt == "" {
			evidence.AllocationAttempt = lifecycle.RestoreAttemptID
		}
	} else if claimErr != nil {
		return r, true, restoreError("restore_source_unavailable")
	} else {
		if err = bindRestoreClaim(&evidence, claim, principal, point.SnapshotName); err != nil {
			return r, true, err
		}
	}
	r.evidence = evidence
	if err = storage.SaveRuntimeRestoreEvidence(ctx, name, lifecycle.RestoreAttemptID, holder, evidence, time.Now()); err != nil {
		return r, true, err
	}
	return r, true, nil
}

func bindRestoreClaim(e *workspace.RuntimeRestoreEvidence, claim *corev1.PersistentVolumeClaim, principal, snapshotName string) error {
	source := claim.Spec.DataSource
	if claim.UID == "" || claim.Labels[ownerLabel] != principal || claim.Labels[appNameLabel] != runtimeAppName || source == nil || source.APIGroup == nil || *source.APIGroup != "snapshot.storage.k8s.io" || source.Kind != "VolumeSnapshot" || source.Name != snapshotName {
		return restoreError("restore_source_mismatch")
	}
	if e.TargetPVCUID != "" && e.TargetPVCUID != string(claim.UID) {
		return restoreError("restore_source_mismatch")
	}
	if e.FreshClaimPending {
		e.FreshClaim = e.AllocationAttempt != "" && claim.Labels[restoreAllocationLabel] == e.AllocationAttempt
		e.FreshClaimPending = false
	}
	e.TargetPVCUID, e.TargetPVName = string(claim.UID), claim.Spec.VolumeName
	return nil
}

func (k *Kubernetes) verifyRestoreSource(ctx context.Context, principal, name string, r *verifiedRestore) error {
	claim, err := k.client.CoreV1().PersistentVolumeClaims(k.cfg.Namespace).Get(ctx, "workspace-"+name+"-0", metav1.GetOptions{})
	if err != nil {
		return restoreError("restore_source_unavailable")
	}
	if err = bindRestoreClaim(&r.evidence, claim, principal, r.point.SnapshotName); err != nil {
		return err
	}
	snapshot, err := k.readRecoverySnapshot(ctx, r.point.SnapshotName)
	if err != nil || !snapshot.Ready || snapshot.UID != r.evidence.SnapshotUID || snapshot.Owner != principal {
		return restoreError("restore_source_mismatch")
	}
	return nil
}

func (k *Kubernetes) finishVerifiedRestore(ctx context.Context, principal, name string, r *verifiedRestore, bridge *Bridge) error {
	if err := k.verifyRestoreSource(ctx, principal, name, r); err != nil {
		return err
	}
	report, err := bridge.CheckWorkspaceRestore(ctx, principal, r.lifecycle.RestoreAttemptID)
	if err != nil {
		return err
	}
	checkedReport := report
	r.evidence.Report = &checkedReport
	if err = r.store.SaveRuntimeRestoreEvidence(ctx, name, r.lifecycle.RestoreAttemptID, r.holder, r.evidence, time.Now()); err != nil {
		return err
	}
	if !r.evidence.InitializationComplete(r.lifecycle.RestoreAttemptID) {
		return restoreError("workspace_initialization_incomplete")
	}
	if !r.evidence.NavigationAllowsActivation() {
		return restoreError("restore_verification_required")
	}
	if !report.Activated {
		report, err = bridge.ActivateWorkspaceRestore(ctx, principal, report)
		if err != nil {
			// Resolve an unknown activation by reading the same attempt once;
			// do not blindly repeat the activating request.
			observed, readErr := bridge.CheckWorkspaceRestore(ctx, principal, r.lifecycle.RestoreAttemptID)
			if readErr != nil || !observed.Activated || observed.Digest != checkedReport.Digest {
				return err
			}
			report = observed
		}
	}
	r.evidence.Report = &report
	if err = r.store.SaveRuntimeRestoreEvidence(ctx, name, r.lifecycle.RestoreAttemptID, r.holder, r.evidence, time.Now()); err != nil {
		return err
	}
	return r.store.FinishRuntimeRestore(ctx, name, r.lifecycle.RestoreAttemptID, r.holder, time.Now())
}

// A container restart forgets its in-memory activation, but the completed
// receipt remains durable. Recheck the same owned PVC without replaying restore.
func (k *Kubernetes) resumeCompletedRestore(ctx context.Context, principal, name string, bridge *Bridge) error {
	state, err := bridge.RuntimeEngineState(ctx)
	if err != nil || !state.RestoreRequired || state.RestoreActivated {
		return err
	}
	storage, ok := k.storageCoordinator()
	if !ok {
		return restoreError("restore_evidence_invalid")
	}
	lifecycle, err := storage.RuntimeStorage(ctx, name)
	if err != nil || lifecycle.State != workspace.RuntimeStorageHot || lifecycle.RestoreAttemptID == "" {
		return restoreError("restore_evidence_invalid")
	}
	evidence, err := workspace.DecodeRuntimeRestoreEvidence(lifecycle.RestoreEvidence)
	if err != nil || evidence.Report == nil || !evidence.Report.Activated || !evidence.Report.Valid() || !evidence.InitializationComplete(lifecycle.RestoreAttemptID) {
		return restoreError("restore_evidence_invalid")
	}
	claim, err := k.client.CoreV1().PersistentVolumeClaims(k.cfg.Namespace).Get(ctx, "workspace-"+name+"-0", metav1.GetOptions{})
	if err != nil || string(claim.UID) != lifecycle.PVCUID || string(claim.UID) != evidence.TargetPVCUID || claim.Labels[ownerLabel] != principal {
		return restoreError("restore_source_mismatch")
	}
	report, err := bridge.CheckWorkspaceRestore(ctx, principal, lifecycle.RestoreAttemptID)
	if err != nil {
		return err
	}
	_, err = bridge.ActivateWorkspaceRestore(ctx, principal, report)
	return err
}

func (b *Bridge) workspaceRestoreRequest(ctx context.Context, principal, attempt, method, path string, input any) (workspace.RestoreNavigationReport, error) {
	var report workspace.RestoreNavigationReport
	if err := b.workspaceRestoreJSON(ctx, principal, attempt, method, path, input, &report); err != nil {
		return report, err
	}
	if !report.Valid() || report.AttemptID != attempt {
		return workspace.RestoreNavigationReport{}, restoreError("restore_invalid_response")
	}
	return report, nil
}

func (b *Bridge) workspaceRestoreJSON(ctx context.Context, principal, attempt, method, path string, input any, output any) error {
	var body io.Reader
	if input != nil {
		data, marshalErr := json.Marshal(input)
		if marshalErr != nil {
			return restoreError("restore_invalid_request")
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.base+path, body)
	if err != nil {
		return restoreError("restore_unavailable")
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("X-TuGantry-Principal", principal)
	req.Header.Set("X-TuGantry-Restore-Attempt", attempt)
	req.Header.Set("Content-Type", "application/json")
	client := *b.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(req)
	if err != nil {
		return restoreError("restore_unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return restoreError("restore_upgrade_required")
	}
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&failure)
		switch failure.Error {
		case "workspace_initialization_invalid", "workspace_initialization_ineligible", "workspace_initialization_has_data", "workspace_initialization_unsafe", "workspace_initialization_scan_failed", "workspace_initialization_changed", "workspace_initialization_exists", "workspace_initialization_busy", "workspace_initialization_interrupted", "workspace_initialization_incomplete", "navigation_missing", "navigation_corrupt", "navigation_schema_unsupported", "navigation_invalid_relations", "navigation_invalid_file", "navigation_too_large", "navigation_changed", "navigation_check_unavailable", "restore_attempt_mismatch":
			return restoreError(failure.Error)
		case "restore_gate_missing":
			return restoreError("restore_upgrade_required")
		default:
			return restoreError("restore_unavailable")
		}
	}
	data, readErr := io.ReadAll(io.LimitReader(response.Body, 8193))
	if readErr != nil || len(data) > 8192 {
		return restoreError("restore_invalid_response")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(output); err != nil {
		return restoreError("restore_invalid_response")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return restoreError("restore_invalid_response")
	}
	return nil
}

func (b *Bridge) CheckWorkspaceRestore(ctx context.Context, principal, attempt string) (workspace.RestoreNavigationReport, error) {
	return b.workspaceRestoreRequest(ctx, principal, attempt, http.MethodGet, "/v1/storage/restore-check", nil)
}

func (b *Bridge) ActivateWorkspaceRestore(ctx context.Context, principal string, report workspace.RestoreNavigationReport) (workspace.RestoreNavigationReport, error) {
	result, err := b.workspaceRestoreRequest(ctx, principal, report.AttemptID, http.MethodPost, "/v1/storage/restore-activate", map[string]string{"attemptId": report.AttemptID, "digest": report.Digest})
	if err == nil && (!result.Activated || result.Digest != report.Digest) {
		return result, restoreError("restore_invalid_response")
	}
	return result, err
}
