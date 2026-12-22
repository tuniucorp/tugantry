package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadsServerManifestAndInstallerServing(t *testing.T) {
	dir := t.TempDir()
	armDmg := []byte("fake-arm64-dmg")
	x64Dmg := []byte("fake-x64-dmg")
	winExe := []byte("fake-win-exe")
	for name, body := range map[string][]byte{
		"TuGantry-Connector-0.4.4-darwin-arm64.dmg": armDmg,
		"TuGantry-Connector-0.4.4-darwin-x64.dmg":   x64Dmg,
		"TuGantry-Connector-0.4.4-win-x64-setup.exe": winExe,
		".gitkeep": []byte(""),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	h := newHandler(ServerConfig{
		DownloadsDir: dir,
		Version:      "0.4.4",
		BasePath:     "/downloads/connector",
	})

	req := httptest.NewRequest(http.MethodGet, "/downloads/connector/manifest.json", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest status = %d, want 200", rec.Code)
	}
	var manifest DownloadsManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != "0.4.4" {
		t.Fatalf("version = %q, want 0.4.4", manifest.Version)
	}
	if manifest.MacArm64URL != "/downloads/connector/TuGantry-Connector-0.4.4-darwin-arm64.dmg" {
		t.Fatalf("macArm64Url = %q", manifest.MacArm64URL)
	}
	if manifest.MacX64URL != "/downloads/connector/TuGantry-Connector-0.4.4-darwin-x64.dmg" {
		t.Fatalf("macX64Url = %q", manifest.MacX64URL)
	}
	if manifest.WinX64URL != "/downloads/connector/TuGantry-Connector-0.4.4-win-x64-setup.exe" {
		t.Fatalf("winX64Url = %q", manifest.WinX64URL)
	}
	if len(manifest.Files) != 3 {
		t.Fatalf("len(files) = %d, want 3", len(manifest.Files))
	}

	dlReq := httptest.NewRequest(http.MethodGet, manifest.WinX64URL, nil)
	dlRec := httptest.NewRecorder()
	h.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK || dlRec.Body.String() != string(winExe) {
		t.Fatalf("installer response = %d %q", dlRec.Code, dlRec.Body.String())
	}
	if disp := dlRec.Header().Get("Content-Disposition"); !strings.Contains(disp, "attachment") {
		t.Fatalf("Content-Disposition = %q, want attachment", disp)
	}

	hiddenReq := httptest.NewRequest(http.MethodGet, "/downloads/connector/.gitkeep", nil)
	hiddenRec := httptest.NewRecorder()
	h.ServeHTTP(hiddenRec, hiddenReq)
	if hiddenRec.Code != http.StatusNotFound {
		t.Fatalf("hidden file status = %d, want 404", hiddenRec.Code)
	}

	travReq := httptest.NewRequest(http.MethodGet, "/downloads/connector/..%2Fmain.go", nil)
	travRec := httptest.NewRecorder()
	h.ServeHTTP(travRec, travReq)
	if travRec.Code != http.StatusNotFound {
		t.Fatalf("traversal status = %d, want 404", travRec.Code)
	}
}
