package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

type fakeProducer struct {
	record *kgo.Record
	err    error
}

func (f *fakeProducer) ProduceSync(_ context.Context, records ...*kgo.Record) kgo.ProduceResults {
	f.record = records[0]
	return kgo.ProduceResults{{Record: f.record, Err: f.err}}
}

func testMetrics(t *testing.T) metrics {
	t.Helper()
	m, err := newMetrics(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTripCompletedRecord(t *testing.T) {
	fake := &fakeProducer{}
	p := &Producer{client: fake, topic: "trip.events.v1", metrics: testMetrics(t), logger: slog.New(slog.DiscardHandler)}
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	trip := model.Trip{Id: uuid.New(), DriverId: uuid.New(), UserId: uuid.New(), Price: 1450, StartedAt: &start, FinishedAt: &end}
	p.PublishCompleted(t.Context(), trip)

	record := fake.record
	if record == nil {
		t.Fatal("event was not published")
	}
	var body tripCompletedEvent
	if err := json.Unmarshal(record.Value, &body); err != nil {
		t.Fatal(err)
	}
	if body.EventID == uuid.Nil || body.EventType != tripCompleted || body.TripID != trip.Id ||
		body.DriverID != trip.DriverId || body.UserID != trip.UserId || body.Price != 1450 ||
		!body.StartedAt.Equal(start) || !body.FinishedAt.Equal(end) || body.OccurredAt.Before(end) {
		t.Fatalf("unexpected event: %+v", body)
	}
	headers := recordCarrier{record}
	if record.Topic != p.topic || string(record.Key) != trip.Id.String() ||
		headers.Get("event_type") != tripCompleted || headers.Get("event_id") != body.EventID.String() ||
		headers.Get("content-type") != "application/json" {
		t.Fatalf("unexpected Kafka record: %+v", record)
	}
}

type badCommand struct{}

func (badCommand) Handle(context.Context, []byte) (bool, error) {
	return false, errors.New("invalid data")
}

func TestDLQPreservesRecordAndRequiresAcknowledgement(t *testing.T) {
	writer := &fakeProducer{err: errors.New("broker unavailable")}
	consumer := &Consumer{
		writer: writer, handler: badCommand{}, dlq: "trip.commands.v1.dlq",
		metrics: testMetrics(t), logger: slog.New(slog.DiscardHandler),
	}
	original := &kgo.Record{
		Topic: "trip.commands.v1", Partition: 2, Offset: 18,
		Key: []byte("driver"), Value: []byte("{"), Headers: []kgo.RecordHeader{header("custom", "original")},
	}
	if consumer.processRecord(t.Context(), original) {
		t.Fatal("message was acknowledged despite failed DLQ write")
	}
	writer.err = nil
	if !consumer.processRecord(t.Context(), original) {
		t.Fatal("message was not acknowledged after DLQ write")
	}
	record := writer.record
	if record.Topic != consumer.dlq || string(record.Key) != string(original.Key) || string(record.Value) != string(original.Value) {
		t.Fatalf("DLQ record changed original payload: %+v", record)
	}
	headers := recordCarrier{record}
	for key, expected := range map[string]string{
		"custom": "original", "dlq.reason": "processing_error", "dlq.error": "invalid data",
		"dlq.original_topic": original.Topic, "dlq.original_partition": "2", "dlq.original_offset": "18",
	} {
		if headers.Get(key) != expected {
			t.Errorf("%s = %q, want %q", key, headers.Get(key), expected)
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, headers.Get("dlq.occurred_at")); err != nil {
		t.Fatal(err)
	}
}
