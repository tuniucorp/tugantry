package workspace

import (
	"context"
	"testing"
)

func TestMiniMaxUsageAggregatesOnlyExecutedOwnerOperations(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	create := func(owner, task, operation, payload, status, resultJSON string) {
		t.Helper()
		created, createErr := store.CreateIntegrationOperation(ctx, IntegrationOperation{
			Owner: owner, ActorUsername: "alice", TaskID: task, ProjectID: "project", PreparedRunID: "prepare-" + task,
			Provider: "minimax", Operation: operation, Risk: "write", InputDigest: "digest-" + task,
			PayloadJSON: payload, SanitizedPreview: "safe preview", CredentialVersion: "v1",
		})
		if createErr != nil {
			t.Fatal(createErr)
		}
		if status != "pending" {
			if updateErr := store.UpdateIntegrationOperation(ctx, created, status, "", resultJSON, ""); updateErr != nil {
				t.Fatal(updateErr)
			}
		}
	}

	create("employee", "image", "image.generate", `{"prompt":"private","count":2}`, "success", `{"imageCount":2,"billingEstimate":{"version":"minimax-public-paygo-cn-2026-08-24","currency":"CNY","amountMilli":50}}`)
	create("employee", "video-2k", "video.generate", `{"prompt":"private","duration":5,"resolution":"2K"}`, "success", `{"usage":{"inputSeconds":0,"outputSeconds":5,"inputImageCount":0,"totalTokens":273890,"promptTokens":13500,"completionTokens":260390},"billingEstimate":{"version":"minimax-public-paygo-cn-2026-08-24","currency":"CNY","amountMilli":4000}}`)
	create("employee", "video-768", "video.generate", `{"prompt":"private","duration":7,"resolution":"768P"}`, "accepted", `{}`)
	create("employee", "failed", "video.generate", `{"prompt":"private","duration":4,"resolution":"2K"}`, "failed", `{}`)
	create("employee", "historical-image", "image.generate", `{"prompt":"private","count":1}`, "success", `{"imageCount":1}`)
	create("employee", "historical-video", "video.generate", `{"prompt":"private","duration":6,"resolution":"768P"}`, "success", `{"status":"succeeded","resolution":"768P"}`)
	create("employee", "not-confirmed", "image.generate", `{"prompt":"private","count":4}`, "pending", `{}`)
	create("other", "other-owner", "image.generate", `{"prompt":"private","count":3}`, "success", `{"imageCount":3,"billingEstimate":{"version":"minimax-public-paygo-cn-2026-08-24","currency":"CNY","amountMilli":75}}`)

	usage, err := store.MiniMaxUsage(ctx, "employee")
	if err != nil {
		t.Fatal(err)
	}
	if !usage.Available || len(usage.Daily) != miniMaxUsageDays {
		t.Fatalf("usage availability=%v daily=%d", usage.Available, len(usage.Daily))
	}
	want := MiniMaxUsageMetrics{
		Requests: 6, ImageRequests: 2, RequestedImages: 3, VideoRequests: 4,
		VideoSeconds: 22, Video2KSeconds: 9, Video768Seconds: 13,
		SuccessfulImages: 3, UsageReportedVideos: 1, ActualOutputVideoSeconds: 5,
		TotalTokens: 273890, PromptTokens: 13500, CompletionTokens: 260390,
		PricedRequests: 4, BackfilledPricedRequests: 2, EstimatedCostMilliCNY: 7075,
		Succeeded: 4, InProgress: 1, Failed: 1,
	}
	if usage.Total != want {
		t.Fatalf("total=%+v want=%+v", usage.Total, want)
	}
	if usage.Daily[len(usage.Daily)-1].MiniMaxUsageMetrics != want {
		t.Fatalf("today=%+v want=%+v", usage.Daily[len(usage.Daily)-1], want)
	}
}

func TestMiniMaxUsageRequiresOwner(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err = store.MiniMaxUsage(context.Background(), " "); err == nil {
		t.Fatal("empty owner was accepted")
	}
}
