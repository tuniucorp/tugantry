package httpapi

import (
	"path/filepath"
	"testing"

	"tugantry/backend/internal/config"
)

func TestBrandNameDefaultAndRuntimeOverride(t *testing.T) {
	t.Setenv("AUTH_MODE", "dev")
	t.Setenv("RUNTIME_MODE", "echo")
	t.Setenv("DATABASE_PATH", filepath.Join(t.TempDir(), "test.db"))
	t.Setenv("APP_BRAND_NAME", "")
	t.Setenv("NEXT_PUBLIC_APP_BRAND_NAME", "")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load default failed: %v", err)
	}
	if cfg.AppBrandName != "TuGantry" {
		t.Fatalf("expected default AppBrandName TuGantry, got %q", cfg.AppBrandName)
	}
	srv := &Server{cfg: cfg}
	if got := srv.brandName(); got != "TuGantry" {
		t.Fatalf("expected Server.brandName TuGantry, got %q", got)
	}

	t.Setenv("APP_BRAND_NAME", "  牛派  ")
	cfgOverride, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load override failed: %v", err)
	}
	if cfgOverride.AppBrandName != "牛派" {
		t.Fatalf("expected trimmed AppBrandName 牛派, got %q", cfgOverride.AppBrandName)
	}
	srvOverride := &Server{cfg: cfgOverride}
	if got := srvOverride.brandName(); got != "牛派" {
		t.Fatalf("expected Server.brandName 牛派, got %q", got)
	}

	var nilServer *Server
	if got := nilServer.brandName(); got != "TuGantry" {
		t.Fatalf("expected nil Server.brandName fallback TuGantry, got %q", got)
	}
}
