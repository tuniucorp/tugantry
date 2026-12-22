package objectstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
)

func TestNewS3ValidatesConfigAndHTTPPool(t *testing.T) {
	store, err := NewS3(context.Background(), S3Config{
		Endpoint:  "https://oss-cn-shanghai.aliyuncs.com/",
		Region:    "cn-shanghai",
		Bucket:    "tugantry-artifacts",
		Prefix:    "/prod/artifacts/",
		AccessKey: "ak",
		SecretKey: "sk",
	})
	if err != nil {
		t.Fatalf("NewS3 failed: %v", err)
	}
	if store.Prefix() != "prod/artifacts" {
		t.Fatalf("unexpected prefix %q", store.Prefix())
	}
	httpClient, ok := store.Client().Options().HTTPClient.(*awshttp.BuildableClient)
	if !ok {
		t.Fatalf("expected *awshttp.BuildableClient, got %T", store.Client().Options().HTTPClient)
	}
	if dialer := httpClient.GetDialer(); dialer.Timeout != 5*time.Second || dialer.KeepAlive != 30*time.Second {
		t.Fatalf("unexpected dialer timeouts: timeout=%v keepAlive=%v", dialer.Timeout, dialer.KeepAlive)
	}
	if tr := httpClient.GetTransport(); tr.MaxIdleConns != 128 || tr.MaxIdleConnsPerHost != 64 || !tr.DisableCompression {
		t.Fatalf("unexpected transport settings: %+v", tr)
	}

	if _, err := NewS3(context.Background(), S3Config{
		Endpoint:  "http://minio.local:9000",
		Region:    "us-east-1",
		Bucket:    "tugantry",
		AccessKey: "ak",
		SecretKey: "sk",
	}); err == nil {
		t.Fatal("expected HTTP endpoint without AllowInsecureHTTP to be rejected")
	}

	if _, err := NewS3(context.Background(), S3Config{
		Endpoint:  "https://oss.example.com",
		Region:    "us-east-1",
		Bucket:    "tugantry",
		Prefix:    "../escape",
		AccessKey: "ak",
		SecretKey: "sk",
	}); err == nil {
		t.Fatal("expected traversal prefix to be rejected")
	}
}

func TestOwnerScopedKeyAndSanitizeKey(t *testing.T) {
	k1, err := OwnerScopedKey("alice@example.com", "task-1", "art-1")
	if err != nil {
		t.Fatalf("OwnerScopedKey failed: %v", err)
	}
	k2, err := OwnerScopedKey("bob@example.com", "task-1", "art-1")
	if err != nil {
		t.Fatalf("OwnerScopedKey failed: %v", err)
	}
	if k1 == k2 || strings.Contains(k1, "alice") || !strings.HasPrefix(k1, "artifacts/") {
		t.Fatalf("unexpected owner scoped keys: k1=%q k2=%q", k1, k2)
	}
	for _, bad := range []string{"", "/", "/etc/passwd", "a/../b", `a\b`, "a\nb"} {
		if _, err := SanitizeKey(bad); err == nil {
			t.Fatalf("expected SanitizeKey(%q) to fail", bad)
		}
	}
}

func TestS3StorePutOpenRangeAndDeleteAgainstMockServer(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	buckets := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/")
		parts := strings.SplitN(trimmed, "/", 2)
		if len(parts) < 1 || parts[0] == "" {
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
		bucket := parts[0]
		key := ""
		if len(parts) == 2 {
			key = parts[1]
		}
		mu.Lock()
		defer mu.Unlock()
		if key == "" {
			switch r.Method {
			case http.MethodHead:
				if !buckets[bucket] {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.WriteHeader(http.StatusOK)
			case http.MethodPut:
				buckets[bucket] = true
				w.WriteHeader(http.StatusOK)
			default:
				http.Error(w, "unsupported bucket method", http.StatusMethodNotAllowed)
			}
			return
		}
		fullKey := bucket + "/" + key
		switch r.Method {
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			objects[fullKey] = data
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objects[fullKey]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code></Error>`))
				return
			}
			if rng := r.Header.Get("Range"); rng != "" {
				w.Header().Set("Content-Range", "bytes 0-3/12")
				w.Header().Set("Content-Length", "4")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[:4])
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(objects, fullKey)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	store, err := NewS3(context.Background(), S3Config{
		Endpoint:          srv.URL,
		Region:            "us-east-1",
		Bucket:            "tugantry-artifacts",
		Prefix:            "dev",
		AccessKey:         "minioadmin",
		SecretKey:         "minioadmin",
		PathStyle:         true,
		AllowInsecureHTTP: true,
		AutoCreateBucket:  true,
	})
	if err != nil {
		t.Fatalf("NewS3 failed: %v", err)
	}

	payload := []byte("hello-s3-123")
	if err := store.Put(context.Background(), "artifacts/u/t/id", bytes.NewReader(payload), int64(len(payload)), "text/plain"); err != nil {
		t.Fatalf("Put failed: %v", err)
	}

	obj, err := store.Open(context.Background(), "artifacts/u/t/id", &ByteRange{Start: 0, End: 3})
	if err != nil {
		t.Fatalf("Open range failed: %v", err)
	}
	got, _ := io.ReadAll(obj.Body)
	_ = obj.Body.Close()
	if string(got) != "hell" || obj.TotalSize != 12 {
		t.Fatalf("unexpected range result: got=%q total=%d", string(got), obj.TotalSize)
	}

	if err := store.Delete(context.Background(), "artifacts/u/t/id"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := store.Open(context.Background(), "artifacts/u/t/id", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
