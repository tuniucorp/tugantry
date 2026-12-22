package observability

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestCorrelationIDGeneratorPreservesTrustedTraceIDForRootSpan(t *testing.T) {
	const traceID = "0123456789abcdef0123456789abcdef"
	ctx := WithCorrelation(context.Background(), Correlation{TraceID: traceID})

	gotTraceID, gotSpanID := (correlationIDGenerator{}).NewIDs(ctx)
	if gotTraceID.String() != traceID {
		t.Fatalf("trace id = %q, want %q", gotTraceID.String(), traceID)
	}
	if !gotSpanID.IsValid() {
		t.Fatal("span id is invalid")
	}
}

func TestCorrelationIDGeneratorRejectsInvalidCorrelationID(t *testing.T) {
	ctx := WithCorrelation(context.Background(), Correlation{TraceID: "not-a-trace-id"})

	gotTraceID, gotSpanID := (correlationIDGenerator{}).NewIDs(ctx)
	if !gotTraceID.IsValid() || !gotSpanID.IsValid() {
		t.Fatalf("generated invalid ids: trace=%q span=%q", gotTraceID, gotSpanID)
	}
}

func TestCorrelationIDGeneratorUsesRequestedReconstructedRootSpanID(t *testing.T) {
	ctx := WithCorrelation(context.Background(), Correlation{TraceID: "0123456789abcdef0123456789abcdef"})
	ctx = context.WithValue(ctx, requestedRootSpanIDKey{}, "fedcba9876543210")

	gotTraceID, gotSpanID := (correlationIDGenerator{}).NewIDs(ctx)
	if gotTraceID.String() != "0123456789abcdef0123456789abcdef" || gotSpanID.String() != "fedcba9876543210" {
		t.Fatalf("generated trace=%q span=%q", gotTraceID, gotSpanID)
	}
}

func TestWithRemoteParentRestoresTrustedInitializationRoot(t *testing.T) {
	ctx := WithRemoteParent(context.Background(), "0123456789abcdef0123456789abcdef", "fedcba9876543210")
	parent := trace.SpanContextFromContext(ctx)
	if !parent.IsRemote() || parent.TraceID().String() != "0123456789abcdef0123456789abcdef" || parent.SpanID().String() != "fedcba9876543210" {
		t.Fatalf("parent=%v", parent)
	}
}
