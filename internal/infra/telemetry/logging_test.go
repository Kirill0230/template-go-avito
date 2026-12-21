package telemetry

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func TestTraceHandlerWritesTraceFieldsOnce(t *testing.T) {
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	logger := slog.New(traceHandler{slog.NewJSONHandler(&out, nil)}).With("service", "trip-service")
	logger.InfoContext(t.Context(), "background")
	ctx := trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID}))
	logger.InfoContext(ctx, "request", "trace_id", traceID.String())

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected logs: %s", out.String())
	}
	for i, line := range lines {
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatal(err)
		}
		if strings.Count(line, `"trace_id":`) != 1 || strings.Count(line, `"span_id":`) != 1 {
			t.Fatalf("unexpected trace fields: %s", line)
		}
		expectedTrace, expectedSpan := "", ""
		if i == 1 {
			expectedTrace, expectedSpan = traceID.String(), spanID.String()
		}
		if fields["trace_id"] != expectedTrace || fields["span_id"] != expectedSpan || fields["service"] != "trip-service" {
			t.Fatalf("unexpected fields: %v", fields)
		}
	}
}
