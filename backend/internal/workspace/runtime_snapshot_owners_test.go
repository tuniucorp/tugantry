package workspace

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRuntimeSnapshotOwnersPagesWithoutLifecycleOrPVC(t *testing.T) {
	s, err := Open("file:snapshot-owners?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for i := 0; i < 27; i++ {
		for j := 0; j < 2; j++ {
			id := fmt.Sprintf("s-%02d-%d", i, j)
			v := RuntimeVolumeSnapshot{ID: id, RuntimeName: fmt.Sprintf("pi-%02d", i), MountGeneration: 1, Kind: "generation", SnapshotName: id, SourcePVCUID: "pvc", State: "ready"}
			if err = s.UpsertRuntimeSnapshot(ctx, v, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	first, err := s.RuntimeSnapshotOwners(ctx, "", 25)
	if err != nil || len(first) != 25 || first[24] != "pi-24" {
		t.Fatalf("first=%v err=%v", first, err)
	}
	last, err := s.RuntimeSnapshotOwners(ctx, first[24], 25)
	if err != nil || len(last) != 2 || last[0] != "pi-25" {
		t.Fatalf("last=%v err=%v", last, err)
	}
}
