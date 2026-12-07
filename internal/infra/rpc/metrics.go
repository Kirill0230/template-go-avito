package rpc

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc/status"
)

type Duration struct {
	histogram metric.Float64Histogram
}

func NewDuration(meter metric.Meter, name string) (Duration, error) {
	histogram, err := meter.Float64Histogram(name, metric.WithUnit("s"))
	if err != nil {
		return Duration{}, fmt.Errorf("create %s: %w", name, err)
	}
	return Duration{histogram: histogram}, nil
}

func (d Duration) Record(ctx context.Context, method string, start time.Time, err error) {
	d.histogram.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(
		attribute.String("rpc.method", method),
		attribute.Int("rpc.grpc.status_code", int(status.Code(err))),
	))
}
