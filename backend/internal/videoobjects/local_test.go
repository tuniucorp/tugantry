package videoobjects

import (
	"bytes"
	"context"
	"io"
	"testing"
)

func TestLocalStoreRoundTripAndRange(t *testing.T) {
	store, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = store.Put(ctx, "owners/a/assets/b/source.mp4", bytes.NewBufferString("0123456789"), 10, "video/mp4"); err != nil {
		t.Fatal(err)
	}
	object, err := store.Open(ctx, "owners/a/assets/b/source.mp4", &ByteRange{Start: 2, End: 5})
	if err != nil {
		t.Fatal(err)
	}
	defer object.Body.Close()
	body, _ := io.ReadAll(object.Body)
	if string(body) != "2345" || object.Size != 4 || object.TotalSize != 10 || object.Range.Start != 2 || object.Range.End != 5 {
		t.Fatalf("object=%+v body=%q", object, body)
	}
}

func TestLocalStoreRejectsTraversalAndSizeMismatch(t *testing.T) {
	store, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Put(context.Background(), "../escape", bytes.NewBufferString("x"), 1, "video/mp4"); err == nil {
		t.Fatal("expected traversal rejection")
	}
	if err = store.Put(context.Background(), "safe/source.mp4", bytes.NewBufferString("short"), 10, "video/mp4"); err == nil {
		t.Fatal("expected size mismatch")
	}
}
