package observability

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/codes"
)

// StartStage accepts only platform-controlled names and fields, never user
// content or raw errors. Logs remain useful when the tracing SDK is disabled.
func StartStage(ctx context.Context, name string, fields ...any) (context.Context, func(error)) {
	ctx, span := StartSpan(ctx, "tugantry."+name)
	started := time.Now()
	attrs := append([]any{"stage", name}, fields...)
	slog.InfoContext(ctx, "request stage started", attrs...)
	var once sync.Once
	return ctx, func(err error) {
		once.Do(func() {
			reason := "ok"
			if errors.Is(err, context.Canceled) {
				reason = "cancelled"
			} else if errors.Is(err, context.DeadlineExceeded) {
				reason = "timeout"
			} else if err != nil {
				reason = "unavailable"
			}
			if err != nil {
				span.SetStatus(codes.Error, reason)
			}
			slog.InfoContext(ctx, "request stage finished", append(attrs, "duration_ms", time.Since(started).Milliseconds(), "reason", reason)...)
			span.End()
		})
	}
}
