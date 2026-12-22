package workspace

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVideoLibraryAssetJobAndSearchLifecycle(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	asset, created, err := store.CreateVideoAsset(ctx, "owner-a", "airport.mp4", "video/mp4", 1024, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "owners/owner-a/assets/a/source.mp4")
	if err != nil || !created || asset.Status != "queued" {
		t.Fatalf("asset=%+v created=%v err=%v", asset, created, err)
	}
	duplicate, created, err := store.CreateVideoAsset(ctx, "owner-a", "again.mp4", "video/mp4", 1024, asset.SHA256, "owners/owner-a/assets/b/source.mp4")
	if err != nil || created || duplicate.ID != asset.ID {
		t.Fatalf("duplicate=%+v created=%v err=%v", duplicate, created, err)
	}
	job, err := store.ClaimVideoJob(ctx, "backend-a", time.Minute)
	if err != nil || job.AssetID != asset.ID || job.Attempts != 1 {
		t.Fatalf("job=%+v err=%v", job, err)
	}
	segments := []VideoSegment{{StartMS: 0, EndMS: 30_000, Title: "机场值机", Summary: "工作人员演示机场值机和托运行李", Labels: []string{"航空", "机场服务"}, VisualEmbedding: []float64{1, 0}, TextEmbedding: []float64{0, 1}, Confidence: .91}}
	if err = store.CompleteVideoJob(ctx, job, 30_000, 1920, 1080, segments); err != nil {
		t.Fatal(err)
	}
	ready, err := store.VideoAsset(ctx, "owner-a", asset.ID)
	if err != nil || ready.Status != "ready" || ready.DurationMS != 30_000 {
		t.Fatalf("ready=%+v err=%v", ready, err)
	}
	results, err := store.SearchVideoSegments(ctx, "owner-a", "机场", []float64{1, 0}, 10)
	if err != nil || len(results) != 1 || results[0].StartMS != 0 || results[0].Score <= .8 {
		t.Fatalf("results=%+v err=%v", results, err)
	}
	other, err := store.SearchVideoSegments(ctx, "owner-b", "机场", []float64{1, 0}, 10)
	if err != nil || len(other) != 0 {
		t.Fatalf("other=%+v err=%v", other, err)
	}
}

func TestVideoLibraryLeaseFailureRetriesAtMostThreeTimes(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	_, _, err = store.CreateVideoAsset(ctx, "owner", "video.mp4", "video/mp4", 10, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "owners/owner/assets/a/source.mp4")
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= 3; attempt++ {
		job, claimErr := store.ClaimVideoJob(ctx, "worker", time.Minute)
		if claimErr != nil {
			t.Fatalf("attempt %d: %v", attempt, claimErr)
		}
		if err = store.FailVideoJob(ctx, job, "temporary_failure", true); err != nil {
			t.Fatal(err)
		}
	}
	assets, err := store.ListVideoAssets(ctx, "owner")
	if err != nil || len(assets) != 1 || assets[0].Status != "failed" {
		t.Fatalf("assets=%+v err=%v", assets, err)
	}
}

func TestExpiredFinalVideoLeaseConvergesToFailed(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	asset, _, err := store.CreateVideoAsset(ctx, "owner", "video.mp4", "video/mp4", 5, strings.Repeat("c", 64), "originals/c.mp4")
	if err != nil {
		t.Fatal(err)
	}
	job, err := store.ClaimVideoJob(ctx, "worker-a", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, `UPDATE video_jobs SET attempts=3,lease_expires_at=? WHERE id=?`, time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano), job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ClaimVideoJob(ctx, "worker-b", time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claim exhausted job: %v", err)
	}
	asset, err = store.VideoAsset(ctx, "owner", asset.ID)
	if err != nil || asset.Status != "failed" || asset.ErrorCode != "lease_exhausted" {
		t.Fatalf("asset = %#v, %v", asset, err)
	}
}
