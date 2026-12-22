package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const (
	RuntimeStorageHot       = "hot"
	RuntimeStorageDetached  = "detached"
	RuntimeStorageArchiving = "archiving"
	RuntimeStorageCold      = "cold"
	RuntimeStorageRestoring = "restoring"
	RuntimeStorageFailed    = "restore_failed"
)

func (s *Store) RuntimeStorage(ctx context.Context, runtimeName string) (RuntimeStorageLifecycle, error) {
	var v RuntimeStorageLifecycle
	var generation int64
	err := s.db.QueryRowContext(ctx, `SELECT runtime_name,state,engine,mount_generation,mounted_at,detached_at,last_snapshot_check_at,archive_snapshot_id,pvc_uid,pv_name,storage_class,volume_size_bytes,archived_at,restored_at,error_code,restore_attempt_id,restore_started_at,restore_pvc_uid,restore_evidence,updated_at FROM runtime_storage_lifecycle WHERE runtime_name=?`, runtimeName).Scan(
		&v.RuntimeName, &v.State, &v.Engine, &generation, &v.MountedAt, &v.DetachedAt, &v.LastSnapshotCheck, &v.ArchiveSnapshotID, &v.PVCUID, &v.PVName, &v.StorageClass, &v.VolumeSizeBytes, &v.ArchivedAt, &v.RestoredAt, &v.ErrorCode, &v.RestoreAttemptID, &v.RestoreStartedAt, &v.RestorePVCUID, &v.RestoreEvidence, &v.UpdatedAt)
	v.MountGeneration = generation
	return v, err
}

func (s *Store) RuntimeStoragesByState(ctx context.Context, state string) ([]RuntimeStorageLifecycle, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT runtime_name,state,engine,mount_generation,mounted_at,detached_at,last_snapshot_check_at,archive_snapshot_id,pvc_uid,pv_name,storage_class,volume_size_bytes,archived_at,restored_at,error_code,restore_attempt_id,restore_started_at,restore_pvc_uid,restore_evidence,updated_at FROM runtime_storage_lifecycle WHERE state=? ORDER BY runtime_name`, state)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []RuntimeStorageLifecycle
	for rows.Next() {
		var v RuntimeStorageLifecycle
		if err = rows.Scan(&v.RuntimeName, &v.State, &v.Engine, &v.MountGeneration, &v.MountedAt, &v.DetachedAt, &v.LastSnapshotCheck, &v.ArchiveSnapshotID, &v.PVCUID, &v.PVName, &v.StorageClass, &v.VolumeSizeBytes, &v.ArchivedAt, &v.RestoredAt, &v.ErrorCode, &v.RestoreAttemptID, &v.RestoreStartedAt, &v.RestorePVCUID, &v.RestoreEvidence, &v.UpdatedAt); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

// MarkRuntimeMounted is idempotent while a Runtime remains mounted. A new
// generation is created only after a detached/cold generation is mounted.
func (s *Store) MarkRuntimeMounted(ctx context.Context, runtimeName string, now time.Time) error {
	nowText := now.UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `INSERT INTO runtime_storage_lifecycle(runtime_name,state,mount_generation,mounted_at,updated_at) VALUES(?,?,?,?,?)
		ON CONFLICT(runtime_name) DO UPDATE SET state='hot',mount_generation=CASE WHEN runtime_storage_lifecycle.state='hot' THEN runtime_storage_lifecycle.mount_generation ELSE runtime_storage_lifecycle.mount_generation+1 END,mounted_at=CASE WHEN runtime_storage_lifecycle.state='hot' THEN runtime_storage_lifecycle.mounted_at ELSE excluded.mounted_at END,detached_at='',error_code='',updated_at=excluded.updated_at WHERE runtime_storage_lifecycle.state IN ('hot','detached')`,
		runtimeName, RuntimeStorageHot, 1, nowText, nowText)
	if err != nil {
		return err
	}
	if changed, countErr := result.RowsAffected(); countErr != nil || changed != 1 {
		if countErr != nil {
			return countErr
		}
		return errors.New("runtime storage requires completed restoration")
	}
	return nil
}

// ObserveRuntimeDetached starts the seven-day clock only once for a continuous
// unmounted interval. Repeated controller scans do not move the deadline.
func (s *Store) ObserveRuntimeDetached(ctx context.Context, runtimeName, engine, pvcUID, pvName, storageClass string, sizeBytes int64, now time.Time) (RuntimeStorageLifecycle, error) {
	if !supportedEngines[engine] {
		return RuntimeStorageLifecycle{}, errors.New("invalid runtime engine")
	}
	nowText := now.UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `INSERT INTO runtime_storage_lifecycle(runtime_name,state,engine,mount_generation,detached_at,pvc_uid,pv_name,storage_class,volume_size_bytes,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(runtime_name) DO UPDATE SET state=CASE WHEN runtime_storage_lifecycle.state IN ('cold','restoring','archiving') THEN runtime_storage_lifecycle.state ELSE 'detached' END,engine=excluded.engine,detached_at=CASE WHEN runtime_storage_lifecycle.detached_at='' AND runtime_storage_lifecycle.state NOT IN ('cold','restoring','archiving') THEN excluded.detached_at ELSE runtime_storage_lifecycle.detached_at END,pvc_uid=excluded.pvc_uid,pv_name=excluded.pv_name,storage_class=excluded.storage_class,volume_size_bytes=excluded.volume_size_bytes,updated_at=excluded.updated_at WHERE runtime_storage_lifecycle.state IN ('hot','detached')`,
		runtimeName, RuntimeStorageDetached, engine, 1, nowText, pvcUID, pvName, storageClass, sizeBytes, nowText)
	if err != nil {
		return RuntimeStorageLifecycle{}, err
	}
	return s.RuntimeStorage(ctx, runtimeName)
}

func (s *Store) UpsertRuntimeSnapshot(ctx context.Context, snapshot RuntimeVolumeSnapshot, now time.Time) error {
	if snapshot.ID == "" || snapshot.RuntimeName == "" || snapshot.SnapshotName == "" || snapshot.SourcePVCUID == "" || snapshot.MountGeneration < 1 {
		return errors.New("invalid runtime snapshot")
	}
	if snapshot.Kind != "generation" && snapshot.Kind != "archive" {
		return errors.New("invalid runtime snapshot kind")
	}
	if snapshot.State != "creating" && snapshot.State != "ready" && snapshot.State != "failed" && snapshot.State != "deleted" {
		return errors.New("invalid runtime snapshot state")
	}
	nowText := now.UTC().Format(time.RFC3339Nano)
	pinned := 0
	if snapshot.Pinned {
		pinned = 1
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO runtime_volume_snapshots(id,runtime_name,mount_generation,kind,snapshot_name,source_pvc_uid,ready_at,restore_size_bytes,retention_until,pinned,state,error_code,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET kind=excluded.kind,ready_at=excluded.ready_at,restore_size_bytes=excluded.restore_size_bytes,retention_until=excluded.retention_until,pinned=excluded.pinned,state=excluded.state,error_code=excluded.error_code,updated_at=excluded.updated_at`,
		snapshot.ID, snapshot.RuntimeName, snapshot.MountGeneration, snapshot.Kind, snapshot.SnapshotName, snapshot.SourcePVCUID, snapshot.ReadyAt, snapshot.RestoreSize, snapshot.RetentionUntil, pinned, snapshot.State, snapshot.ErrorCode, nowText, nowText)
	return err
}

func (s *Store) LatestReadyRuntimeSnapshot(ctx context.Context, runtimeName string, generation int64) (RuntimeVolumeSnapshot, error) {
	var v RuntimeVolumeSnapshot
	var pinned int
	err := s.db.QueryRowContext(ctx, `SELECT id,runtime_name,mount_generation,kind,snapshot_name,source_pvc_uid,ready_at,restore_size_bytes,retention_until,pinned,state,error_code,created_at,updated_at FROM runtime_volume_snapshots WHERE runtime_name=? AND mount_generation=? AND state='ready' ORDER BY created_at DESC LIMIT 1`, runtimeName, generation).Scan(
		&v.ID, &v.RuntimeName, &v.MountGeneration, &v.Kind, &v.SnapshotName, &v.SourcePVCUID, &v.ReadyAt, &v.RestoreSize, &v.RetentionUntil, &pinned, &v.State, &v.ErrorCode, &v.CreatedAt, &v.UpdatedAt)
	v.Pinned = pinned != 0
	return v, err
}

func (s *Store) ReadyRuntimeSnapshots(ctx context.Context, runtimeName string) ([]RuntimeVolumeSnapshot, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,runtime_name,mount_generation,kind,snapshot_name,source_pvc_uid,ready_at,restore_size_bytes,retention_until,pinned,state,error_code,created_at,updated_at FROM runtime_volume_snapshots WHERE runtime_name=? AND state='ready' ORDER BY created_at DESC`, runtimeName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []RuntimeVolumeSnapshot
	for rows.Next() {
		var v RuntimeVolumeSnapshot
		var pinned int
		if err = rows.Scan(&v.ID, &v.RuntimeName, &v.MountGeneration, &v.Kind, &v.SnapshotName, &v.SourcePVCUID, &v.ReadyAt, &v.RestoreSize, &v.RetentionUntil, &pinned, &v.State, &v.ErrorCode, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, err
		}
		v.Pinned = pinned != 0
		result = append(result, v)
	}
	return result, rows.Err()
}

func (s *Store) MarkRuntimeSnapshotDeleted(ctx context.Context, id string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runtime_volume_snapshots SET state='deleted',updated_at=? WHERE id=? AND pinned=0`, now.UTC().Format(time.RFC3339Nano), id)
	return err
}

func (s *Store) MarkRuntimeSnapshotChecked(ctx context.Context, runtimeName string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET last_snapshot_check_at=?,updated_at=? WHERE runtime_name=?`, now.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano), runtimeName)
	return err
}

func (s *Store) BeginRuntimeArchive(ctx context.Context, runtimeName, snapshotID, pvcUID string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowText := now.UTC().Format(time.RFC3339Nano)
	// Lock the same runtime_activity row that BeginRuntimeActivity upserts. This
	// closes the race between the final activity check and committing archiving:
	// either the activity lease becomes visible first, or the new activity waits
	// until the archive state is durable and then restores the cold Runtime.
	if _, err = tx.ExecContext(ctx, `INSERT INTO runtime_activity(runtime_name,last_activity) VALUES(?,?) ON CONFLICT(runtime_name) DO UPDATE SET last_activity=runtime_activity.last_activity`, runtimeName, nowText); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM runtime_activity_leases WHERE expires_at<=?`, nowText); err != nil {
		return err
	}
	var active int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM runtime_activity_leases WHERE runtime_name=? AND expires_at>?`, runtimeName, nowText).Scan(&active); err != nil {
		return err
	}
	if active != 0 {
		return errors.New("runtime became active before archive")
	}
	result, err := tx.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='archiving',archive_snapshot_id=?,error_code='',restore_attempt_id='',restore_started_at='',restore_pvc_uid='',restore_evidence='',updated_at=? WHERE runtime_name=? AND state='detached' AND pvc_uid=?`, snapshotID, now.UTC().Format(time.RFC3339Nano), runtimeName, pvcUID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errors.New("runtime storage lifecycle changed")
	}
	pinned, err := tx.ExecContext(ctx, `UPDATE runtime_volume_snapshots SET kind='archive',pinned=1,retention_until='',updated_at=? WHERE id=? AND runtime_name=? AND state='ready' AND source_pvc_uid=?`, now.UTC().Format(time.RFC3339Nano), snapshotID, runtimeName, pvcUID)
	if err != nil {
		return err
	}
	if affected, rowsErr := pinned.RowsAffected(); rowsErr != nil || affected != 1 {
		if rowsErr != nil {
			return rowsErr
		}
		return errors.New("runtime archive snapshot is not ready")
	}
	return tx.Commit()
}

func (s *Store) CompleteRuntimeArchive(ctx context.Context, runtimeName string, now time.Time) error {
	result, err := s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='cold',archived_at=?,updated_at=? WHERE runtime_name=? AND state='archiving' AND archive_snapshot_id<>''`, now.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano), runtimeName)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err == nil && affected != 1 {
		return errors.New("runtime archive is not active")
	}
	return err
}

func (s *Store) FailRuntimeStorageOperation(ctx context.Context, runtimeName, expectedState, errorCode string, now time.Time) error {
	next := RuntimeStorageDetached
	if expectedState == RuntimeStorageRestoring {
		next = RuntimeStorageFailed
	}
	_, err := s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state=?,error_code=?,updated_at=? WHERE runtime_name=? AND state=? AND restore_attempt_id=''`, next, errorCode, now.UTC().Format(time.RFC3339Nano), runtimeName, expectedState)
	return err
}

// BeginRuntimeRestore returns the pinned recovery point and makes concurrent
// callers observe the same restoring operation.
func (s *Store) BeginRuntimeRestore(ctx context.Context, runtimeName string, now time.Time) (RuntimeVolumeSnapshot, bool, error) {
	lifecycle, err := s.RuntimeStorage(ctx, runtimeName)
	if errors.Is(err, sql.ErrNoRows) || lifecycle.State == RuntimeStorageHot || lifecycle.State == RuntimeStorageDetached {
		return RuntimeVolumeSnapshot{}, false, nil
	}
	if err != nil {
		return RuntimeVolumeSnapshot{}, false, err
	}
	if lifecycle.State != RuntimeStorageCold && lifecycle.State != RuntimeStorageRestoring && lifecycle.State != RuntimeStorageFailed {
		return RuntimeVolumeSnapshot{}, false, fmt.Errorf("runtime storage is %s", lifecycle.State)
	}
	if lifecycle.RestoreAttemptID != "" {
		return RuntimeVolumeSnapshot{}, false, errors.New("verified restore coordinator required")
	}
	if lifecycle.ArchiveSnapshotID == "" {
		return RuntimeVolumeSnapshot{}, false, errors.New("archived runtime has no snapshot")
	}
	if lifecycle.State != RuntimeStorageRestoring {
		if _, err = s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='restoring',error_code='',updated_at=? WHERE runtime_name=? AND state IN ('cold','restore_failed')`, now.UTC().Format(time.RFC3339Nano), runtimeName); err != nil {
			return RuntimeVolumeSnapshot{}, false, err
		}
	}
	var v RuntimeVolumeSnapshot
	var pinned int
	err = s.db.QueryRowContext(ctx, `SELECT id,runtime_name,mount_generation,kind,snapshot_name,source_pvc_uid,ready_at,restore_size_bytes,retention_until,pinned,state,error_code,created_at,updated_at FROM runtime_volume_snapshots WHERE id=? AND runtime_name=? AND state='ready' AND pinned=1`, lifecycle.ArchiveSnapshotID, runtimeName).Scan(
		&v.ID, &v.RuntimeName, &v.MountGeneration, &v.Kind, &v.SnapshotName, &v.SourcePVCUID, &v.ReadyAt, &v.RestoreSize, &v.RetentionUntil, &pinned, &v.State, &v.ErrorCode, &v.CreatedAt, &v.UpdatedAt)
	v.Pinned = pinned != 0
	return v, true, err
}

func (s *Store) CompleteRuntimeRestore(ctx context.Context, runtimeName string, now time.Time) error {
	nowText := now.UTC().Format(time.RFC3339Nano)
	result, err := s.db.ExecContext(ctx, `UPDATE runtime_storage_lifecycle SET state='hot',mount_generation=mount_generation+1,mounted_at=?,detached_at='',restored_at=?,error_code='',updated_at=? WHERE runtime_name=? AND state='restoring' AND restore_attempt_id=''`, nowText, nowText, nowText, runtimeName)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err == nil && affected != 1 {
		return errors.New("runtime restore is not active")
	}
	return err
}
