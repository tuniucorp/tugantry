package videoobjects

import (
	"bytes"
	"context"
	"io"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestS3StoreIntegration(t *testing.T) {
	if os.Getenv("TUGANTRY_VIDEO_OBJECT_INTEGRATION") != "1" {
		t.Skip("set TUGANTRY_VIDEO_OBJECT_INTEGRATION=1 with isolated credentials")
	}
	pathStyle, err := strconv.ParseBool(os.Getenv("VIDEO_OBJECT_PATH_STYLE"))
	if err != nil {
		t.Fatal("invalid VIDEO_OBJECT_PATH_STYLE")
	}
	store, err := NewS3(context.Background(), S3Config{
		Endpoint: os.Getenv("VIDEO_OBJECT_ENDPOINT"), Region: os.Getenv("VIDEO_OBJECT_REGION"),
		Bucket: os.Getenv("VIDEO_OBJECT_BUCKET"), Prefix: os.Getenv("VIDEO_OBJECT_PREFIX"),
		AccessKey: os.Getenv("VIDEO_OBJECT_ACCESS_KEY"), SecretKey: os.Getenv("VIDEO_OBJECT_SECRET_KEY"), PathStyle: pathStyle,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key := "integration/backend-s3-compatible.txt"
	body := []byte("tugantry-video-object-integration\n")
	if err = store.Put(ctx, key, bytes.NewReader(body), int64(len(body)), "text/plain"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Delete(context.Background(), key) })
	object, err := store.Open(ctx, key, &ByteRange{Start: 2, End: 10})
	if err != nil {
		t.Fatal(err)
	}
	got, readErr := io.ReadAll(object.Body)
	_ = object.Body.Close()
	if readErr != nil || !bytes.Equal(got, body[2:11]) || object.TotalSize != int64(len(body)) {
		t.Fatalf("range read mismatch: bytes=%d total=%d err=%v", len(got), object.TotalSize, readErr)
	}
	if err = store.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
}
