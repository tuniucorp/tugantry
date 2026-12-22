package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
)

func TestComposerAttachmentTypes(t *testing.T) {
	for _, name := range []string{"note.txt", "report.md", "data.csv", "data.json"} {
		metadata, data, reason := sanitizeComposerAttachment(name, []byte("hello"))
		if reason != "" || metadata.Name != name || len(data) != 5 {
			t.Fatalf("%s: %s", name, reason)
		}
	}
	for _, name := range []string{"bad.exe", "bad.pdf", "bad.docx", "bad.xls", "bad.png"} {
		if _, _, reason := sanitizeComposerAttachment(name, []byte("invalid")); reason == "" {
			t.Fatalf("accepted %s", name)
		}
	}
	if _, _, reason := sanitizeComposerAttachment("big.txt", bytes.Repeat([]byte("a"), 15*1024*1024+1)); reason != "attachment_too_large" {
		t.Fatal(reason)
	}
	if _, _, reason := sanitizeComposerAttachment("binary.txt", []byte{0, 255}); reason == "" {
		t.Fatal("accepted binary text")
	}
	for _, fixture := range []struct {
		name string
		data []byte
	}{
		{"report.pdf", []byte("%PDF-1.7")},
		{"report.docx", []byte{'P', 'K', 3, 4}},
		{"sheet.xlsx", []byte{'P', 'K', 3, 4}},
		{"slides.pptx", []byte{'P', 'K', 3, 4}},
		{"archive.zip", []byte{'P', 'K', 5, 6}},
		{"legacy.doc", []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}},
	} {
		if _, _, reason := sanitizeComposerAttachment(fixture.name, fixture.data); reason != "" {
			t.Fatalf("%s: %s", fixture.name, reason)
		}
	}
}

func TestComposerAttachmentUploadAndDownload(t *testing.T) {
	s := devServer(&fakeAgent{settings: runtime.ModelSettings{Configured: true}})
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, _ := writer.CreateFormFile("file", "报告.txt")
	// Exercise the complete multipart/readback boundary, not just validation:
	// a maximum-sized file must pass both request framing and download limits.
	payload := bytes.Repeat([]byte("a"), 15*1024*1024)
	_, _ = part.Write(payload)
	_ = writer.Close()
	url := "http://tugantry.test/api/v1/tasks/" + projects[0].Tasks[0].ID + "/attachments"
	req := httptest.NewRequest(http.MethodPost, url, &body)
	req.Header.Set("Origin", "http://tugantry.test")
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.AddCookie(cookie)
	res := httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != 201 {
		t.Fatalf("%d %s", res.Code, res.Body.String())
	}
	var attachment runtime.Attachment
	if err := json.Unmarshal(res.Body.Bytes(), &attachment); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, url+"/"+attachment.ID, nil)
	req.AddCookie(cookie)
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code != 200 || !strings.HasPrefix(res.Header().Get("Content-Disposition"), "attachment;") || res.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("%d %v", res.Code, res.Header())
	}
	if !bytes.Equal(res.Body.Bytes(), payload) || attachment.Size != int64(len(payload)) {
		t.Fatal("maximum-sized attachment was truncated")
	}
	req = httptest.NewRequest(http.MethodGet, url+"/"+attachment.ID, nil)
	res = httptest.NewRecorder()
	s.Handler().ServeHTTP(res, req)
	if res.Code == 200 {
		t.Fatal("unauthenticated download allowed")
	}
}

func TestComposerAttachmentRejectsOversizeBeforeStorage(t *testing.T) {
	agent := &fakeAgent{settings: runtime.ModelSettings{Configured: true}}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	projects, err := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{0, 15*1024*1024 + 1, 16*1024*1024 + 1} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		part, _ := writer.CreateFormFile("file", "oversize.txt")
		_, _ = part.Write(bytes.Repeat([]byte("a"), size))
		_ = writer.Close()
		req := httptest.NewRequest(http.MethodPost, "http://tugantry.test/api/v1/tasks/"+projects[0].Tasks[0].ID+"/attachments", &body)
		req.Header.Set("Origin", "http://tugantry.test")
		req.Header.Set("Content-Type", writer.FormDataContentType())
		req.AddCookie(cookie)
		res := httptest.NewRecorder()
		s.Handler().ServeHTTP(res, req)
		if res.Code != http.StatusBadRequest || len(agent.attachments) != 0 {
			t.Fatalf("size=%d status=%d stored=%d", size, res.Code, len(agent.attachments))
		}
	}
}

func TestComposerImageLimitKeepsProviderLimit(t *testing.T) {
	// Incompressible pixels keep both the source and sanitized PNG above the
	// old 7 MiB limit, covering the otherwise easy-to-miss re-encoding check.
	img := image.NewNRGBA(image.Rect(0, 0, 1800, 1800))
	_, _ = rand.New(rand.NewSource(1)).Read(img.Pix)
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	var source bytes.Buffer
	if err := png.Encode(&source, img); err != nil {
		t.Fatal(err)
	}
	if source.Len() <= 7*1024*1024 || source.Len() > 15*1024*1024 {
		t.Fatalf("invalid image fixture size: %d", source.Len())
	}
	metadata, data, reason := sanitizeComposerAttachment("photo.png", source.Bytes())
	if reason != "" || len(data) <= 7*1024*1024 || metadata.Size != int64(len(data)) {
		t.Fatalf("composer image: reason=%s size=%d", reason, len(data))
	}
	if _, _, reason := sanitizeImageAttachment("photo.png", source.Bytes()); reason != "attachment_too_large" {
		t.Fatalf("provider image limit changed: %s", reason)
	}
	if _, _, reason := sanitizeComposerAttachment("photo.png", make([]byte, 15*1024*1024+1)); reason != "attachment_too_large" {
		t.Fatalf("accepted oversized composer image: %s", reason)
	}
}
