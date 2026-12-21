package telemetry

import (
	"context"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestActiveTripsGaugeReadsCurrentValue(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.WithoutCancel(t.Context())) })

	var count int64 = 3
	registration, err := ObserveActiveTrips(provider.Meter("test"), func(context.Context) (int64, error) {
		return count, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registration.Unregister() })

	for _, expected := range []int64{3, 5} {
		count = expected
		var resource metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &resource); err != nil {
			t.Fatal(err)
		}
		result := resource.ScopeMetrics[0].Metrics[0]
		gauge, ok := result.Data.(metricdata.Gauge[int64])
		if !ok || result.Name != "tripgo.trips.active" || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value != expected {
			t.Fatalf("unexpected gauge: %+v", result)
		}
	}
}
