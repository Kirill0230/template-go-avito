package kafka

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

type metrics struct {
	publishDuration metric.Float64Histogram
	published       metric.Int64Counter
	consumed        metric.Int64Counter
	lag             metric.Int64Gauge
}

func newMetrics(meter metric.Meter) (metrics, error) {
	var m metrics
	var err error
	m.publishDuration, err = meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return m, fmt.Errorf("create publish duration: %w", err)
	}
	m.published, err = meter.Int64Counter("tripgo.events.published")
	if err != nil {
		return m, fmt.Errorf("create published counter: %w", err)
	}
	m.consumed, err = meter.Int64Counter("tripgo.commands.consumed")
	if err != nil {
		return m, fmt.Errorf("create consumed counter: %w", err)
	}
	m.lag, err = meter.Int64Gauge("tripgo.consumer.lag")
	if err != nil {
		return m, fmt.Errorf("create lag gauge: %w", err)
	}
	return m, nil
}
