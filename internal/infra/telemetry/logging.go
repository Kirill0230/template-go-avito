package telemetry

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"
)

type traceHandler struct{ slog.Handler }

func (h traceHandler) Handle(ctx context.Context, record slog.Record) error {
	span := trace.SpanContextFromContext(ctx)
	var traceID, spanID string
	if span.IsValid() {
		traceID, spanID = span.TraceID().String(), span.SpanID().String()
	}

	var hasTrace, hasSpan bool
	record.Attrs(func(attr slog.Attr) bool {
		hasTrace = hasTrace || attr.Key == "trace_id"
		hasSpan = hasSpan || attr.Key == "span_id"
		return true
	})
	if !hasTrace {
		record.AddAttrs(slog.String("trace_id", traceID))
	}
	if !hasSpan {
		record.AddAttrs(slog.String("span_id", spanID))
	}
	return h.Handler.Handle(ctx, record)
}

func (h traceHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return traceHandler{h.Handler.WithAttrs(attrs)}
}

func (h traceHandler) WithGroup(name string) slog.Handler {
	return traceHandler{h.Handler.WithGroup(name)}
}
