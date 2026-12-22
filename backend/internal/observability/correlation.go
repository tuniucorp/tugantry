package observability

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const TraceHeader = "X-Trace-ID"
const TaskHeader = "X-TuGantry-Task-ID"
const RunHeader = "X-TuGantry-Run-ID"
const DomainUsernameHeader = "X-TuGantry-Domain-Username"

var traceIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var spanIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
var domainUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type correlationKey struct{}

type Correlation struct {
	TraceID  string
	TaskID   string
	RunID    string
	Username string
}

func NewTraceID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	return hex.EncodeToString(raw)
}

func ValidTraceID(value string) bool {
	return traceIDPattern.MatchString(value)
}

func NewSpanID() string {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	return hex.EncodeToString(raw)
}

func ValidSpanID(value string) bool {
	return spanIDPattern.MatchString(value)
}

// WithRemoteParent restores the durable parent of a browser workflow without
// trusting any browser-provided trace context.
func WithRemoteParent(ctx context.Context, traceIDValue, spanIDValue string) context.Context {
	if !ValidTraceID(traceIDValue) || !ValidSpanID(spanIDValue) {
		return ctx
	}
	traceID, traceErr := trace.TraceIDFromHex(traceIDValue)
	spanID, spanErr := trace.SpanIDFromHex(spanIDValue)
	if traceErr != nil || spanErr != nil {
		return ctx
	}
	parent := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled, Remote: true,
	})
	return trace.ContextWithRemoteSpanContext(ctx, parent)
}

func WithCorrelation(ctx context.Context, value Correlation) context.Context {
	current := FromContext(ctx)
	if value.TraceID == "" {
		value.TraceID = current.TraceID
	}
	if value.TaskID == "" {
		value.TaskID = current.TaskID
	}
	if value.RunID == "" {
		value.RunID = current.RunID
	}
	if value.Username == "" {
		value.Username = current.Username
	}
	return context.WithValue(ctx, correlationKey{}, value)
}

func FromContext(ctx context.Context) Correlation {
	value, _ := ctx.Value(correlationKey{}).(Correlation)
	return value
}

func InjectHTTP(req *http.Request) {
	value := FromContext(req.Context())
	if ValidTraceID(value.TraceID) {
		req.Header.Set(TraceHeader, value.TraceID)
	}
	if safeCorrelationID(value.TaskID) {
		req.Header.Set(TaskHeader, value.TaskID)
	}
	if safeCorrelationID(value.RunID) {
		req.Header.Set(RunHeader, value.RunID)
	}
	if ValidDomainUsername(value.Username) {
		req.Header.Set(DomainUsernameHeader, value.Username)
	}
	otel.GetTextMapPropagator().Inject(req.Context(), propagation.HeaderCarrier(req.Header))
}

func safeCorrelationID(value string) bool {
	return value != "" && len(value) <= 128 && !strings.ContainsAny(value, "\r\n\x00")
}

func ValidDomainUsername(value string) bool {
	return domainUsernamePattern.MatchString(value)
}

// ContextHandler adds non-authoritative correlation identifiers to every log
// record emitted with a context. Authorization must never depend on these IDs.
type ContextHandler struct {
	slog.Handler
}

func (h ContextHandler) Handle(ctx context.Context, record slog.Record) error {
	value := FromContext(ctx)
	if value.TraceID != "" {
		record.AddAttrs(slog.String("trace_id", value.TraceID))
	}
	if value.TaskID != "" {
		record.AddAttrs(slog.String("task_id", value.TaskID))
	}
	if value.RunID != "" {
		record.AddAttrs(slog.String("run_id", value.RunID))
	}
	if ValidDomainUsername(value.Username) {
		record.AddAttrs(slog.String("username", value.Username))
	}
	return h.Handler.Handle(ctx, record)
}

func (h ContextHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return ContextHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h ContextHandler) WithGroup(name string) slog.Handler {
	return ContextHandler{Handler: h.Handler.WithGroup(name)}
}
