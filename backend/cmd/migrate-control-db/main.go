package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"time"

	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/workspace"
)

func main() {
	slog.SetDefault(slog.New(observability.ContextHandler{
		Handler: slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}),
	}))
	source := strings.TrimSpace(os.Getenv("SQLITE_SOURCE_PATH"))
	target := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if source == "" || target == "" {
		slog.Error("SQLITE_SOURCE_PATH and DATABASE_URL are required")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	result, err := workspace.MigrateSQLiteControlData(ctx, source, target)
	if err != nil {
		slog.Error("control database migration failed", "error", err)
		os.Exit(1)
	}
	// The result contains only counts and a source checksum, never credentials
	// or business row contents.
	_ = json.NewEncoder(os.Stdout).Encode(result)
}
