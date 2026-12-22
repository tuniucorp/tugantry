package storagecontroller

import (
	"context"
	"log/slog"
	"time"
)

// A bounded keyset page prevents cold employees from disappearing from retention
// scans and prevents a large history from monopolizing snapshot creation scans.
func (c *Controller) cleanupSnapshotPage(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	names, err := c.store.RuntimeSnapshotOwners(ctx, c.cleanupCursor, 25)
	if err != nil {
		slog.Warn("runtime snapshot retention inventory failed")
		return
	}
	processed, failed, busy := 0, 0, 0
	for _, name := range names {
		if ctx.Err() != nil {
			break
		}
		c.cleanupCursor = name
		if !c.runtimeAllowed(name) {
			continue
		}
		// Shared with archive selection and employee activation. The operation
		// deadline is shorter than the lease; a failed holder is retried next pass.
		lock := name + "/engine"
		leaseCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		holder, err := c.store.AcquireControlLease(leaseCtx, lock, 2*time.Minute)
		stop()
		if err != nil {
			busy++
			continue
		}
		err = c.cleanupSnapshots(ctx, name)
		releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		releaseErr := c.store.ReleaseControlLease(releaseCtx, lock, holder)
		releaseCancel()
		processed++
		if err != nil || releaseErr != nil {
			failed++
		}
	}
	if len(names) < 25 && ctx.Err() == nil {
		c.cleanupCursor = ""
	}
	slog.Info("runtime snapshot retention summary", "candidates", len(names), "processed", processed, "failed", failed, "busy", busy, "deadline_exceeded", ctx.Err() != nil)
}
