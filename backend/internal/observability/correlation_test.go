package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestContextHandlerAddsCorrelationToJSONLog(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(ContextHandler{Handler: slog.NewJSONHandler(&output, nil)})
	ctx := WithCorrelation(context.Background(), Correlation{
		TraceID:  "0123456789abcdef0123456789abcdef",
		TaskID:   "task-1",
		RunID:    "fedcba9876543210fedcba9876543210",
		Username: "employee.one",
	})
	logger.InfoContext(ctx, "tool completed", "tool_name", "bash")

	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"trace_id":  "0123456789abcdef0123456789abcdef",
		"task_id":   "task-1",
		"run_id":    "fedcba9876543210fedcba9876543210",
		"username":  "employee.one",
		"tool_name": "bash",
	} {
		if got := record[key]; got != want {
			t.Fatalf("%s = %#v, want %q", key, got, want)
		}
	}
}

func TestValidDomainUsername(t *testing.T) {
	for _, value := range []string{"employee", "employee.one", "employee-one", "employee_one", "A1"} {
		if !ValidDomainUsername(value) {
			t.Fatalf("expected %q to be valid", value)
		}
	}
	for _, value := range []string{"", ".employee", "employee@example.com", "employee name", "员工", strings.Repeat("a", 65)} {
		if ValidDomainUsername(value) {
			t.Fatalf("expected %q to be invalid", value)
		}
	}
}

func TestValidTraceID(t *testing.T) {
	if !ValidTraceID("0123456789abcdef0123456789abcdef") {
		t.Fatal("expected lowercase 128-bit trace id to be valid")
	}
	for _, value := range []string{"", "abcd", "0123456789ABCDEF0123456789ABCDEF", "0123456789abcdef0123456789abcdeg"} {
		if ValidTraceID(value) {
			t.Fatalf("expected %q to be invalid", value)
		}
	}
}

func TestInjectHTTPPropagatesW3CTraceContext(t *testing.T) {
	shutdown, err := SetupTracing(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown(context.Background())
	traceID, _ := trace.TraceIDFromHex("0123456789abcdef0123456789abcdef")
	spanID, _ := trace.SpanIDFromHex("0123456789abcdef")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled,
	}))
	ctx = WithCorrelation(ctx, Correlation{TraceID: traceID.String(), TaskID: "task-1", RunID: "run-1"})
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://runtime.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	InjectHTTP(request)
	if got := request.Header.Get("traceparent"); got != "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01" {
		t.Fatalf("traceparent=%q", got)
	}
	if request.Header.Get(TraceHeader) != traceID.String() {
		t.Fatalf("missing legacy trace header")
	}
}
