package runtime

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"tugantry/backend/internal/observability"
)

var ErrAttachmentRuntimeNotReady = errors.New("attachment runtime not ready")

type attachmentQueryKey struct{}

// AttachmentQuery holds one Backend-only budget. It never comes from headers.
type AttachmentQuery struct {
	work          context.Context
	cancelWork    context.CancelFunc
	cleanup       context.Context
	cancelCleanup context.CancelFunc
	stopWatch     func() bool
	grace         time.Duration
	mu            sync.Mutex
	timer         *time.Timer
	closed        bool
}

func NewAttachmentQuery(parent context.Context) (context.Context, *AttachmentQuery) {
	return newAttachmentQuery(parent, 2500*time.Millisecond, 3*time.Second, 500*time.Millisecond)
}

func newAttachmentQuery(parent context.Context, work, total, grace time.Duration) (context.Context, *AttachmentQuery) {
	q := &AttachmentQuery{grace: grace}
	q.cleanup, q.cancelCleanup = context.WithTimeout(context.WithoutCancel(parent), total)
	q.work, q.cancelWork = context.WithTimeout(context.WithValue(parent, attachmentQueryKey{}, q), work)
	q.stopWatch = context.AfterFunc(q.work, q.limitCleanup)
	return q.work, q
}

func (q *AttachmentQuery) limitCleanup() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed && q.timer == nil {
		q.timer = time.AfterFunc(q.grace, q.cancelCleanup)
	}
}

func (q *AttachmentQuery) Finish() { q.cancelWork(); q.limitCleanup() }
func (q *AttachmentQuery) Close() {
	q.mu.Lock()
	q.closed = true
	if q.timer != nil {
		q.timer.Stop()
	}
	q.mu.Unlock()
	q.stopWatch()
	q.cancelWork()
	q.cancelCleanup()
}

func IsAttachmentQuery(ctx context.Context) bool {
	_, ok := ctx.Value(attachmentQueryKey{}).(*AttachmentQuery)
	return ok
}

// CleanupContext retains the absolute request deadline across nested releases.
// Once work is cancelled, every release also shares the same short grace.
func CleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if q, ok := ctx.Value(attachmentQueryKey{}).(*AttachmentQuery); ok {
		if q.work.Err() != nil {
			q.limitCleanup()
		}
		return context.WithTimeout(q.cleanup, q.grace)
	}
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

func cleanupRuntimeLease(ctx context.Context, kind string, release func(context.Context) error) {
	cleanup, cancel := CleanupContext(ctx)
	defer cancel()
	end := func(error) {}
	if IsAttachmentQuery(ctx) {
		cleanup, end = observability.StartStage(cleanup, "cleanup", "resource_kind", kind)
	}
	err := release(cleanup)
	end(err)
	if err != nil {
		reason := "cleanup_failed"
		if errors.Is(err, context.DeadlineExceeded) || cleanup.Err() != nil {
			reason = "cleanup_timeout"
		}
		slog.WarnContext(ctx, "runtime lease cleanup incomplete", "reason", reason, "resource_kind", kind)
	}
}
