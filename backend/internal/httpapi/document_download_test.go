package httpapi

import (
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPublishedDownloadNameBindsToVersionedFilename(t *testing.T) {
	const content = "-0123456789abcdef"
	base := "/api/v1/files/files/" + strings.Repeat("a", 32) + "/generated/artifacts/" + strings.Repeat("b", 32) + "/"
	for _, tc := range []struct {
		stored, supplied string
		want             bool
	}{
		{"artifact--n-1b5f4ff196aa566c" + content + ".docx", "季度产品方案（修订版·交付版）.docx", true},
		{"artifact--n-3e933715f1b7ffca" + content + ".xlsx", "报价 & 明细.XLSX", true},
		{"Cafe--n-f7a95283a92dea31" + content + ".pdf", "Cafe\u0301.pdf", true},
		{"artifact--n-2a37bb7b69e10359" + content, "文件清单", true},
		{"artifact--n-b4cac46ffb95c79a" + content + ".", "日程.附录", true},
		{"archive-tar--n-d772471210e0028b" + content + ".gz", "archive.tar.gz", true},
		{"old--n-abc--n-f19fcd4895d5c533" + content + ".pdf", "old--n-abc.pdf", true},
		{"report" + content + ".zip", "report.zip", true},
		{"report" + content + ".zip", "其他.zip", false},
		{"artifact--n-1b5f4ff196aa566c" + content + ".docx", "另一份.docx", false},
		{"artifact--n-1b5f4ff196aa566c" + content + ".pdf", "季度产品方案（修订版·交付版）.docx", false},
		{"artifact--n-1b5f4ff196aa566c" + content + ".docx", "artifact--n-1b5f4ff196aa566c.docx", false},
		{"report-123.zip", "report.zip", false},
		{"../report" + content + ".zip", "report.zip", false},
	} {
		r := httptest.NewRequest(http.MethodGet, base+tc.stored+"?downloadName="+url.QueryEscape(tc.supplied), nil)
		got, err := documentDownloadName(r)
		if err != nil || tc.want && got != tc.supplied || !tc.want && got != "" {
			t.Errorf("%q on %s: got %q, %v", tc.supplied, tc.stored, got, err)
		}
	}
}

func TestDocumentDownloadHeaderPreservesChineseAndExistingDisposition(t *testing.T) {
	name := "季度产品方案 · 交付版.docx"
	for _, disposition := range []string{"inline", "attachment"} {
		response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
		response.Header.Set("Content-Disposition", disposition+"; filename=artifact.docx")
		applyDocumentDownloadName(response, name)
		kind, params, err := mime.ParseMediaType(response.Header.Get("Content-Disposition"))
		if err != nil || kind != disposition || params["filename"] != name {
			t.Fatalf("download name did not round trip: %+v %v", response.Header, err)
		}
		response.StatusCode = http.StatusNotFound
		response.Header.Set("Content-Disposition", "inline")
		applyDocumentDownloadName(response, name)
		if response.Header.Get("Content-Disposition") != "inline" {
			t.Fatal("error response renamed as a document")
		}
	}
}
