package workspace

import (
	"testing"
	"time"
)

func TestAttachmentQueueRetentionAndRecovery(t *testing.T) {
	for _, code := range []string{"attachment_policy_unconfirmed", "invalid_attachment", "model_image_input_unsupported", "attachments_unavailable"} {
		t.Run(code, func(t *testing.T) {
			store, ctx := newTaskTurnQueueStore(t)
			queued, err := store.EnqueueTaskTurn(ctx, TaskTurnQueueItem{TaskID: "task", Owner: "owner", ActorResource: "owner", ActorSubject: "subject", ExecutionProfile: "owner_normal", Source: "manual", Message: "preserve this", AttachmentIDs: []string{"attachment"}})
			if err != nil {
				t.Fatal(err)
			}
			if used, err := store.AttachmentReferenced(ctx, "task", "attachment"); err != nil || !used {
				t.Fatal("queued reference not retained", err)
			}
			claimed, err := store.ClaimTaskTurn(ctx, "worker", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.FinishTaskTurn(ctx, claimed.ID, "failed", code); err != nil {
				t.Fatal(err)
			}
			items, err := store.RecoverableAttachmentTurns(ctx, "task")
			if err != nil || len(items) != 1 || items[0].ID != queued.ID || items[0].AttachmentIDs[0] != "attachment" || items[0].Message != "preserve this" {
				t.Fatalf("recovery=%+v err=%v", items, err)
			}
			if used, _ := store.AttachmentReferenced(ctx, "task", "attachment"); !used {
				t.Fatal("failed input lost reference")
			}
			if err := store.CancelTaskTurnQueueItem(ctx, "task", queued.ID, "stranger", false); err == nil {
				t.Fatal("another actor dismissed the request")
			}
			if err := store.CancelTaskTurnQueueItem(ctx, "task", queued.ID, "subject", false); err != nil {
				t.Fatal(err)
			}
			if used, err := store.AttachmentReferenced(ctx, "task", "attachment"); err != nil || used {
				t.Fatal("canceled reference retained", err)
			}
			items, _ = store.RecoverableAttachmentTurns(ctx, "task")
			if len(items) != 0 {
				t.Fatal("canceled recovery still shown")
			}
		})
	}
}
