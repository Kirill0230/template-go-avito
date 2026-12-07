package kafka

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/Kirill0230/template-go-avito/internal/infra/telemetry"
	"github.com/Kirill0230/template-go-avito/internal/model"
)

const (
	tripCompleted = "trip.completed"
	brokerTimeout = 2 * time.Second
	resultOK      = "ok"
)

type recordProducer interface {
	ProduceSync(context.Context, ...*kgo.Record) kgo.ProduceResults
}

type Producer struct {
	client  recordProducer
	topic   string
	metrics metrics
	logger  *slog.Logger
}

type tripCompletedEvent struct {
	EventID    uuid.UUID `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     uuid.UUID `json:"trip_id"`
	UserID     uuid.UUID `json:"user_id"`
	DriverID   uuid.UUID `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

func (p *Producer) PublishCompleted(ctx context.Context, trip model.Trip) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), brokerTimeout)
	defer cancel()
	ctx, span := otel.Tracer("tripgo/kafka").Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(attribute.String("messaging.destination.name", p.topic)))
	defer span.End()

	result := resultOK
	err := p.publishCompleted(ctx, trip)
	if err != nil {
		result = "error"
		span.RecordError(err)
		telemetry.WithTrace(ctx, p.logger).ErrorContext(ctx, "publish trip completion failed", "trip_id", trip.Id, "error", err)
	}
	p.metrics.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", tripCompleted), attribute.String("result", result)))
}

func (p *Producer) publishCompleted(ctx context.Context, trip model.Trip) error {
	if trip.StartedAt == nil || trip.FinishedAt == nil {
		return fmt.Errorf("completed trip missing timestamps")
	}
	event := tripCompletedEvent{
		EventID: uuid.New(), EventType: tripCompleted, TripID: trip.Id, UserID: trip.UserId, DriverID: trip.DriverId,
		Price: trip.Price, StartedAt: trip.StartedAt.UTC(), FinishedAt: trip.FinishedAt.UTC(), OccurredAt: time.Now().UTC(),
	}
	body, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal trip completed event: %w", err)
	}
	record := &kgo.Record{Topic: p.topic, Key: []byte(trip.Id.String()), Value: body, Headers: []kgo.RecordHeader{
		header("event_type", event.EventType), header("event_id", event.EventID.String()), header("content-type", "application/json"),
	}}
	otel.GetTextMapPropagator().Inject(ctx, recordCarrier{record})

	return publish(ctx, p.client, p.metrics, record)
}

func publish(ctx context.Context, client recordProducer, m metrics, record *kgo.Record) error {
	start := time.Now()
	err := client.ProduceSync(ctx, record).FirstErr()
	m.publishDuration.Record(ctx, time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	return err
}

func header(key, value string) kgo.RecordHeader {
	return kgo.RecordHeader{Key: key, Value: []byte(value)}
}

type recordCarrier struct{ record *kgo.Record }

func (c recordCarrier) Get(key string) string {
	for _, h := range c.record.Headers {
		if strings.EqualFold(h.Key, key) {
			return string(h.Value)
		}
	}
	return ""
}

func (c recordCarrier) Set(key, value string) {
	for index, h := range c.record.Headers {
		if strings.EqualFold(h.Key, key) {
			c.record.Headers[index] = header(key, value)
			return
		}
	}
	c.record.Headers = append(c.record.Headers, header(key, value))
}

func (c recordCarrier) Keys() []string {
	keys := make([]string, 0, len(c.record.Headers))
	for _, h := range c.record.Headers {
		keys = append(keys, h.Key)
	}
	return keys
}
