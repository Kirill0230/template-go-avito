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
	"github.com/Kirill0230/template-go-avito/internal/infra/resilience"
)

const (
	resultDuplicate  = "duplicate"
	resultDLQ        = "dlq"
	partitionWorkers = 4
	pollLimit        = 32
	lagInterval      = 5 * time.Second
)

type Consumer struct {
	retry          resilience.Retry
	requestTimeout time.Duration
	commandTimeout time.Duration
	rebalance      <-chan struct{}
	reader         *kgo.Client
	writer         recordProducer
	admin          *kadm.Client
	handler        commandHandler
	logger         *slog.Logger
	metrics        metrics
	topic          string
	dlq            string
	group          string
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
	writer, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.RecordDeliveryTimeout(cfg.RequestTimeout), kgo.RecordRetries(0), kgo.AllowIdempotentProduceCancellation())
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	rebalance := make(chan struct{}, 1)
	reader, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumerGroup(cfg.Group), kgo.ConsumeTopics(cfg.CommandsTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsCallbackBlocked(func(context.Context, *kgo.Client) {
			select {
			case rebalance <- struct{}{}:
			default:
			}
		}),
	)
	if err != nil {
		writer.Close()
		return nil, fmt.Errorf("create Kafka consumer: %w", err)
	}
	return &Clients{
		writer:   writer,
		Producer: &Producer{retry: resilience.NewRetry(cfg.Retry), client: boundedWriter{client: writer}, topic: cfg.EventsTopic, timeout: cfg.RequestTimeout, metrics: m, logger: logger},
		Consumer: &Consumer{
			retry:  resilience.NewRetry(cfg.Retry),
			reader: reader, requestTimeout: cfg.RequestTimeout, commandTimeout: cfg.CommandTimeout, rebalance: rebalance, writer: boundedWriter{client: writer}, admin: kadm.NewClient(writer), handler: handler,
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

func (c *Consumer) Run(ctx, drainCtx context.Context) {
	lagCtx, stopLag := context.WithCancel(ctx)
	var lag sync.WaitGroup
	lag.Go(func() { c.reportLag(lagCtx) })
	defer func() {
		stopLag()
		lag.Wait()
	}()

	c.consume(ctx, drainCtx)
}

type partitionProgress struct {
	first   *kgo.Record
	success *kgo.Record
	pending *kgo.Record
}

type partitionLoop struct {
	consumer *Consumer
	waiting  map[int32][]*kgo.Record
	delayed  map[int32]time.Time
	done     chan partitionProgress
	running  int
}

func (c *Consumer) consume(ctx, drainCtx context.Context) {
	for ctx.Err() == nil && c.runAssignment(ctx, drainCtx) {
	}
}

func (c *Consumer) runAssignment(ctx, drainCtx context.Context) bool {
	loop := partitionLoop{
		consumer: c,
		waiting:  make(map[int32][]*kgo.Record),
		delayed:  make(map[int32]time.Time),
		done:     make(chan partitionProgress, partitionWorkers),
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		loop.flush(drainCtx)
	}()

	for ctx.Err() == nil {
		select {
		case result := <-loop.done:
			loop.complete(drainCtx, result)
		case <-c.rebalance:
			return true
		default:
			loop.resumeReady()
			loop.start(workCtx, drainCtx)
			if loop.running == 0 && len(loop.delayed) == 0 {
				c.reader.AllowRebalance()
			}
			if !loop.poll(ctx) {
				return false
			}
		}
	}
	return false
}

func (l *partitionLoop) poll(ctx context.Context) bool {
	pollCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	fetches := l.consumer.reader.PollRecords(pollCtx, pollLimit)
	if fetches.IsClientClosed() {
		return false
	}
	for _, fetchErr := range fetches.Errors() {
		if ctx.Err() == nil && !errors.Is(fetchErr.Err, context.DeadlineExceeded) {
			l.consumer.logger.WarnContext(ctx, "Kafka fetch failed", "topic", fetchErr.Topic, "partition", fetchErr.Partition, "error", fetchErr.Err)
		}
	}
	fetches.EachRecord(func(record *kgo.Record) {
		l.waiting[record.Partition] = append(l.waiting[record.Partition], record)
	})
	if len(l.waiting) > 0 {
		partitions := make([]int32, 0, len(l.waiting))
		for partition := range l.waiting {
			partitions = append(partitions, partition)
		}
		l.consumer.reader.PauseFetchPartitions(map[string][]int32{l.consumer.topic: partitions})
	}
	return true
}

func (l *partitionLoop) start(ctx, drainCtx context.Context) {
	for partition, batch := range l.waiting {
		if l.running >= partitionWorkers {
			break
		}
		delete(l.waiting, partition)
		l.running++
		go func() { l.done <- l.consumer.processPartition(ctx, drainCtx, batch) }()
	}
}

func (l *partitionLoop) complete(ctx context.Context, result partitionProgress) {
	l.running--
	restart := result.pending
	if result.success != nil {
		commitCtx, cancel := context.WithTimeout(ctx, l.consumer.requestTimeout)
		defer cancel()
		if err := l.consumer.reader.CommitRecords(commitCtx, result.success); err != nil {
			l.consumer.logger.ErrorContext(ctx, "Kafka offset commit failed", "partition", result.first.Partition, "error", err)
			restart = result.first
		}
	}
	if restart != nil {
		l.rewind(restart)
		l.delayed[restart.Partition] = time.Now().Add(time.Second)
		return
	}
	l.resume(result.first.Partition)
}

func (l *partitionLoop) rewind(record *kgo.Record) {
	l.consumer.reader.SetOffsets(map[string]map[int32]kgo.EpochOffset{
		l.consumer.topic: {record.Partition: offsetOf(record)},
	})
}

func (l *partitionLoop) resume(partition int32) {
	l.consumer.reader.ResumeFetchPartitions(map[string][]int32{l.consumer.topic: {partition}})
}

func (l *partitionLoop) resumeReady() {
	now := time.Now()
	for partition, at := range l.delayed {
		if !now.Before(at) {
			delete(l.delayed, partition)
			l.resume(partition)
		}
	}
}

func (l *partitionLoop) flush(ctx context.Context) {
	for l.running > 0 {
		l.complete(ctx, <-l.done)
	}
	for partition, batch := range l.waiting {
		l.rewind(batch[0])
		l.resume(partition)
		delete(l.waiting, partition)
	}
	for partition := range l.delayed {
		l.resume(partition)
		delete(l.delayed, partition)
	}
	l.consumer.reader.AllowRebalance()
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
		c.logger.ErrorContext(ctx, "write command to DLQ failed", "partition", record.Partition, "offset", record.Offset, "error", err)
		return false
	}
	c.metrics.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	return true
}

func (c *Consumer) handle(ctx context.Context, record *kgo.Record) (string, error) {
	handleCtx, cancel := context.WithTimeout(ctx, c.commandTimeout)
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
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout)
	defer cancel()

	reason := dlqReason(cause)
	c.logger.ErrorContext(ctx, "sending command to DLQ", "reason", reason, "error", cause,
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
	return publish(ctx, c.writer, c.metrics, c.retry, dead)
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
	queryCtx, cancel := context.WithTimeout(ctx, c.requestTimeout)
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
