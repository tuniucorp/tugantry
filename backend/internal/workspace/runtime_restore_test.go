package workspace

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func restoreFixture(t *testing.T) (*Store, context.Context, time.Time) {
	t.Helper()
	s, err := Open("file:" + t.Name() + "?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	ctx, now := context.Background(), time.Now().UTC()
	v, err := s.ObserveRuntimeDetached(ctx, "pi-test", "pi", "source-pvc", "source-pv", "retain", 10<<30, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UpsertRuntimeSnapshot(ctx, RuntimeVolumeSnapshot{ID: "snapshot", RuntimeName: "pi-test", MountGeneration: v.MountGeneration, Kind: "generation", SnapshotName: "snapshot", SourcePVCUID: "source-pvc", State: "ready"}, now); err != nil {
		t.Fatal(err)
	}
	if err = s.BeginRuntimeArchive(ctx, "pi-test", "snapshot", "source-pvc", now); err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteRuntimeArchive(ctx, "pi-test", now); err != nil {
		t.Fatal(err)
	}
	return s, ctx, now
}

func validRestoreEvidence(attempt string) RuntimeRestoreEvidence {
	return RuntimeRestoreEvidence{Version: 1, SnapshotID: "snapshot", SnapshotUID: "snapshot-uid", SourcePVCUID: "source-pvc", MountGeneration: 1, TargetPVCUID: "restored-pvc", TargetPVName: "restored-pv", FreshClaim: true,
		Report: &RestoreNavigationReport{Version: 1, SchemaVersion: 5, Integrity: "ok", Digest: strings.Repeat("a", 64), AttemptID: attempt, Activated: true}}
}

func TestRestoreAttemptsJoinAndCompleteExactlyOnceForEmptyNavigation(t *testing.T) {
	s, ctx, now := restoreFixture(t)
	first, restoring, err := s.PrepareRuntimeRestore(ctx, "pi-test", now)
	if err != nil || !restoring || first.RestoreAttemptID == "" {
		t.Fatalf("first=%+v %v %v", first, restoring, err)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			next, _, joinErr := s.PrepareRuntimeRestore(ctx, "pi-test", now)
			if joinErr != nil || next.RestoreAttemptID != first.RestoreAttemptID {
				t.Errorf("join=%+v %v", next, joinErr)
			}
		}()
	}
	group.Wait()
	holder, err := s.AcquireControlLease(ctx, "pi-test/engine", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SaveRuntimeRestoreEvidence(ctx, "pi-test", first.RestoreAttemptID, holder, validRestoreEvidence(first.RestoreAttemptID), now); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.FinishRuntimeRestore(ctx, "pi-test", first.RestoreAttemptID, holder, now); err != nil {
			t.Fatal(err)
		}
	}
	final, _ := s.RuntimeStorage(ctx, "pi-test")
	if final.State != RuntimeStorageHot || final.MountGeneration != 2 || final.PVCUID != "restored-pvc" {
		t.Fatalf("final=%+v", final)
	}
	if err = s.FailVerifiedRuntimeRestore(ctx, "pi-test", first.RestoreAttemptID, holder, "late_error", now); !errors.Is(err, ErrRestoreAttemptChanged) {
		t.Fatalf("late error=%v", err)
	}
}

func TestRestoreFailureAndSourceIdentitySurviveIdleObservation(t *testing.T) {
	s, ctx, now := restoreFixture(t)
	first, _, _ := s.PrepareRuntimeRestore(ctx, "pi-test", now)
	holder, _ := s.AcquireControlLease(ctx, "pi-test/engine", time.Minute)
	if err := s.FailVerifiedRuntimeRestore(ctx, "pi-test", first.RestoreAttemptID, holder, "navigation_missing", now); err != nil {
		t.Fatal(err)
	}
	observed, err := s.ObserveRuntimeDetached(ctx, "pi-test", "pi", "other-pvc", "other-pv", "retain", 20<<30, now.Add(time.Hour))
	if err != nil || observed.State != RuntimeStorageFailed || observed.PVCUID != "source-pvc" || observed.ArchiveSnapshotID != "snapshot" {
		t.Fatalf("observed=%+v %v", observed, err)
	}
	if err = s.MarkRuntimeMounted(ctx, "pi-test", now); err == nil {
		t.Fatal("ordinary mount accepted failed recovery")
	}
	still, _ := s.RuntimeStorage(ctx, "pi-test")
	if still.State != RuntimeStorageFailed {
		t.Fatalf("mount bypassed recovery: %+v", still)
	}
	next, _, err := s.PrepareRuntimeRestore(ctx, "pi-test", now.Add(time.Second))
	if err != nil || next.RestoreAttemptID == first.RestoreAttemptID {
		t.Fatalf("retry=%+v %v", next, err)
	}
	if err = s.FailVerifiedRuntimeRestore(ctx, "pi-test", first.RestoreAttemptID, holder, "stale", now); !errors.Is(err, ErrRestoreAttemptChanged) {
		t.Fatalf("stale failure=%v", err)
	}
}

func TestRestoreEvidenceRequiresCurrentLeaseAndLegacyApproval(t *testing.T) {
	s, ctx, now := restoreFixture(t)
	first, _, _ := s.PrepareRuntimeRestore(ctx, "pi-test", now)
	holder, _ := s.AcquireControlLease(ctx, "pi-test/engine", time.Minute)
	evidence := validRestoreEvidence(first.RestoreAttemptID)
	if err := s.SaveRuntimeRestoreEvidence(ctx, "pi-test", first.RestoreAttemptID, "wrong-holder", evidence, now); !errors.Is(err, ErrRestoreAttemptChanged) {
		t.Fatalf("wrong lease=%v", err)
	}
	evidence.FreshClaim = false
	if err := s.SaveRuntimeRestoreEvidence(ctx, "pi-test", first.RestoreAttemptID, holder, evidence, now); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRuntimeRestore(ctx, "pi-test", first.RestoreAttemptID, holder, now); err == nil {
		t.Fatal("legacy restore passed without snapshot comparison")
	}
	evidence.ApprovedDigest = evidence.Report.Digest
	evidence.ApprovedAt = now.Format(time.RFC3339Nano)
	evidence.FilesDigest = strings.Repeat("b", 64)
	if err := s.SaveRuntimeRestoreEvidence(ctx, "pi-test", first.RestoreAttemptID, holder, evidence, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE control_operation_leases SET expires_at=?`, now.Add(-time.Second).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRuntimeRestore(ctx, "pi-test", first.RestoreAttemptID, holder, now); !errors.Is(err, ErrRestoreAttemptChanged) {
		t.Fatalf("expired lease=%v", err)
	}
}

func TestLegacyNavigationRecordsCompleteWithoutApprovalAndPreserveAttempt(t *testing.T) {
	for _, archived := range []bool{false, true} {
		t.Run(map[bool]string{false: "active", true: "archived_only"}[archived], func(t *testing.T) {
			s, ctx, now := restoreFixture(t)
			life, _, err := s.PrepareRuntimeRestore(ctx, "pi-test", now)
			if err != nil {
				t.Fatal(err)
			}
			holder, err := s.AcquireControlLease(ctx, "pi-test/engine", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			evidence := validRestoreEvidence(life.RestoreAttemptID)
			evidence.FreshClaim = false
			evidence.Report.Activated = false
			if archived {
				evidence.Report.ArchivedProjects, evidence.Report.ArchivedTasks = 2, 13
			} else {
				evidence.Report.Projects, evidence.Report.Tasks = 1, 1
			}
			if err = s.SaveRuntimeRestoreEvidence(ctx, "pi-test", life.RestoreAttemptID, holder, evidence, now); err != nil {
				t.Fatal(err)
			}
			if err = s.FailVerifiedRuntimeRestore(ctx, "pi-test", life.RestoreAttemptID, holder, "restore_verification_required", now); err != nil {
				t.Fatal(err)
			}
			retry, restoring, err := s.PrepareRuntimeRestore(ctx, "pi-test", now.Add(time.Second))
			if err != nil || !restoring || retry.RestoreAttemptID != life.RestoreAttemptID {
				t.Fatalf("existing attempt was lost: %+v %v", retry, err)
			}
			if err = s.FinishRuntimeRestore(ctx, "pi-test", retry.RestoreAttemptID, holder, now.Add(time.Second)); err == nil {
				t.Fatal("navigation records bypassed Runtime activation")
			}
			evidence.Report.Activated = true
			if err = s.SaveRuntimeRestoreEvidence(ctx, "pi-test", retry.RestoreAttemptID, holder, evidence, now.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err = s.FinishRuntimeRestore(ctx, "pi-test", retry.RestoreAttemptID, holder, now.Add(time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			completed, err := s.RuntimeStorage(ctx, "pi-test")
			if err != nil || completed.State != RuntimeStorageHot || completed.MountGeneration != 2 || completed.RestoreAttemptID != life.RestoreAttemptID {
				t.Fatalf("completion lost identity or advanced twice: %+v %v", completed, err)
			}
		})
	}
}

func TestRestoreCompatibilityCannotCompleteOrFailVerifiedAttempt(t *testing.T) {
	s, ctx, now := restoreFixture(t)
	first, _, _ := s.PrepareRuntimeRestore(ctx, "pi-test", now)
	if _, _, err := s.BeginRuntimeRestore(ctx, "pi-test", now); err == nil {
		t.Fatal("legacy restore accepted a verified attempt")
	}
	if err := s.CompleteRuntimeRestore(ctx, "pi-test", now); err == nil {
		t.Fatal("legacy completion bypassed verification")
	}
	_ = s.FailRuntimeStorageOperation(ctx, "pi-test", RuntimeStorageRestoring, "old_callback", now)
	after, _ := s.RuntimeStorage(ctx, "pi-test")
	if after.State != RuntimeStorageRestoring || after.RestoreAttemptID != first.RestoreAttemptID {
		t.Fatalf("legacy callback modified attempt: %+v", after)
	}
}
