package httpapi

import (
	"encoding/base64"
	"testing"
)

func TestBrowserCommandsRejectInternalDestinationsAndEscapeHatches(t *testing.T) {
	valid := [][]string{{"open", "https://example.com"}, {"snapshot"}, {"screenshot"}, {"pdf"}}
	for _, argv := range valid {
		if err := validateBrowserRequest(argv, argv[0] == "screenshot" || argv[0] == "pdf", ""); err != nil {
			t.Fatalf("valid argv %v rejected: %v", argv, err)
		}
	}
	invalid := [][]string{
		{"open", "http://127.0.0.1"}, {"goto", "https://10.0.0.1"}, {"open", "http://169.254.169.254/latest/meta-data"}, {"open", "http://192.0.2.1"},
		{"tab-new", "https://sso.internal"}, {"open", "http://backend:8080"},
		{"eval", "document.cookie"}, {"open", "https://example.com", "--no-sandbox"}, {"screenshot", "--filename=/etc/passwd"},
	}
	for _, argv := range invalid {
		if err := validateBrowserRequest(argv, false, ""); err == nil {
			t.Fatalf("unsafe argv %v was accepted", argv)
		}
	}
}

func TestBrowserArtifactIsScreenshotOrPDFOnly(t *testing.T) {
	if err := validateBrowserRequest([]string{"snapshot"}, true, ""); err == nil {
		t.Fatal("non-render artifact request must be rejected")
	}
	if err := validateBrowserRequest([]string{"pdf"}, false, ""); err == nil {
		t.Fatal("PDF without artifact transfer must be rejected")
	}
	html := base64.StdEncoding.EncodeToString([]byte("<!doctype html><title>牛派</title>"))
	if err := validateBrowserRequest([]string{"render-pdf"}, true, html); err != nil {
		t.Fatalf("self-contained HTML render rejected: %v", err)
	}
	for _, invalid := range []struct {
		argv     []string
		artifact bool
		document string
	}{
		{[]string{"render-pdf"}, false, html},
		{[]string{"render-pdf", "extra"}, true, html},
		{[]string{"render-pdf"}, true, "not-base64"},
		{[]string{"snapshot"}, false, html},
	} {
		if err := validateBrowserRequest(invalid.argv, invalid.artifact, invalid.document); err == nil {
			t.Fatalf("invalid render request accepted: %#v", invalid)
		}
	}
}
