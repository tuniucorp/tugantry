package videoobjects

import (
	"context"
	"testing"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
)

func TestNewS3ConfiguresHTTPConnectionPoolAndValidation(t *testing.T) {
	store, err := NewS3(context.Background(), S3Config{
		Endpoint:  "https://tos-s3-cn-shanghai.ivolces.com/",
		Region:    "cn-shanghai",
		Bucket:    "tugantry-media-cn-shanghai",
		Prefix:    "/production/niuflux/",
		AccessKey: "test-access",
		SecretKey: "test-secret",
	})
	if err != nil {
		t.Fatalf("NewS3 returned unexpected error: %v", err)
	}
	if store.inner.Prefix() != "production/niuflux" {
		t.Fatalf("unexpected normalized prefix %q", store.inner.Prefix())
	}

	httpClient, ok := store.inner.Client().Options().HTTPClient.(*awshttp.BuildableClient)
	if !ok {
		t.Fatalf("expected *awshttp.BuildableClient, got %T", store.inner.Client().Options().HTTPClient)
	}
	dialer := httpClient.GetDialer()
	if dialer.Timeout != 5*time.Second || dialer.KeepAlive != 30*time.Second {
		t.Fatalf("unexpected dialer timeouts: timeout=%v keepAlive=%v", dialer.Timeout, dialer.KeepAlive)
	}
	transport := httpClient.GetTransport()
	if transport.MaxIdleConns != 128 || transport.MaxIdleConnsPerHost != 64 {
		t.Fatalf("unexpected connection pool: maxIdle=%d maxIdlePerHost=%d", transport.MaxIdleConns, transport.MaxIdleConnsPerHost)
	}
	if transport.ResponseHeaderTimeout != 30*time.Second || transport.IdleConnTimeout != 90*time.Second || !transport.DisableCompression {
		t.Fatalf("unexpected transport settings: respHeader=%v idle=%v disableCompression=%v", transport.ResponseHeaderTimeout, transport.IdleConnTimeout, transport.DisableCompression)
	}

	for _, bad := range []S3Config{
		{Endpoint: "http://tos-s3-cn-shanghai.ivolces.com", Region: "cn-shanghai", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "https://tos-s3-cn-shanghai.ivolces.com?foo=bar", Region: "cn-shanghai", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "https://tos-s3-cn-shanghai.ivolces.com", Region: "cn-shanghai", Bucket: "b", AccessKey: "", SecretKey: "s"},
	} {
		if _, err := NewS3(context.Background(), bad); err == nil {
			t.Fatalf("expected NewS3 to reject invalid config %+v", bad)
		}
	}
}
