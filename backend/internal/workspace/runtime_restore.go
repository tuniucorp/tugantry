package workspace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"
)

var ErrRestoreAttemptChanged = errors.New("runtime restore attempt changed")
var restoreDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type RestoreNavigationReport struct {
	Version          int    `json:"version"`
	SchemaVersion    int    `json:"schemaVersion"`
	Integrity        string `json:"integrity"`
	Projects         int64  `json:"projects"`
	ArchivedProjects int64  `json:"archivedProjects"`
	Tasks            int64  `json:"tasks"`
	ArchivedTasks    int64  `json:"archivedTasks"`
	Digest           string `json:"digest"`
	AttemptID        string `json:"attemptId,omitempty"`
	Activated        bool   `json:"activated"`
}

func (r RestoreNavigationReport) Valid() bool {
	return r.Version == 1 && r.SchemaVersion >= 1 && r.SchemaVersion <= 5 && r.Integrity == "ok" &&
		r.Projects >= 0 && r.ArchivedProjects >= 0 && r.Tasks >= 0 && r.ArchivedTasks >= 0 && restoreDigestPattern.MatchString(r.Digest)
}

// Evidence is control-plane metadata, never an employee-writable PVC marker.
// A legacy approval describes the source snapshot, not merely the current DB.
type RuntimeRestoreEvidence struct {
	Version           int                             `json:"version"`
	SnapshotID        string                          `json:"snapshotId"`
	SnapshotUID       string                          `json:"snapshotUid"`
	SourcePVCUID      string                          `json:"sourcePvcUid"`
	MountGeneration   int64                           `json:"mountGeneration"`
	TargetPVCUID      string                          `json:"targetPvcUid,omitempty"`
	TargetPVName      string                          `json:"targetPvName,omitempty"`
	FreshClaimPending bool                            `json:"freshClaimPending,omitempty"`
	AllocationAttempt string                          `json:"allocationAttempt,omitempty"`
	FreshClaim        bool                            `json:"freshClaim,omitempty"`
	ApprovedDigest    string                          `json:"approvedDigest,omitempty"`
	FilesDigest       string                          `json:"filesDigest,omitempty"`
	ApprovedAt        string                          `json:"approvedAt,omitempty"`
	Report            *RestoreNavigationReport        `json:"report,omitempty"`
	Initialization    *WorkspaceInitializationReceipt `json:"initialization,omitempty"`
}

// NavigationAllowsActivation applies after the coordinator binds the source
// snapshot and target PVC. Old runtimes could create an empty navigation DB,
// so only legacy empty volumes need comparison when no approval exists.
// An existing approval must remain complete and match the checked navigation.
func (e RuntimeRestoreEvidence) NavigationAllowsActivation() bool {
	if e.Report == nil || !e.Report.Valid() {
		return false
	}
	if e.FreshClaim {
		return true
	}
	if e.ApprovedDigest != "" || e.ApprovedAt != "" || e.FilesDigest != "" {
		return e.ApprovedDigest == e.Report.Digest && e.ApprovedAt != "" && restoreDigestPattern.MatchString(e.FilesDigest)
	}
	return e.Report.Projects > 0 || e.Report.ArchivedProjects > 0
}

func DecodeRuntimeRestoreEvidence(value string) (RuntimeRestoreEvidence, error) {
	var result RuntimeRestoreEvidence
	if value == "" {
		return result, nil
	}
	if len(value) > 8192 {
		return result, errors.New("invalid restore evidence")
	}
	if err := json.Unmarshal([]byte(value), &result); err != nil || (result.Version != 1 && result.Version != 2) ||
		(result.Version == 1 && result.Initialization != nil) || (result.Version == 2 && !result.Initialization.valid()) {
		return RuntimeRestoreEvidence{}, errors.New("invalid restore evidence")
	}
	return result, nil
}

func (s *Store) RuntimeRecoveryPoint(ctx context.Context, name string) (RuntimeVolumeSnapshot, error) {
	lifecycle, err := s.RuntimeStorage(ctx, name)
	if err != nil {
		return RuntimeVolumeSnapshot{}, err
	}
	var result RuntimeVolumeSnapshot
	var pinned int
	err = s.db.QueryRowContext(ctx, `SELECT id,runtime_name,mount_generation,kind,snapshot_name,source_pvc_uid,ready_at,restore_size_bytes,pinned,state FROM runtime_volume_snapshots WHERE id=? AND runtime_name=? AND state='ready' AND pinned=1`, lifecycle.ArchiveSnapshotID, name).Scan(
		&result.ID, &result.RuntimeName, &result.MountGeneration, &result.Kind, &result.SnapshotName, &result.SourcePVCUID, &result.ReadyAt, &result.RestoreSize, &pinned, &result.State)
	result.Pinned = pinned == 1
	if err == nil && (result.SourcePVCUID != lifecycle.PVCUID || result.MountGeneration != lifecycle.MountGeneration) {
		err = errors.New("recovery point identity mismatch")
	}
	return result, err
}

// Preparation is synchronous so HTTP 202 describes this attempt, not the
// previous failed status. Concurrent callers join the same durable attempt.
func (s *Store) PrepareRuntimeRestore(ctx context.Context, name string, now time.Time) (RuntimeStorageLifecycle, bool, error) {
	lifecycle, err := s.RuntimeStorage(ctx, name)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (lifecycle.State == RuntimeStorageHot || lifecycle.State == RuntimeStorageDetached) {
		return lifecycle, false, nil
	}
	if err != nil {
		return lifecycle, false, err
	}
	if lifecycle.State != RuntimeStorageCold && lifecycle.State != RuntimeStorageRestoring && lifecycle.State != RuntimeStorageFailed {
		return lifecycle, false, errors.New("runtime storage is not recoverable")
	}
	if _, err = s.RuntimeRecoveryPoint(ctx, name); err != nil {
		return lifecycle, false, err
	}
	if lifecycle.State == RuntimeStorageRestoring && lifecycle.RestoreAttemptID != "" {
		return lifecycle, true, nil
	}
	// Retain an attempt with a verified report to resolve a lost activation or
	// completion response without changing the serving Runtime's attempt ID.
	attempt := randomID()
	if evidence, decodeErr := DecodeRuntimeRestoreEvidence(lifecycle.RestoreEvidence); decodeErr == nil && evidence.Report != nil && evidence.Report.Valid() && lifecycle.RestoreAttemptID != "" {
		attempt = lifecycle.RestoreAttemptID
	}
	_, err = s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='restoring',restore_attempt_id=?,restore_started_at=?,error_code='',updated_at=? WHERE runtime_name=? AND state=? AND restore_attempt_id=?`,
		attempt, now.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano), name, lifecycle.State, lifecycle.RestoreAttemptID)
	if err != nil {
		return lifecycle, false, err
	}
	lifecycle, err = s.RuntimeStorage(ctx, name)
	return lifecycle, lifecycle.State == RuntimeStorageRestoring, err
}

func restoreLeaseClause() string {
	return ` AND EXISTS (SELECT 1 FROM control_operation_leases WHERE lock_name=? AND holder=? AND expires_at>?)`
}

func requireRestoreWrite(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrRestoreAttemptChanged
	}
	return nil
}

func (s *Store) SaveRuntimeRestoreEvidence(ctx context.Context, name, attempt, holder string, evidence RuntimeRestoreEvidence, now time.Time) error {
	if (evidence.Version != 1 && evidence.Version != 2) ||
		(evidence.Version == 1 && evidence.Initialization != nil) ||
		(evidence.Version == 2 && (!evidence.Initialization.valid() || evidence.Initialization.AttemptID != attempt || evidence.Initialization.TargetPVCUID != evidence.TargetPVCUID)) || evidence.SnapshotID == "" || evidence.SnapshotUID == "" || evidence.SourcePVCUID == "" || evidence.MountGeneration < 1 ||
		(evidence.Report != nil && (!evidence.Report.Valid() || evidence.Report.AttemptID != attempt)) ||
		(evidence.ApprovedDigest != "" && !restoreDigestPattern.MatchString(evidence.ApprovedDigest)) {
		return errors.New("invalid restore evidence")
	}
	body, err := json.Marshal(evidence)
	if err != nil || len(body) > 8192 {
		return errors.New("invalid restore evidence")
	}
	nowText := now.UTC().Format(time.RFC3339Nano)
	return requireRestoreWrite(s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET restore_pvc_uid=?,restore_evidence=?,updated_at=? WHERE runtime_name=? AND state='restoring' AND restore_attempt_id=? AND archive_snapshot_id=? AND pvc_uid=? AND mount_generation=?`+restoreLeaseClause(),
		evidence.TargetPVCUID, string(body), nowText, name, attempt, evidence.SnapshotID, evidence.SourcePVCUID, evidence.MountGeneration, name+"/engine", holder, nowText))
}

func (s *Store) FinishRuntimeRestore(ctx context.Context, name, attempt, holder string, now time.Time) error {
	lifecycle, err := s.RuntimeStorage(ctx, name)
	if err != nil {
		return err
	}
	if lifecycle.State == RuntimeStorageHot && lifecycle.RestoreAttemptID == attempt {
		return nil
	}
	evidence, err := DecodeRuntimeRestoreEvidence(lifecycle.RestoreEvidence)
	if err != nil || evidence.Report == nil || !evidence.Report.Valid() || !evidence.Report.Activated || evidence.Report.AttemptID != attempt || evidence.TargetPVCUID == "" || evidence.TargetPVName == "" ||
		!evidence.NavigationAllowsActivation() || !evidence.InitializationComplete(attempt) {
		return errors.New("restore has no verified activation")
	}
	nowText := now.UTC().Format(time.RFC3339Nano)
	return requireRestoreWrite(s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='hot',mount_generation=mount_generation+1,mounted_at=?,detached_at='',restored_at=?,pvc_uid=?,pv_name=?,error_code='',updated_at=? WHERE runtime_name=? AND state='restoring' AND restore_attempt_id=? AND restore_pvc_uid=? AND archive_snapshot_id=?`+restoreLeaseClause(),
		nowText, nowText, evidence.TargetPVCUID, evidence.TargetPVName, nowText, name, attempt, evidence.TargetPVCUID, evidence.SnapshotID, name+"/engine", holder, nowText))
}

func (s *Store) FailVerifiedRuntimeRestore(ctx context.Context, name, attempt, holder, code string, now time.Time) error {
	if len(code) == 0 || len(code) > 80 {
		return errors.New("invalid restore failure")
	}
	nowText := now.UTC().Format(time.RFC3339Nano)
	return requireRestoreWrite(s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='restore_failed',error_code=?,updated_at=? WHERE runtime_name=? AND state='restoring' AND restore_attempt_id=?`+restoreLeaseClause(),
		code, nowText, name, attempt, name+"/engine", holder, nowText))
}
