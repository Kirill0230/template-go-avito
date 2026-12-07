package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/Kirill0230/template-go-avito/internal/config"
	"github.com/Kirill0230/template-go-avito/internal/consumer/tripcommands"
	domain "github.com/Kirill0230/template-go-avito/internal/domain/trip"
	"github.com/Kirill0230/template-go-avito/internal/infra/telemetry"
)

const (
	resultDuplicate  = "duplicate"
	resultDLQ        = "dlq"
	partitionWorkers = 4
	pollLimit        = 32
	lagInterval      = 5 * time.Second
)

type commandHandler interface {
	Handle(context.Context, []byte) (bool, error)
}

type Consumer struct {
	reader  *kgo.Client
	writer  recordProducer
	admin   *kadm.Client
	handler commandHandler
	logger  *slog.Logger
	metrics metrics
	topic   string
	dlq     string
	group   string
}

type Clients struct {
	Producer *Producer
	Consumer *Consumer
	writer   *kgo.Client
}

func New(cfg config.BrokerConfig, handler commandHandler, meter metric.Meter, logger *slog.Logger) (*Clients, error) {
	m, err := newMetrics(meter)
	if err != nil {
		return nil, err
	}
	writer, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.RecordDeliveryTimeout(brokerTimeout))
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	reader, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumerGroup(cfg.Group), kgo.ConsumeTopics(cfg.CommandsTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(),
	)
	if err != nil {
		writer.Close()
		return nil, fmt.Errorf("create Kafka consumer: %w", err)
	}
	return &Clients{
		writer:   writer,
		Producer: &Producer{client: writer, topic: cfg.EventsTopic, metrics: m, logger: logger},
		Consumer: &Consumer{
			reader: reader, writer: writer, admin: kadm.NewClient(writer), handler: handler,
			logger: logger, metrics: m, topic: cfg.CommandsTopic, dlq: cfg.DLQTopic, group: cfg.Group,
		},
	}, nil
}

func (c *Clients) Close(ctx context.Context) error {
	c.Consumer.reader.AllowRebalance()
	err := c.Consumer.reader.LeaveGroupContext(ctx)
	c.Consumer.reader.Close()
	c.writer.Close()
	if err != nil {
		return fmt.Errorf("leave Kafka consumer group: %w", err)
	}
	return nil
}

// Run stops fetching on cancellation. In-flight records and offset commits
// use their own deadlines so they can finish during shutdown.
func (c *Consumer) Run(ctx, drainCtx context.Context) {
	lagCtx, stopLag := context.WithCancel(ctx)
	var lag sync.WaitGroup
	lag.Go(func() { c.reportLag(lagCtx) })
	defer func() {
		stopLag()
		lag.Wait()
	}()

	for ctx.Err() == nil {
		records := c.reader.PollRecords(ctx, pollLimit)
		if records.IsClientClosed() {
			return
		}
		for _, fetchErr := range records.Errors() {
			if ctx.Err() == nil {
				c.logger.WarnContext(ctx, "Kafka fetch failed", "topic", fetchErr.Topic, "partition", fetchErr.Partition, "error", fetchErr.Err)
			}
		}

		failed := c.processBatch(ctx, drainCtx, records)
		c.reader.AllowRebalance()
		if failed {
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
}

type partitionProgress struct {
	first   *kgo.Record
	success *kgo.Record
	pending *kgo.Record
}

func (c *Consumer) processBatch(ctx, drainCtx context.Context, fetches kgo.Fetches) bool {
	batches := make(map[int32][]*kgo.Record)
	fetches.EachRecord(func(record *kgo.Record) {
		batches[record.Partition] = append(batches[record.Partition], record)
	})

	var workers sync.WaitGroup
	slots := make(chan struct{}, partitionWorkers)
	progress := make(chan partitionProgress, len(batches))
	for _, batch := range batches {
		slots <- struct{}{}
		workers.Go(func() {
			defer func() { <-slots }()
			progress <- c.processPartition(ctx, drainCtx, batch)
		})
	}
	workers.Wait()
	close(progress)
	return c.commitBatch(drainCtx, progress)
}

func (c *Consumer) processPartition(ctx, drainCtx context.Context, batch []*kgo.Record) partitionProgress {
	p := partitionProgress{first: batch[0]}
	for _, record := range batch {
		if ctx.Err() != nil || !c.processRecord(drainCtx, record) {
			p.pending = record
			break
		}
		p.success = record
	}
	return p
}

func (c *Consumer) commitBatch(ctx context.Context, progress <-chan partitionProgress) bool {
	var completed []*kgo.Record
	restart := make(map[int32]kgo.EpochOffset)
	uncommitted := make(map[int32]kgo.EpochOffset)
	for partition := range progress {
		if partition.success != nil {
			completed = append(completed, partition.success)
			uncommitted[partition.first.Partition] = offsetOf(partition.first)
		}
		if partition.pending != nil {
			restart[partition.pending.Partition] = offsetOf(partition.pending)
		}
	}
	if len(completed) > 0 {
		commitCtx, cancel := context.WithTimeout(ctx, brokerTimeout)
		defer cancel()
		if err := c.reader.CommitRecords(commitCtx, completed...); err != nil {
			telemetry.WithTrace(ctx, c.logger).ErrorContext(ctx, "Kafka offset commit failed", "error", err)
			for partition, offset := range uncommitted {
				restart[partition] = offset
			}
		}
	}
	if len(restart) == 0 {
		return false
	}
	// Rewind before allowing a rebalance and never advance past a failed DLQ write.
	c.reader.SetOffsets(map[string]map[int32]kgo.EpochOffset{c.topic: restart})
	return true
}

func offsetOf(record *kgo.Record) kgo.EpochOffset {
	return kgo.EpochOffset{Epoch: record.LeaderEpoch, Offset: record.Offset}
}

func (c *Consumer) processRecord(ctx context.Context, record *kgo.Record) bool {
	ctx = otel.GetTextMapPropagator().Extract(ctx, recordCarrier{record})
	ctx, span := otel.Tracer("tripgo/kafka").Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()

	result, err := c.handle(ctx, record)
	if err != nil {
		span.RecordError(err)
		telemetry.WithTrace(ctx, c.logger).ErrorContext(ctx, "write command to DLQ failed", "partition", record.Partition, "offset", record.Offset, "error", err)
		return false
	}
	c.metrics.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	return true
}

func (c *Consumer) handle(ctx context.Context, record *kgo.Record) (string, error) {
	handleCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	duplicate, err := c.handler.Handle(handleCtx, record.Value)
	if err != nil {
		return resultDLQ, c.deadLetter(ctx, record, err)
	}
	if duplicate {
		return resultDuplicate, nil
	}
	return resultOK, nil
}

func (c *Consumer) deadLetter(ctx context.Context, record *kgo.Record, cause error) error {
	ctx, cancel := context.WithTimeout(ctx, brokerTimeout)
	defer cancel()

	reason := dlqReason(cause)
	telemetry.WithTrace(ctx, c.logger).ErrorContext(ctx, "sending command to DLQ", "reason", reason, "error", cause,
		"topic", record.Topic, "partition", record.Partition, "offset", record.Offset)
	dead := &kgo.Record{
		Topic: c.dlq, Key: record.Key, Value: record.Value,
		Headers: append(slices.Clone(record.Headers),
			header("dlq.reason", reason),
			header("dlq.error", cause.Error()),
			header("dlq.original_topic", record.Topic),
			header("dlq.original_partition", strconv.FormatInt(int64(record.Partition), 10)),
			header("dlq.original_offset", strconv.FormatInt(record.Offset, 10)),
			header("dlq.occurred_at", time.Now().UTC().Format(time.RFC3339Nano)),
		),
	}
	return publish(ctx, c.writer, c.metrics, dead)
}

func dlqReason(err error) string {
	switch {
	case errors.Is(err, tripcommands.ErrInvalidJSON):
		return "invalid_json"
	case errors.Is(err, tripcommands.ErrInvalidCommand),
		errors.Is(err, domain.ErrInvalidCoordinates), errors.Is(err, domain.ErrInvalidPrice):
		return "invalid_command"
	case errors.Is(err, domain.ErrDriverBusy):
		return "driver_busy"
	default:
		return "processing_error"
	}
}

func (c *Consumer) reportLag(ctx context.Context) {
	ticker := time.NewTicker(lagInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.measureLag(ctx)
		}
	}
}

func (c *Consumer) measureLag(ctx context.Context) {
	queryCtx, cancel := context.WithTimeout(ctx, brokerTimeout)
	defer cancel()
	groups, err := c.admin.Lag(queryCtx, c.group)
	if err != nil {
		return
	}
	group, ok := groups[c.group]
	if !ok || group.Error() != nil {
		return
	}
	var lag int64
	for _, partition := range group.Lag[c.topic] {
		if partition.Err != nil {
			return
		}
		lag += max(0, partition.Lag)
	}
	c.metrics.lag.Record(ctx, lag)
}
