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
	"go.uber.org/mock/gomock"

	"github.com/Kirill0230/template-go-avito/internal/model"
)

func testMetrics(t *testing.T) metrics {
	t.Helper()
	m, err := newMetrics(noop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTripCompletedRecord(t *testing.T) {
	writer := NewMockrecordProducer(gomock.NewController(t))
	var record *kgo.Record
	writer.EXPECT().ProduceSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, records ...*kgo.Record) kgo.ProduceResults {
			record = records[0]
			return kgo.ProduceResults{{Record: record}}
		},
	)
	p := &Producer{timeout: time.Second, client: writer, topic: "trip.events.v1", metrics: testMetrics(t), logger: slog.New(slog.DiscardHandler)}
	start := time.Now().Add(-time.Hour)
	end := time.Now()
	trip := model.Trip{Id: uuid.New(), DriverId: uuid.New(), UserId: uuid.New(), Price: 1450, StartedAt: &start, FinishedAt: &end}
	p.PublishCompleted(t.Context(), trip)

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

func TestDLQPreservesRecordAndRequiresAcknowledgement(t *testing.T) {
	ctrl := gomock.NewController(t)
	writer, handler := NewMockrecordProducer(ctrl), NewMockcommandHandler(ctrl)
	consumer := &Consumer{
		requestTimeout: time.Second, commandTimeout: time.Second, writer: writer, handler: handler, dlq: "trip.commands.v1.dlq",
		metrics: testMetrics(t), logger: slog.New(slog.DiscardHandler),
	}
	original := &kgo.Record{
		Topic: "trip.commands.v1", Partition: 2, Offset: 18,
		Key: []byte("driver"), Value: []byte("{"), Headers: []kgo.RecordHeader{header("custom", "original")},
	}
	handler.EXPECT().Handle(gomock.Any(), original.Value).Return(false, errors.New("invalid data")).Times(2)
	writer.EXPECT().ProduceSync(gomock.Any(), gomock.Any()).Return(kgo.ProduceResults{{Err: errors.New("broker unavailable")}})
	if consumer.processRecord(t.Context(), original) {
		t.Fatal("message was acknowledged despite failed DLQ write")
	}
	var record *kgo.Record
	writer.EXPECT().ProduceSync(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, records ...*kgo.Record) kgo.ProduceResults {
			record = records[0]
			return kgo.ProduceResults{{Record: record}}
		},
	)
	if !consumer.processRecord(t.Context(), original) {
		t.Fatal("message was not acknowledged after DLQ write")
	}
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
