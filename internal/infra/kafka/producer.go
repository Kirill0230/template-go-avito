package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/Kirill0230/template-go-avito/internal/infra/resilience"
	"github.com/Kirill0230/template-go-avito/internal/model"
)

const (
	tripCompleted = "trip.completed"
	resultOK      = "ok"
)

type Producer struct {
	retry   resilience.Retry
	timeout time.Duration
	client  recordProducer
	topic   string
	metrics metrics
	logger  *slog.Logger
}

type boundedWriter struct {
	client *kgo.Client
}

func (w boundedWriter) ProduceSync(ctx context.Context, records ...*kgo.Record) kgo.ProduceResults {
	results := make(chan kgo.ProduceResult, len(records))
	for _, record := range records {
		w.client.Produce(ctx, record, func(record *kgo.Record, err error) {
			results <- kgo.ProduceResult{Record: record, Err: err}
		})
	}
	acknowledged := make(kgo.ProduceResults, 0, len(records))
	for range records {
		select {
		case result := <-results:
			acknowledged = append(acknowledged, result)
		case <-ctx.Done():
			return kgo.ProduceResults{{Err: ctx.Err()}}
		}
	}
	return acknowledged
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
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	ctx, span := otel.Tracer("tripgo/kafka").Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(attribute.String("messaging.destination.name", p.topic)))
	defer span.End()

	result := resultOK
	err := p.publishCompleted(ctx, trip)
	if err != nil {
		result = "error"
		span.RecordError(err)
		p.logger.ErrorContext(ctx, "publish trip completion failed", "trip_id", trip.Id, "error", err)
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

	return publish(ctx, p.client, p.metrics, p.retry, record)
}

func publish(ctx context.Context, client recordProducer, m metrics, retry resilience.Retry, record *kgo.Record) error {
	start := time.Now()
	err := retry.Do(ctx, kafkaRetry, func(ctx context.Context) error {
		attempt := *record
		return client.ProduceSync(ctx, &attempt).FirstErr()
	})
	m.publishDuration.Record(ctx, time.Since(start).Seconds(),
		metric.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	return err
}

func kafkaRetry(err error) resilience.Decision {
	var network net.Error
	return resilience.Decision{Retry: kerr.IsRetriable(err) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, kgo.ErrRecordTimeout) ||
		errors.Is(err, kgo.ErrRecordRetries) ||
		(errors.As(err, &network) && network.Timeout())}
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
