package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
	unicodeenc "golang.org/x/text/encoding/unicode"
	"tugantry/backend/internal/attachmentpolicy"
	"tugantry/backend/internal/auth"
	"tugantry/backend/internal/runtime"
)

func TestComposerExtendedFormats(t *testing.T) {
	chinese := []byte("姓名,编号,金额\n张三,0012,123.45\n")
	gb, _ := simplifiedchinese.GB18030.NewEncoder().Bytes(chinese)
	utf16, _ := unicodeenc.UTF16(unicodeenc.LittleEndian, unicodeenc.UseBOM).NewEncoder().Bytes(chinese)
	cases := []struct {
		name                     string
		data                     []byte
		encoding, format, reason string
	}{
		{"data.csv", chinese, "utf-8", "csv", ""},
		{"gbk.csv", gb, "gb18030", "csv", ""},
		{"utf16.csv", utf16, "utf-16le", "csv", ""},
		{"html.xls", []byte("<html><table><tr><td>张三</td><td>0012</td><td>123.45</td></tr></table></html>"), "utf-8", "html-table", ""},
		{"xml.xls", []byte(`<?xml version="1.0" encoding="UTF-8"?><Workbook xmlns="urn:schemas-microsoft-com:office:spreadsheet"><Worksheet><Table><Row><Cell><Data>0012</Data></Cell></Row></Table></Worksheet></Workbook>`), "utf-8", "spreadsheetml", ""},
		{"broken.csv", []byte{0xff}, "", "", "attachment_encoding_invalid"},
		{"not-table.xls", []byte("<html><p>not a table</p></html>"), "", "", "attachment_content_mismatch"},
		{"fake.pdf", []byte("hello"), "", "", "attachment_content_mismatch"},
		{"invalid-utf16.csv", []byte{0xff, 0xfe, 0, 0xd8}, "", "", "attachment_encoding_invalid"},
		{"empty.csv", nil, "", "", "attachment_empty"},
		{"oversized-token.xls", []byte(`<Workbook xmlns="urn:schemas-microsoft-com:office:spreadsheet" attr="` + strings.Repeat("a", 2*1024*1024) + `"><Worksheet><Table><Row><Cell><Data>1</Data></Cell></Row></Table></Worksheet></Workbook>`), "", "", "attachment_content_mismatch"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "input")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			_, _ = file.Write(c.data)
			metadata, reason := validateComposerDocument(file, c.name, int64(len(c.data)))
			if reason != c.reason {
				t.Fatalf("reason %q, want %q", reason, c.reason)
			}
			if reason == "" && (metadata.TextEncoding != c.encoding || metadata.ActualFormat != c.format) {
				t.Fatalf("metadata %+v", metadata)
			}
			got, _ := os.ReadFile(file.Name())
			if !bytes.Equal(got, c.data) {
				t.Fatal("raw bytes changed")
			}
		})
	}
}

type expandedAttachmentAgent struct {
	fakeAgent
	capability                         runtime.AttachmentPolicy
	policyErr                          error
	failWrite                          bool
	legacyWrites, streamWrites, probes int
}

func (a *expandedAttachmentAgent) TaskAttachmentPolicy(context.Context, string, runtime.TaskRef) (runtime.AttachmentPolicy, error) {
	a.probes++
	return a.capability, a.policyErr
}
func (a *expandedAttachmentAgent) CreateTaskAttachment(ctx context.Context, owner string, ref runtime.TaskRef, meta runtime.Attachment, data []byte) (runtime.Attachment, error) {
	a.legacyWrites++
	return a.fakeAgent.CreateTaskAttachment(ctx, owner, ref, meta, data)
}
func (a *expandedAttachmentAgent) CreateTaskAttachmentStream(ctx context.Context, owner string, ref runtime.TaskRef, meta runtime.Attachment, body io.Reader, _ runtime.AttachmentPolicy) (runtime.Attachment, error) {
	a.streamWrites++
	if a.failWrite {
		return runtime.Attachment{}, errors.New("connection lost after write")
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return runtime.Attachment{}, err
	}
	hash := sha256.Sum256(data)
	if int64(len(data)) != meta.Size || hex.EncodeToString(hash[:]) != meta.SHA256 {
		return runtime.Attachment{}, errors.New("corrupt transfer")
	}
	return a.fakeAgent.CreateTaskAttachment(ctx, owner, ref, meta, data)
}
func (a *expandedAttachmentAgent) OpenTaskAttachment(ctx context.Context, owner string, ref runtime.TaskRef, id string) (runtime.Attachment, io.ReadCloser, error) {
	content, err := a.fakeAgent.TaskAttachment(ctx, owner, ref, id, true)
	return content.Attachment, io.NopCloser(bytes.NewReader(content.Data)), err
}
func TestAttachmentCompatibilityAndStream(t *testing.T) {
	for _, c := range []struct {
		name, state, header     string
		err                     error
		size                    int
		fail                    bool
		want                    int
		streams, legacy, probes int
	}{
		{"old client never probes", "enhanced", "", nil, 8 << 20, false, 201, 0, 1, 0},
		{"confirmed old runtime", "legacy", "2", nil, 8 << 20, false, 201, 0, 1, 1},
		{"discovery unavailable", "", "2", errors.New("503"), 8 << 20, false, 201, 0, 1, 1},
		{"discovery unavailable rejects expanded input without calling it corrupt", "", "2", errors.New("503"), 17 << 20, false, 409, 0, 0, 1},
		{"50 MiB document", "enhanced", "2", nil, 50 << 20, false, 201, 1, 0, 1},
		{"50 MiB plus byte", "enhanced", "2", nil, (50 << 20) + 1, false, 413, 0, 0, 1},
		{"request envelope overflow returns 413", "enhanced", "2", nil, (51 << 20) + 64*1024, false, 413, 0, 0, 1},
		{"unknown write not replayed", "enhanced", "2", nil, 100, true, 503, 1, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			agent := &expandedAttachmentAgent{fakeAgent: fakeAgent{settings: runtime.ModelSettings{Configured: true}}, capability: runtime.AttachmentPolicy{State: c.state, Policy: attachmentpolicy.Current(), Instance: strings.Repeat("a", 48)}, policyErr: c.err, failWrite: c.fail}
			s := devServer(agent)
			cookie := loginCookie(t, s)
			projects, _ := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
			task := projects[0].Tasks[0]
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, _ := writer.CreateFormFile("file", "中文.csv")
			_, _ = part.Write(bytes.Repeat([]byte("a"), c.size))
			_ = writer.Close()
			request := httptest.NewRequest("POST", "http://tugantry.test/api/v1/tasks/"+task.ID+"/attachments", &body)
			request.AddCookie(cookie)
			request.Header.Set("Origin", "http://tugantry.test")
			request.Header.Set("Content-Type", writer.FormDataContentType())
			request.Header.Set("X-TuGantry-Attachment-Policy", c.header)
			result := httptest.NewRecorder()
			s.Handler().ServeHTTP(result, request)
			if result.Code != c.want || agent.streamWrites != c.streams || agent.legacyWrites != c.legacy || agent.probes != c.probes {
				t.Fatalf("status=%d streams=%d legacy=%d probes=%d body=%s", result.Code, agent.streamWrites, agent.legacyWrites, agent.probes, result.Body.String())
			}
			if result.Code == 201 {
				var meta runtime.Attachment
				if json.Unmarshal(result.Body.Bytes(), &meta) != nil || meta.Size != int64(c.size) {
					t.Fatal("invalid response")
				}
			}
		})
	}
}
func TestAttachmentSetDoesNotTreatDocumentsAsImages(t *testing.T) {
	agent := &expandedAttachmentAgent{fakeAgent: fakeAgent{settings: runtime.ModelSettings{Configured: true}}, capability: runtime.AttachmentPolicy{State: "enhanced", Policy: attachmentpolicy.Current()}}
	s := devServer(agent)
	ref := runtime.TaskRef{Key: "aaaa", ProjectKey: "bbbb", LegacyID: "cccc", ModelID: "gpt-5.6-spark"}
	file, err := agent.CreateTaskAttachment(context.Background(), "owner", ref, runtime.Attachment{Name: "data.csv", MIMEType: "text/csv", Size: 4}, []byte("1234"))
	if err != nil {
		t.Fatal(err)
	}
	if reason := s.loadTaskAttachments(context.Background(), "owner", &ref, []string{file.ID}); reason != "" {
		t.Fatal(reason)
	}
	if agent.probes != 0 {
		t.Fatal("old-safe send required discovery")
	}
	if reason := s.loadTaskAttachments(context.Background(), "owner", &ref, []string{file.ID, file.ID}); reason != "invalid_attachment" {
		t.Fatal(reason)
	}
}

func TestAttachmentImageWaitsForDecoderInsteadOfFailingBatch(t *testing.T) {
	for _, header := range []string{"", "2"} {
		t.Run("policy="+header, func(t *testing.T) {
			agent := &expandedAttachmentAgent{fakeAgent: fakeAgent{settings: runtime.ModelSettings{Configured: true}}, capability: runtime.AttachmentPolicy{State: "enhanced", Policy: attachmentpolicy.Current(), Instance: strings.Repeat("a", 48)}}
			s := devServer(agent)
			cookie := loginCookie(t, s)
			projects, _ := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, _ := writer.CreateFormFile("file", "photo.png")
			if err := png.Encode(part, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
				t.Fatal(err)
			}
			_ = writer.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			request := httptest.NewRequest("POST", "http://tugantry.test/api/v1/tasks/"+projects[0].Tasks[0].ID+"/attachments", &body).WithContext(ctx)
			request.AddCookie(cookie)
			request.Header.Set("Origin", "http://tugantry.test")
			request.Header.Set("Content-Type", writer.FormDataContentType())
			request.Header.Set("X-TuGantry-Attachment-Policy", header)
			s.attachmentImageSlots <- struct{}{}
			var once sync.Once
			release := func() { once.Do(func() { <-s.attachmentImageSlots }) }
			defer release()
			finished := make(chan *httptest.ResponseRecorder, 1)
			go func() { result := httptest.NewRecorder(); s.Handler().ServeHTTP(result, request); finished <- result }()
			select {
			case result := <-finished:
				t.Fatalf("image did not wait for decoder: %d %s", result.Code, result.Body.String())
			case <-time.After(40 * time.Millisecond):
			}
			release()
			select {
			case result := <-finished:
				if result.Code != 201 {
					t.Fatalf("status=%d body=%s", result.Code, result.Body.String())
				}
			case <-ctx.Done():
				t.Fatal("image did not resume after decoder released")
			}
		})
	}
}

func TestAutomationAttachmentSpoolPreservesRawIdempotencyAndOriginalUploads(t *testing.T) {
	agent := &expandedAttachmentAgent{fakeAgent: fakeAgent{settings: runtime.ModelSettings{Configured: true}}, capability: runtime.LegacyAttachmentPolicy("legacy")}
	s := devServer(agent)
	cookie := loginCookie(t, s)
	token := issueAutomationToken(t, s, cookie)
	projects, _ := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
	task := projects[0].Tasks[0]
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, _ := writer.CreateFormFile("file", "原请求.txt")
	_, _ = part.Write(bytes.Repeat([]byte("a"), 10<<20))
	_ = writer.Close()
	payload := append([]byte(nil), body.Bytes()...)
	var original string
	for index := range 2 {
		request := httptest.NewRequest("POST", "http://tugantry.test/api/v1/automation/tasks/"+task.ID+"/attachments", bytes.NewReader(payload))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", writer.FormDataContentType())
		request.Header.Set("Idempotency-Key", "attachment-stable-request")
		result := httptest.NewRecorder()
		s.Handler().ServeHTTP(result, request)
		if result.Code != 201 {
			t.Fatalf("status=%d body=%s", result.Code, result.Body.String())
		}
		if index == 0 {
			original = result.Body.String()
		} else if result.Body.String() != original || result.Header().Get("X-TuGantry-Idempotent-Replay") != "true" {
			t.Fatal("replay changed")
		}
	}
	if agent.legacyWrites != 1 || agent.probes != 0 {
		t.Fatalf("writes=%d probes=%d", agent.legacyWrites, agent.probes)
	}
	request := httptest.NewRequest("POST", "http://tugantry.test/api/v1/automation/tasks/"+task.ID+"/attachments", bytes.NewReader(append(payload, 'x')))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	request.Header.Set("Idempotency-Key", "attachment-stable-request")
	result := httptest.NewRecorder()
	s.Handler().ServeHTTP(result, request)
	if result.Code != 409 || agent.legacyWrites != 1 {
		t.Fatalf("raw hash not enforced: %d", result.Code)
	}
}

func syntheticPNGHeader(width, height uint32) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	var ihdr [13]byte
	binary.BigEndian.PutUint32(ihdr[0:4], width)
	binary.BigEndian.PutUint32(ihdr[4:8], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 2 // RGB
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(ihdr)))
	buf.Write(lenBuf[:])
	buf.WriteString("IHDR")
	buf.Write(ihdr[:])
	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("IHDR"))
	_, _ = crc.Write(ihdr[:])
	binary.BigEndian.PutUint32(lenBuf[:], crc.Sum32())
	buf.Write(lenBuf[:])
	return buf.Bytes()
}

func TestComposerImageDimensionDetailsAndDecodeSeparation(t *testing.T) {
	for _, policyHeader := range []string{"2", ""} {
		t.Run("policy="+policyHeader, func(t *testing.T) {
			agent := &expandedAttachmentAgent{
				fakeAgent:  fakeAgent{settings: runtime.ModelSettings{Configured: true}},
				capability: runtime.AttachmentPolicy{State: "enhanced", Policy: attachmentpolicy.Current()},
			}
			s := devServer(agent)
			cookie := loginCookie(t, s)
			projects, _ := s.workspace.List(context.Background(), auth.ResourceKey("dev", "employee"))
			task := projects[0].Tasks[0]

			postImage := func(filename string, payload []byte) *httptest.ResponseRecorder {
				var body bytes.Buffer
				writer := multipart.NewWriter(&body)
				part, _ := writer.CreateFormFile("file", filename)
				_, _ = part.Write(payload)
				_ = writer.Close()
				req := httptest.NewRequest("POST", "http://tugantry.test/api/v1/tasks/"+task.ID+"/attachments", &body)
				req.AddCookie(cookie)
				req.Header.Set("Origin", "http://tugantry.test")
				req.Header.Set("Content-Type", writer.FormDataContentType())
				if policyHeader != "" {
					req.Header.Set("X-TuGantry-Attachment-Policy", policyHeader)
				}
				rec := httptest.NewRecorder()
				s.Handler().ServeHTTP(rec, req)
				return rec
			}

			// 1. 超过 1600 万像素（模拟真实 1080x15631 长截图）
			rec := postImage("long.png", syntheticPNGHeader(1080, 15631))
			if rec.Code != 400 {
				t.Fatalf("pixels exceeded: status=%d body=%s", rec.Code, rec.Body.String())
			}
			var resp struct {
				Error   string                 `json:"error"`
				Reason  string                 `json:"reason"`
				Details imageValidationDetails `json:"details"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.Error != "invalid_attachment_dimensions" || resp.Reason != "invalid_attachment_dimensions" {
				t.Fatalf("unexpected error=%q reason=%q", resp.Error, resp.Reason)
			}
			if resp.Details.Width != 1080 || resp.Details.Height != 15631 || resp.Details.Pixels != 16881480 || resp.Details.SubReason != "pixels_exceeded" || resp.Details.MaxPixels != 16000000 || resp.Details.MaxDimension != 16384 {
				t.Fatalf("unexpected details: %+v", resp.Details)
			}

			// 2. 超过单边 16384
			rec = postImage("tall.png", syntheticPNGHeader(100, 16385))
			if rec.Code != 400 {
				t.Fatalf("dimension exceeded: status=%d body=%s", rec.Code, rec.Body.String())
			}
			resp = struct {
				Error   string                 `json:"error"`
				Reason  string                 `json:"reason"`
				Details imageValidationDetails `json:"details"`
			}{}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if resp.Error != "invalid_attachment_dimensions" || resp.Details.Width != 100 || resp.Details.Height != 16385 || resp.Details.SubReason != "dimension_exceeded" {
				t.Fatalf("unexpected dimension details: %+v", resp)
			}

			// 3. JPEG 魔数但帧头损坏：归为 invalid_attachment，不再误报 invalid_attachment_dimensions
			corruptJPEG := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}
			rec = postImage("broken.jpg", corruptJPEG)
			if rec.Code != 400 {
				t.Fatalf("corrupt jpeg: status=%d body=%s", rec.Code, rec.Body.String())
			}
			var errResp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if errResp["error"] != "invalid_attachment" || errResp["reason"] != "invalid_attachment" {
				t.Fatalf("corrupt jpeg should be invalid_attachment, got %v", errResp)
			}
		})
	}
}
