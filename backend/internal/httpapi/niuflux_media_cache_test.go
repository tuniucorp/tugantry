package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/videoobjects"
	"tugantry/backend/internal/workspace"
)

type spyVideoObjectStore struct {
	base      videoobjects.Store
	openCalls int
	lastRange *videoobjects.ByteRange
	openErr   error
}

func (s *spyVideoObjectStore) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	return s.base.Put(ctx, key, r, size, mime)
}

func (s *spyVideoObjectStore) Open(ctx context.Context, key string, ran *videoobjects.ByteRange) (videoobjects.Object, error) {
	s.openCalls++
	if ran != nil {
		copyRange := *ran
		s.lastRange = &copyRange
	} else {
		s.lastRange = nil
	}
	if s.openErr != nil {
		return videoobjects.Object{}, s.openErr
	}
	return s.base.Open(ctx, key, ran)
}

func (s *spyVideoObjectStore) Delete(ctx context.Context, key string) error {
	return s.base.Delete(ctx, key)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestFluxResultMediaCachingConditionalRangeAndHead(t *testing.T) {
	db, err := workspace.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	local, err := videoobjects.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	spy := &spyVideoObjectStore{base: local}
	s := Server{workspace: db, videoObjects: spy}

	ctx := context.Background()
	videoBytes := []byte("0123456789abcdef")
	videoSHA := sha256Hex(videoBytes)
	videoETag := `"` + videoSHA + `"`
	if err = local.Put(ctx, "flux/job-video", bytes.NewReader(videoBytes), int64(len(videoBytes)), "video/mp4"); err != nil {
		t.Fatal(err)
	}
	videoSnapshot := `{"id":"job-video","state":"delivered","kind":"video","result":{"content_type":"video/mp4","bytes":16,"sha256":"` + videoSHA + `"}}`
	videoJob := workspace.FluxJob{
		ID: "job-video", Owner: "owner", State: "delivered", ObjectKey: "flux/job-video", Snapshot: []byte(videoSnapshot),
	}
	if err = db.RegisterFlux(ctx, videoJob); err != nil {
		t.Fatal(err)
	}
	if _, err = db.UpdateFlux(ctx, videoJob); err != nil {
		t.Fatal(err)
	}

	// 1. Fresh GET returns 200 with private cache headers, ETag, and full body.
	rec := httptest.NewRecorder()
	rec.Header().Set("Cache-Control", "private, no-store")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/flux/jobs/job-video/result", nil)
	s.fluxResult(rec, req, "owner", "jobs/job-video/result")
	if rec.Code != http.StatusOK || rec.Body.String() != string(videoBytes) {
		t.Fatalf("GET full failed: code=%d body=%q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "private, max-age=3600" || rec.Header().Get("ETag") != videoETag {
		t.Fatalf("unexpected cache headers: cache=%q etag=%q", rec.Header().Get("Cache-Control"), rec.Header().Get("ETag"))
	}
	if spy.openCalls != 1 {
		t.Fatalf("expected 1 Open call, got %d", spy.openCalls)
	}

	// 2. If-None-Match (exact or weak) returns 304 without calling Open.
	for _, inm := range []string{videoETag, "W/" + videoETag, `"other", ` + videoETag} {
		rec = httptest.NewRecorder()
		rec.Header().Set("Cache-Control", "private, no-store")
		req = httptest.NewRequest(http.MethodGet, "/api/v1/flux/jobs/job-video/result", nil)
		req.Header.Set("If-None-Match", inm)
		s.fluxResult(rec, req, "owner", "jobs/job-video/result")
		if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
			t.Fatalf("expected 304 for %q, got code=%d bodyLen=%d", inm, rec.Code, rec.Body.Len())
		}
		if rec.Header().Get("Cache-Control") != "private, max-age=3600" || rec.Header().Get("ETag") != videoETag {
			t.Fatalf("unexpected 304 headers: cache=%q etag=%q", rec.Header().Get("Cache-Control"), rec.Header().Get("ETag"))
		}
		if spy.openCalls != 1 {
			t.Fatalf("304 should not call Open, got %d", spy.openCalls)
		}
	}

	// 3. HEAD with and without Range returns headers/metadata without calling Open.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodHead, "/api/v1/flux/jobs/job-video/result", nil)
	s.fluxResult(rec, req, "owner", "jobs/job-video/result")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != "16" || rec.Header().Get("ETag") != videoETag || rec.Body.Len() != 0 {
		t.Fatalf("HEAD full unexpected: code=%d len=%q etag=%q body=%d", rec.Code, rec.Header().Get("Content-Length"), rec.Header().Get("ETag"), rec.Body.Len())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodHead, "/api/v1/flux/jobs/job-video/result", nil)
	req.Header.Set("Range", "bytes=2-5")
	s.fluxResult(rec, req, "owner", "jobs/job-video/result")
	if rec.Code != http.StatusPartialContent || rec.Header().Get("Content-Length") != "4" || rec.Header().Get("Content-Range") != "bytes 2-5/16" {
		t.Fatalf("HEAD range unexpected: code=%d len=%q cr=%q", rec.Code, rec.Header().Get("Content-Length"), rec.Header().Get("Content-Range"))
	}
	if spy.openCalls != 1 {
		t.Fatalf("HEAD fast-path should not call Open, got %d", spy.openCalls)
	}

	// 4. Matching If-Range serves 206 byte range; mismatched If-Range falls back to full 200.
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/flux/jobs/job-video/result", nil)
	req.Header.Set("Range", "bytes=2-5")
	req.Header.Set("If-Range", videoETag)
	s.fluxResult(rec, req, "owner", "jobs/job-video/result")
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "2345" || rec.Header().Get("Content-Range") != "bytes 2-5/16" {
		t.Fatalf("matching If-Range failed: code=%d cr=%q body=%q", rec.Code, rec.Header().Get("Content-Range"), rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/flux/jobs/job-video/result", nil)
	req.Header.Set("Range", "bytes=2-5")
	req.Header.Set("If-Range", `"`+strings.Repeat("0", 64)+`"`)
	s.fluxResult(rec, req, "owner", "jobs/job-video/result")
	if rec.Code != http.StatusOK || rec.Body.String() != string(videoBytes) || rec.Header().Get("Content-Range") != "" || spy.lastRange != nil {
		t.Fatalf("mismatched If-Range should serve full 200: code=%d cr=%q body=%q range=%+v", rec.Code, rec.Header().Get("Content-Range"), rec.Body.String(), spy.lastRange)
	}

	// 5. Unsatisfiable Range keeps caller's no-store Cache-Control and does not call Open.
	openBefore := spy.openCalls
	rec = httptest.NewRecorder()
	rec.Header().Set("Cache-Control", "private, no-store")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/flux/jobs/job-video/result", nil)
	req.Header.Set("Range", "bytes=999-1000")
	s.fluxResult(rec, req, "owner", "jobs/job-video/result")
	if rec.Code != http.StatusRequestedRangeNotSatisfiable || rec.Header().Get("Cache-Control") != "private, no-store" || spy.openCalls != openBefore {
		t.Fatalf("416 should keep no-store and skip Open: code=%d cache=%q calls=%d", rec.Code, rec.Header().Get("Cache-Control"), spy.openCalls)
	}

	// 6. Store failure returns 503 and preserves no-store Cache-Control.
	spy.openErr = errors.New("upstream timeout")
	rec = httptest.NewRecorder()
	rec.Header().Set("Cache-Control", "private, no-store")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/flux/jobs/job-video/result", nil)
	s.fluxResult(rec, req, "owner", "jobs/job-video/result")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("503 should preserve no-store: code=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	spy.openErr = nil

	// 7. Multi-image query (?image=2) uses that image's own SHA ETag.
	imgBytes := []byte("png-two-payload")
	imgSHA := sha256Hex(imgBytes)
	if err = local.Put(ctx, "flux/job-zip-image-02.png", bytes.NewReader(imgBytes), int64(len(imgBytes)), "image/png"); err != nil {
		t.Fatal(err)
	}
	zipSnapshot := `{"id":"job-zip","state":"delivered","kind":"image","result":{"content_type":"application/zip","bytes":99,"sha256":"` + strings.Repeat("a", 64) + `"},"images":[{"index":1,"filename":"image-01.png","bytes":10,"sha256":"` + strings.Repeat("b", 64) + `"},{"index":2,"filename":"image-02.png","bytes":15,"sha256":"` + imgSHA + `"}]}`
	zipJob := workspace.FluxJob{
		ID: "job-zip", Owner: "owner", State: "delivered", ObjectKey: "flux/job-zip", Snapshot: []byte(zipSnapshot),
	}
	if err = db.RegisterFlux(ctx, zipJob); err != nil {
		t.Fatal(err)
	}
	if _, err = db.UpdateFlux(ctx, zipJob); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/flux/jobs/job-zip/result?image=2", nil)
	s.fluxResult(rec, req, "owner", "jobs/job-zip/result")
	if rec.Code != http.StatusOK || rec.Body.String() != string(imgBytes) || rec.Header().Get("ETag") != `"`+imgSHA+`"` {
		t.Fatalf("image=2 failed: code=%d etag=%q body=%q", rec.Code, rec.Header().Get("ETag"), rec.Body.String())
	}
}
