package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/storagecontroller"
	"tugantry/backend/internal/workspace"
)

func main() {
	slog.SetDefault(slog.New(observability.ContextHandler{Handler: slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})}))
	if !envBool("RUNTIME_STORAGE_LIFECYCLE_ENABLED") {
		slog.Info("runtime storage lifecycle is disabled")
		return
	}
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		slog.Error("DATABASE_URL is required")
		os.Exit(1)
	}
	store, err := workspace.Open(databaseURL)
	if err != nil {
		slog.Error("open storage lifecycle database", "error", err)
		os.Exit(1)
	}
	defer store.Close()
	controller, err := storagecontroller.NewInCluster(storagecontroller.Config{
		Namespace: env("KUBERNETES_NAMESPACE", "tugantry"), SnapshotClass: env("RUNTIME_SNAPSHOT_CLASS", "tugantry-ebs-snapshots"),
		RuntimeAllowlist:  envList("RUNTIME_STORAGE_RUNTIME_ALLOWLIST"),
		AllowedCSIDrivers: envList("RUNTIME_STORAGE_CSI_DRIVERS"),
		SnapshotWindow:    env("RUNTIME_SNAPSHOT_WINDOW", "03:00-04:00"), SnapshotSpread: envDuration("RUNTIME_SNAPSHOT_SPREAD", 50*time.Minute),
		ScanInterval:   envDuration("RUNTIME_STORAGE_SCAN_INTERVAL", time.Minute),
		MaxConcurrency: envInt("RUNTIME_STORAGE_MAX_CONCURRENCY", 8),
		ColdAfter:      envDuration("RUNTIME_STORAGE_COLD_AFTER", 7*24*time.Hour), DeleteEnabled: envBool("RUNTIME_STORAGE_DELETE_ENABLED"),
	}, store)
	if err != nil {
		slog.Error("initialize runtime storage controller", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	slog.Info("runtime storage controller started")
	controller.Run(ctx)
}

func env(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
func envBool(name string) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	return value == "1" || value == "true" || value == "yes"
}
func envList(name string) []string {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return nil
	}
	items := strings.Split(value, ",")
	result := make([]string, 0, len(items))
	for _, item := range items {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}
func envDuration(name string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		slog.Error("invalid duration", "name", name)
		os.Exit(1)
	}
	return parsed
}

func envInt(name string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		slog.Error("invalid integer", "name", name)
		os.Exit(1)
	}
	return parsed
}
