package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type ServerConfig struct {
	ListenAddr    string
	DownloadsDir  string
	Version       string
	BasePath      string
	MacArm64URL   string
	MacX64URL     string
	WinX64URL     string
}

type FileEntry struct {
	Name      string `json:"name"`
	Platform  string `json:"platform,omitempty"`
	SizeBytes int64  `json:"sizeBytes"`
	SHA256    string `json:"sha256"`
	Href      string `json:"href"`
}

type DownloadsManifest struct {
	Version     string      `json:"version"`
	MacArm64URL string      `json:"macArm64Url"`
	MacX64URL   string      `json:"macX64Url"`
	WinX64URL   string      `json:"winX64Url"`
	Files       []FileEntry `json:"files,omitempty"`
}

func loadConfigFromEnv() ServerConfig {
	listenAddr := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if listenAddr == "" {
		listenAddr = ":8080"
	}
	dir := strings.TrimSpace(os.Getenv("CONNECTOR_DOWNLOADS_DIR"))
	if dir == "" {
		dir = "/downloads/connector"
	}
	version := strings.TrimSpace(os.Getenv("CONNECTOR_VERSION"))
	if version == "" {
		version = "0.4.4"
	}
	basePath := strings.TrimRight(strings.TrimSpace(os.Getenv("CONNECTOR_DOWNLOAD_BASE_PATH")), "/")
	if basePath == "" {
		basePath = "/downloads/connector"
	}
	return ServerConfig{
		ListenAddr:   listenAddr,
		DownloadsDir: dir,
		Version:      version,
		BasePath:     basePath,
		MacArm64URL:  strings.TrimSpace(os.Getenv("CONNECTOR_MAC_ARM64_DOWNLOAD_URL")),
		MacX64URL:    strings.TrimSpace(os.Getenv("CONNECTOR_MAC_X64_DOWNLOAD_URL")),
		WinX64URL:    strings.TrimSpace(os.Getenv("CONNECTOR_WIN_X64_DOWNLOAD_URL")),
	}
}

func newHandler(cfg ServerConfig) http.Handler {
	mux := http.NewServeMux()
	health := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok\n"))
	}
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /readyz", health)

	prefix := strings.TrimRight(cfg.BasePath, "/")
	if prefix == "" {
		prefix = "/downloads/connector"
	}
	mux.HandleFunc("GET "+prefix+"/{file}", func(w http.ResponseWriter, r *http.Request) {
		file := r.PathValue("file")
		if file == "manifest.json" {
			manifest, err := buildManifest(cfg)
			if err != nil {
				http.Error(w, "manifest unavailable", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-cache")
			if r.Method != http.MethodHead {
				_ = json.NewEncoder(w).Encode(manifest)
			}
			return
		}
		serveSingleFile(w, r, cfg.DownloadsDir, file, file != "SHA256SUMS.txt")
	})
	return mux
}

func buildManifest(cfg ServerConfig) (DownloadsManifest, error) {
	manifest := DownloadsManifest{
		Version:     cfg.Version,
		MacArm64URL: cfg.MacArm64URL,
		MacX64URL:   cfg.MacX64URL,
		WinX64URL:   cfg.WinX64URL,
	}

	rawManifestPath := filepath.Join(cfg.DownloadsDir, "manifest.json")
	if raw, err := os.ReadFile(rawManifestPath); err == nil && len(raw) > 0 && len(raw) <= 64<<10 {
		var disk DownloadsManifest
		if json.Unmarshal(raw, &disk) == nil {
			if manifest.Version == "" || disk.Version != "" {
				if disk.Version != "" {
					manifest.Version = disk.Version
				}
			}
			if manifest.MacArm64URL == "" {
				manifest.MacArm64URL = strings.TrimSpace(disk.MacArm64URL)
			}
			if manifest.MacX64URL == "" {
				manifest.MacX64URL = strings.TrimSpace(disk.MacX64URL)
			}
			if manifest.WinX64URL == "" {
				manifest.WinX64URL = strings.TrimSpace(disk.WinX64URL)
			}
			manifest.Files = disk.Files
		}
	}

	entries, err := os.ReadDir(cfg.DownloadsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return manifest, nil
		}
		return DownloadsManifest{}, err
	}

	prefix := strings.TrimRight(cfg.BasePath, "/")
	if len(manifest.Files) == 0 {
		var discovered []FileEntry
		for _, entry := range entries {
			name := entry.Name()
			if !isDownloadableInstaller(name) {
				continue
			}
			fullPath := filepath.Join(cfg.DownloadsDir, name)
			info, err := os.Lstat(fullPath)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			digest, err := fileSHA256(fullPath)
			if err != nil {
				continue
			}
			platform := classifyInstallerPlatform(name)
			href := prefix + "/" + name
			discovered = append(discovered, FileEntry{
				Name:      name,
				Platform:  platform,
				SizeBytes: info.Size(),
				SHA256:    digest,
				Href:      href,
			})
			switch platform {
			case "darwin-arm64":
				if manifest.MacArm64URL == "" {
					manifest.MacArm64URL = href
				}
			case "darwin-x64":
				if manifest.MacX64URL == "" {
					manifest.MacX64URL = href
				}
			case "win32-x64":
				if manifest.WinX64URL == "" {
					manifest.WinX64URL = href
				}
			}
		}
		sort.Slice(discovered, func(i, j int) bool {
			return discovered[i].Name < discovered[j].Name
		})
		manifest.Files = discovered
	}
	return manifest, nil
}

func isDownloadableInstaller(name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".dmg") || strings.HasSuffix(lower, ".exe")
}

func classifyInstallerPlatform(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".dmg") && (strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64")):
		return "darwin-arm64"
	case strings.HasSuffix(lower, ".dmg") && (strings.Contains(lower, "x64") || strings.Contains(lower, "x86_64")):
		return "darwin-x64"
	case strings.HasSuffix(lower, ".exe"):
		return "win32-x64"
	default:
		return ""
	}
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func validSingleFileSegment(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, "/\\") {
		return false
	}
	return filepath.Base(name) == name
}

func serveSingleFile(w http.ResponseWriter, r *http.Request, dir, name string, attachment bool) {
	if !validSingleFileSegment(name) {
		http.NotFound(w, r)
		return
	}
	fullPath := filepath.Join(dir, name)
	info, err := os.Lstat(fullPath)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(fullPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=300")
	if attachment {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	switch {
	case strings.HasSuffix(strings.ToLower(name), ".dmg"):
		w.Header().Set("Content-Type", "application/x-apple-diskimage")
	case strings.HasSuffix(strings.ToLower(name), ".exe"):
		w.Header().Set("Content-Type", "application/vnd.microsoft.portable-executable")
	case name == "SHA256SUMS.txt":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func main() {
	cfg := loadConfigFromEnv()
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           newHandler(cfg),
		ReadHeaderTimeout: 10 * time.Second,
		WriteTimeout:      30 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	log.Printf("connector downloads server listening on %s (dir=%s)", cfg.ListenAddr, cfg.DownloadsDir)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
