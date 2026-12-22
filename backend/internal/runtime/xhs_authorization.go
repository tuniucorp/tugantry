package runtime

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"

	"tugantry/backend/internal/xhsworker"
)

func logXiaohongshuSave(ctx context.Context, principal, attemptID, event string) {
	if !xhsworker.ValidAttemptID(attemptID) {
		attemptID = ""
	}
	digest := sha256.Sum256([]byte(principal))
	// Do not log the Secret, bundle, or underlying storage/HTTP error message.
	slog.InfoContext(ctx, event, "event", event, "attemptId", attemptID, "resource_key_hash", fmt.Sprintf("%x", digest[:12]))
}
