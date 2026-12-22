package workspace

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPostgresRuntimeStorageUsesBigintCapacityColumns(t *testing.T) {
	statements := strings.Join(schemaStatements(dialectPostgres), "\n")
	for _, required := range []string{
		"volume_size_bytes BIGINT",
		"restore_size_bytes BIGINT",
		"ALTER TABLE runtime_storage_lifecycle ALTER COLUMN volume_size_bytes TYPE BIGINT",
		"ALTER TABLE runtime_volume_snapshots ALTER COLUMN restore_size_bytes TYPE BIGINT",
	} {
		if !strings.Contains(statements, required) {
			t.Fatalf("PostgreSQL schema is missing %q", required)
		}
	}
}

func TestRuntimeStorageLifecycleUsesContinuousDetachGenerations(t *testing.T) {
	store, err := Open("file:runtime-storage?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	base := time.Date(2026, 8, 1, 3, 0, 0, 0, time.UTC)
	if err = store.MarkRuntimeMounted(ctx, "pi-a", base); err != nil {
		t.Fatal(err)
	}
	first, err := store.ObserveRuntimeDetached(ctx, "pi-a", "codex", "pvc-1", "pv-1", "volcengine-ebs-retain", 10<<30, base.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.ObserveRuntimeDetached(ctx, "pi-a", "codex", "pvc-1", "pv-1", "volcengine-ebs-retain", 10<<30, base.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if first.DetachedAt != second.DetachedAt || first.MountGeneration != 1 || second.Engine != "codex" {
		t.Fatalf("first=%+v second=%+v", first, second)
	}
	if err = store.MarkRuntimeMounted(ctx, "pi-a", base.Add(72*time.Hour)); err != nil {
		t.Fatal(err)
	}
	third, err := store.ObserveRuntimeDetached(ctx, "pi-a", "codex", "pvc-1", "pv-1", "volcengine-ebs-retain", 10<<30, base.Add(73*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if third.MountGeneration != 2 || third.DetachedAt == first.DetachedAt {
		t.Fatalf("third=%+v", third)
	}
}

func TestRuntimeStorageArchiveAndRestoreRequiresPinnedReadySnapshot(t *testing.T) {
	store, err := Open("file:runtime-storage-restore?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	lifecycle, err := store.ObserveRuntimeDetached(ctx, "pi-b", "pi", "pvc-2", "pv-2", "volcengine-ebs-retain", 10<<30, now)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := RuntimeVolumeSnapshot{ID: "snap-2", RuntimeName: "pi-b", MountGeneration: lifecycle.MountGeneration, Kind: "generation", SnapshotName: "snap-2", SourcePVCUID: "pvc-2", State: "ready", ReadyAt: now.Format(time.RFC3339Nano), RestoreSize: 10 << 30}
	if err = store.UpsertRuntimeSnapshot(ctx, snapshot, now); err != nil {
		t.Fatal(err)
	}
	if err = store.BeginRuntimeArchive(ctx, "pi-b", snapshot.ID, "pvc-2", now); err != nil {
		t.Fatal(err)
	}
	if err = store.CompleteRuntimeArchive(ctx, "pi-b", now); err != nil {
		t.Fatal(err)
	}
	recovery, restoring, err := store.BeginRuntimeRestore(ctx, "pi-b", now.Add(time.Hour))
	if err != nil || !restoring || recovery.ID != snapshot.ID || !recovery.Pinned {
		t.Fatalf("recovery=%+v restoring=%v err=%v", recovery, restoring, err)
	}
	if err = store.CompleteRuntimeRestore(ctx, "pi-b", now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	result, err := store.RuntimeStorage(ctx, "pi-b")
	if err != nil || result.State != RuntimeStorageHot || result.MountGeneration != lifecycle.MountGeneration+1 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestRuntimeStorageArchiveRefusesAnActivityLease(t *testing.T) {
	store, err := Open("file:runtime-storage-active?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	lifecycle, err := store.ObserveRuntimeDetached(ctx, "pi-active", "pi", "pvc-active", "pv-active", "volcengine-ebs-retain", 10<<30, now)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := RuntimeVolumeSnapshot{ID: "snap-active", RuntimeName: "pi-active", MountGeneration: lifecycle.MountGeneration, Kind: "generation", SnapshotName: "snap-active", SourcePVCUID: "pvc-active", State: "ready", ReadyAt: now.Format(time.RFC3339Nano)}
	if err = store.UpsertRuntimeSnapshot(ctx, snapshot, now); err != nil {
		t.Fatal(err)
	}
	lease, err := store.BeginRuntimeActivity(ctx, "pi-active", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	defer store.EndRuntimeActivity(ctx, "pi-active", lease)
	if err = store.BeginRuntimeArchive(ctx, "pi-active", snapshot.ID, "pvc-active", now); err == nil {
		t.Fatal("archive accepted an active Runtime")
	}
	state, err := store.RuntimeStorage(ctx, "pi-active")
	if err != nil || state.State != RuntimeStorageDetached {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}
