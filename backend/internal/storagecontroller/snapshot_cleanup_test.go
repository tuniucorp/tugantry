package storagecontroller

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	"tugantry/backend/internal/workspace"
)

func TestIndependentRetentionOfColdRuntime(t *testing.T) {
	for _, mode := range []string{"cold", "restoring", "unlisted", "locked", "archive_reference", "delete_failed", "already_deleted", "scan_failed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			store, err := workspace.Open(filepath.Join(t.TempDir(), "cleanup.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			now := time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC) // outside backup window
			if _, err = store.ObserveRuntimeDetached(ctx, "pi-cold", "pi", "old-pvc", "old-pv", "ebs", 10<<30, now); err != nil {
				t.Fatal(err)
			}
			var objects []kruntime.Object
			var archive workspace.RuntimeVolumeSnapshot
			for i, age := range []int{1, 8, 15, 22, 29, 36, 50} {
				id := fmt.Sprintf("snapshot-%d", i)
				s := workspace.RuntimeVolumeSnapshot{ID: id, RuntimeName: "pi-cold", MountGeneration: 1, Kind: "generation", SnapshotName: id, SourcePVCUID: "old-pvc", State: "ready", ReadyAt: now.Add(-time.Duration(age) * 24 * time.Hour).Format(time.RFC3339Nano)}
				if err = store.UpsertRuntimeSnapshot(ctx, s, now.Add(-time.Duration(age)*24*time.Hour)); err != nil {
					t.Fatal(err)
				}
				objects = append(objects, &unstructured.Unstructured{Object: map[string]any{"apiVersion": "snapshot.storage.k8s.io/v1", "kind": "VolumeSnapshot", "metadata": map[string]any{"name": id, "namespace": "tugantry"}}})
				archive = s
			}
			if err = store.BeginRuntimeArchive(ctx, "pi-cold", archive.ID, "old-pvc", now); err != nil {
				t.Fatal(err)
			}
			if err = store.CompleteRuntimeArchive(ctx, "pi-cold", now); err != nil {
				t.Fatal(err)
			}
			if mode == "archive_reference" {
				// Even an inconsistent missing pin must not remove the recovery reference.
				if err = store.UpsertRuntimeSnapshot(ctx, archive, now); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "restoring" {
				if _, _, err = store.BeginRuntimeRestore(ctx, "pi-cold", now); err != nil {
					t.Fatal(err)
				}
			}
			allow := []string{"*"}
			if mode == "unlisted" {
				allow = []string{"pi-other"}
			}
			if mode == "locked" {
				holder, err := store.AcquireControlLease(ctx, "pi-cold/engine", 2*time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				defer store.ReleaseControlLease(ctx, "pi-cold/engine", holder)
			}
			dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(kruntime.NewScheme(), map[schema.GroupVersionResource]string{volumeSnapshotGVR: "VolumeSnapshotList"}, objects...)
			if mode == "delete_failed" {
				dyn.PrependReactor("delete", "volumesnapshots", func(clienttesting.Action) (bool, kruntime.Object, error) { return true, nil, errors.New("unavailable") })
			}
			if mode == "already_deleted" {
				if err = dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").Delete(ctx, "snapshot-5", metav1.DeleteOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			kube := fake.NewSimpleClientset()
			if mode == "scan_failed" {
				kube.PrependReactor("list", "statefulsets", func(clienttesting.Action) (bool, kruntime.Object, error) { return true, nil, errors.New("unavailable") })
			}
			c, err := New(kube, dyn, Config{Namespace: "tugantry", SnapshotClass: "ebs", SnapshotWindow: "03:00-04:00", RuntimeAllowlist: allow, ColdAfter: 7 * 24 * time.Hour, Now: func() time.Time { return now }}, store)
			if err != nil {
				t.Fatal(err)
			}
			// No PVC, Pod or StatefulSet exists. Regular reconcile must still clean.
			c.reconcile(ctx)
			remaining, err := store.ReadyRuntimeSnapshots(ctx, "pi-cold")
			want := 6 // recent + four weekly + protected archive; 36-day point removed
			if mode == "unlisted" || mode == "locked" || mode == "delete_failed" {
				want = 7
			}
			if err != nil || len(remaining) != want {
				t.Fatalf("remaining=%d want=%d err=%v", len(remaining), want, err)
			}
			if _, err = dyn.Resource(volumeSnapshotGVR).Namespace("tugantry").Get(ctx, archive.ID, metav1.GetOptions{}); err != nil {
				t.Fatalf("archive lost: %v", err)
			}
			c.reconcile(ctx)
			again, err := store.ReadyRuntimeSnapshots(ctx, "pi-cold")
			if err != nil || len(again) != want {
				t.Fatalf("cleanup repeat: count=%d want=%d err=%v", len(again), want, err)
			}
		})
	}
}
