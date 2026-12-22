package workspace

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestImageLibraryAssetJobSearchAndOwnerIsolation(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	asset, created, err := store.CreateImageAsset(ctx, "owner-a", "airport.png", "image/png", 128, strings.Repeat("a", 64), "images/originals/a.png")
	if err != nil || !created || asset.Status != "queued" {
		t.Fatalf("asset=%+v created=%v err=%v", asset, created, err)
	}
	duplicate, created, err := store.CreateImageAsset(ctx, "owner-a", "copy.png", "image/png", 128, asset.SHA256, "images/originals/b.png")
	if err != nil || created || duplicate.ID != asset.ID {
		t.Fatalf("duplicate=%+v created=%v err=%v", duplicate, created, err)
	}
	job, err := store.ClaimImageJob(ctx, "backend-a", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	err = store.CompleteImageJob(ctx, job, 1280, 720, "机场值机", "旅客在机场柜台值机", "行李托运", []string{"机场", "航空"}, []float64{1, 0}, []float64{0, 1}, .93, "出行")
	if err != nil {
		t.Fatal(err)
	}
	ready, err := store.ImageAsset(ctx, "owner-a", asset.ID)
	if err != nil || ready.Status != "ready" || ready.Width != 1280 {
		t.Fatalf("ready=%+v err=%v", ready, err)
	}
	results, err := store.SearchImages(ctx, "owner-a", "机场", []float64{1, 0}, 10)
	if err != nil || len(results) != 1 || results[0].Score <= .8 {
		t.Fatalf("results=%+v err=%v", results, err)
	}
	if _, err = store.ImageAsset(ctx, "owner-b", asset.ID); err == nil {
		t.Fatal("another owner could read image")
	}
}
