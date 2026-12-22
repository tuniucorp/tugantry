package observability

import (
	"context"
	"encoding/binary"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
)

const instrumentationName = "tugantry/backend"

// SetupTracing configures best-effort OTLP tracing. An absent endpoint or an
// explicitly disabled SDK keeps local development on the no-op provider.
func SetupTracing(ctx context.Context, serviceName string) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	if tracingDisabled() {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	res, err := resource.New(ctx,
		resource.WithFromEnv(),
		resource.WithTelemetrySDK(),
		resource.WithAttributes(semconv.ServiceName(serviceName)),
	)
	if err != nil {
		return nil, err
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithIDGenerator(correlationIDGenerator{}),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
		sdktrace.WithBatcher(exporter,
			sdktrace.WithMaxQueueSize(2048),
			sdktrace.WithMaxExportBatchSize(512),
			sdktrace.WithBatchTimeout(5*time.Second),
		),
	)
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

func tracingDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED"))) {
	case "1", "true", "yes":
		return true
	}
	return strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")) == "" &&
		strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) == ""
}

// StartSpan uses the configured ID generator to preserve the existing
// TuGantry 128-bit trace ID for a root span. This keeps Loki trace_id and
// Tempo trace IDs identical without creating a synthetic parent span.
func StartSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return startSpan(ctx, name, time.Time{}, attrs...)
}

// StartSpanAt creates a span whose start time comes from durable workflow
// state. It is used for browser workflows that cross HTTP requests and Backend
// replicas, where keeping an in-memory span open would be incorrect.
func StartSpanAt(ctx context.Context, name string, startedAt time.Time, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return startSpan(ctx, name, startedAt, attrs...)
}

type requestedRootSpanIDKey struct{}

// StartReconstructedRoot emits the durable root after a cross-request browser
// workflow finishes. Child spans may already have been exported with this
// root's trusted remote parent; Tempo assembles the tree once the root arrives.
func StartReconstructedRoot(ctx context.Context, name, traceIDValue, spanIDValue string, startedAt time.Time, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	ctx = WithCorrelation(ctx, Correlation{TraceID: traceIDValue})
	ctx = context.WithValue(ctx, requestedRootSpanIDKey{}, spanIDValue)
	options := []trace.SpanStartOption{trace.WithNewRoot(), trace.WithAttributes(attrs...)}
	if !startedAt.IsZero() {
		options = append(options, trace.WithTimestamp(startedAt))
	}
	return otel.Tracer(instrumentationName).Start(ctx, name, options...)
}

func startSpan(ctx context.Context, name string, startedAt time.Time, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	correlation := FromContext(ctx)
	if correlation.TaskID != "" {
		attrs = append(attrs, attribute.String("tugantry.task_id", correlation.TaskID))
	}
	if correlation.RunID != "" {
		attrs = append(attrs, attribute.String("tugantry.run_id", correlation.RunID))
	}
	options := []trace.SpanStartOption{trace.WithAttributes(attrs...)}
	if !startedAt.IsZero() {
		options = append(options, trace.WithTimestamp(startedAt))
	}
	return otel.Tracer(instrumentationName).Start(ctx, name, options...)
}

type correlationIDGenerator struct{}

func (correlationIDGenerator) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	if correlation := FromContext(ctx); ValidTraceID(correlation.TraceID) {
		if traceID, err := trace.TraceIDFromHex(correlation.TraceID); err == nil && traceID.IsValid() {
			if requested, _ := ctx.Value(requestedRootSpanIDKey{}).(string); ValidSpanID(requested) {
				if spanID, spanErr := trace.SpanIDFromHex(requested); spanErr == nil && spanID.IsValid() {
					return traceID, spanID
				}
			}
			return traceID, newSpanID()
		}
	}
	return newTraceID(), newSpanID()
}

func (correlationIDGenerator) NewSpanID(context.Context, trace.TraceID) trace.SpanID {
	return newSpanID()
}

func newTraceID() trace.TraceID {
	var id trace.TraceID
	for !id.IsValid() {
		binary.NativeEndian.PutUint64(id[:8], rand.Uint64())
		binary.NativeEndian.PutUint64(id[8:], rand.Uint64())
	}
	return id
}

func newSpanID() trace.SpanID {
	var id trace.SpanID
	for !id.IsValid() {
		binary.NativeEndian.PutUint64(id[:], rand.Uint64())
	}
	return id
}

func EndSpan(span trace.Span, err error) {
	if err != nil {
		errorType := safeSpanError(err)
		span.SetAttributes(attribute.String("error.type", errorType))
		span.SetStatus(codes.Error, errorType)
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.End()
}

func safeSpanError(err error) string {
	if err == nil {
		return ""
	}
	// Error strings can embed URLs or downstream payloads. The concrete type is
	// sufficient for trace diagnosis; full safe diagnostics remain in logs.
	return reflect.TypeOf(err).String()
}
