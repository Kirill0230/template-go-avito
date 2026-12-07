//go:build integration

package kafka_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/Kirill0230/template-go-avito/internal/config"
	"github.com/Kirill0230/template-go-avito/internal/consumer/tripcommands"
	"github.com/Kirill0230/template-go-avito/internal/infra/kafka"
	"github.com/Kirill0230/template-go-avito/internal/infra/postgres/transaction"
	"github.com/Kirill0230/template-go-avito/internal/infra/telemetry"
	"github.com/Kirill0230/template-go-avito/internal/repository/idempotency"
	"github.com/Kirill0230/template-go-avito/internal/repository/processedcommand"
	triprepo "github.com/Kirill0230/template-go-avito/internal/repository/trip"
	history "github.com/Kirill0230/template-go-avito/internal/repository/trip_status_history"
	"github.com/Kirill0230/template-go-avito/internal/usecase/trip/create"
)

func TestCommandsThroughKafka(t *testing.T) {
	dsn, brokers := os.Getenv("DATABASE_URL"), os.Getenv("BROKER_BROKERS")
	if dsn == "" || brokers == "" {
		t.Skip("DATABASE_URL and BROKER_BROKERS are required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cfg, writer := prepareBroker(t, ctx, strings.Split(brokers, ","))
	pool := startConsumer(t, ctx, cfg, dsn)

	driver, nextDriver := uuid.New(), uuid.New()
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = pool.Exec(cleanup, "DELETE FROM trips WHERE driver_id IN ($1, $2)", driver, nextDriver)
	})
	first, next := uuid.New(), uuid.New()
	valid := commandRecord(t, cfg.CommandsTopic, first, driver)
	duplicate := commandRecord(t, cfg.CommandsTopic, first, driver)
	conflict := commandRecord(t, cfg.CommandsTopic, uuid.New(), driver)
	broken := &kgo.Record{Topic: cfg.CommandsTopic, Key: []byte(driver.String()), Value: []byte("{invalid")}
	following := commandRecord(t, cfg.CommandsTopic, next, nextDriver)
	if err := writer.ProduceSync(ctx, valid, duplicate, conflict, broken, following).FirstErr(); err != nil {
		t.Fatal(err)
	}

	assertDeadLetters(t, ctx, cfg, conflict, broken)
	waitForCommit(t, ctx, cfg, kadm.NewClient(writer), 0, following.Offset+1)
	for _, entry := range []struct{ driver, command uuid.UUID }{{driver, first}, {nextDriver, next}} {
		var count int
		err := pool.QueryRow(ctx, "SELECT count(*) FROM trips WHERE driver_id = $1", entry.driver).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("driver %s has %d trips: %v", entry.driver, count, err)
		}
		err = pool.QueryRow(ctx, "SELECT count(*) FROM processed_commands WHERE command_id = $1", entry.command).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("command %s has %d inbox entries: %v", entry.command, count, err)
		}
	}
}

func prepareBroker(t *testing.T, ctx context.Context, brokers []string) (config.BrokerConfig, *kgo.Client) {
	t.Helper()
	prefix := "lab4-test-" + uuid.NewString()
	cfg := config.BrokerConfig{
		Brokers: brokers, RequestTimeout: 2 * time.Second, CommandTimeout: 5 * time.Second, Group: prefix, EventsTopic: prefix + "-events",
		CommandsTopic: prefix + "-commands", DLQTopic: prefix + "-dlq",
	}
	writer, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordPartitioner(kgo.ManualPartitioner()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(writer.Close)
	admin := kadm.NewClient(writer)
	topics := []string{cfg.EventsTopic, cfg.CommandsTopic, cfg.DLQTopic}
	responses, err := admin.CreateTopics(ctx, 2, 1, nil, topics...)
	if err != nil || responses.Error() != nil {
		t.Fatalf("create test topics: %v %v", err, responses.Error())
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = admin.DeleteGroups(cleanup, cfg.Group)
		_, _ = admin.DeleteTopics(cleanup, topics...)
	})
	return cfg, writer
}

func startConsumer(t *testing.T, ctx context.Context, cfg config.BrokerConfig, dsn string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	timeout := 3 * time.Second
	meter := noop.NewMeterProvider().Meter("integration")
	metrics, err := telemetry.NewTripMetrics(meter)
	if err != nil {
		t.Fatal(err)
	}
	createService := create.NewService(
		triprepo.NewTripRepository(pool, timeout), history.NewTripStatusHistoryRepository(pool, timeout),
		idempotency.NewIdempotencyKeyRepository(pool, timeout), transaction.NewTxManagerImpl(pool, timeout), metrics,
	)
	command := create.NewCommandService(createService, processedcommand.New(pool, timeout))
	clients, err := kafka.New(cfg, tripcommands.New(command), meter, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	consumerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		clients.Consumer.Run(consumerCtx, context.WithoutCancel(ctx))
	}()
	t.Cleanup(func() {
		stop()
		<-done
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := clients.Close(closeCtx); err != nil {
			t.Error(err)
		}
	})
	return pool
}

func commandRecord(t *testing.T, topic string, id, driver uuid.UUID) *kgo.Record {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"command_id": id, "driver_id": driver, "user_id": uuid.New(), "price": 1450, "issued_at": time.Now().UTC(),
		"start_point":  map[string]float64{"latitude": 59.93, "longitude": 30.31},
		"end_point":    map[string]float64{"latitude": 59.92, "longitude": 30.36},
		"future_field": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &kgo.Record{
		Topic: topic, Key: []byte(driver.String()), Value: payload,
		Headers: []kgo.RecordHeader{{Key: "content-type", Value: []byte("application/json")}},
	}
}

func assertDeadLetters(t *testing.T, ctx context.Context, cfg config.BrokerConfig, expected ...*kgo.Record) {
	t.Helper()
	reader, err := kgo.NewClient(kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumeTopics(cfg.DLQTopic))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	reasons := []string{"driver_busy", "invalid_json"}
	for index, original := range expected {
		fetch := reader.PollRecords(ctx, 1)
		if err := fetch.Err(); err != nil {
			t.Fatalf("fetch DLQ: %v", err)
		}
		record := fetch.RecordIter().Next()
		if string(record.Value) != string(original.Value) || string(record.Key) != string(original.Key) {
			t.Fatalf("unexpected DLQ message at index %d: %s", index, record.Value)
		}
		headers := make(map[string]string, len(record.Headers))
		for _, h := range record.Headers {
			headers[h.Key] = string(h.Value)
		}
		if headers["dlq.reason"] != reasons[index] || headers["dlq.error"] == "" ||
			headers["dlq.original_topic"] != cfg.CommandsTopic || headers["dlq.original_partition"] != "0" ||
			headers["dlq.original_offset"] == "" || headers["dlq.occurred_at"] == "" {
			t.Fatalf("incomplete DLQ headers: %v", headers)
		}
	}
}

func waitForCommit(t *testing.T, ctx context.Context, cfg config.BrokerConfig, admin *kadm.Client, partition int32, desired int64) {
	t.Helper()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		offsets, err := admin.FetchOffsets(ctx, cfg.Group)
		if err == nil {
			offset, ok := offsets.Lookup(cfg.CommandsTopic, partition)
			if ok && offset.Err == nil && offset.At == desired {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("did not commit offset %d: %v", desired, ctx.Err())
		case <-ticker.C:
		}
	}
}

type partitionProbe struct {
	started chan struct{}
	release <-chan struct{}
}

func (p partitionProbe) Handle(ctx context.Context, value []byte) (bool, error) {
	if string(value) != "slow" {
		return false, nil
	}
	close(p.started)
	select {
	case <-p.release:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func TestFastPartitionCommitsWhileSlowPartitionIsBusy(t *testing.T) {
	brokers := os.Getenv("BROKER_BROKERS")
	if brokers == "" {
		t.Skip("BROKER_BROKERS is required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	cfg, writer := prepareBroker(t, ctx, strings.Split(brokers, ","))
	release := make(chan struct{})
	probe := partitionProbe{started: make(chan struct{}), release: release}
	clients, err := kafka.New(cfg, probe, noop.NewMeterProvider().Meter("integration"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	pollCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		clients.Consumer.Run(pollCtx, ctx)
	}()
	t.Cleanup(func() {
		close(release)
		stop()
		<-done
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := clients.Close(closeCtx); err != nil {
			t.Error(err)
		}
	})

	slow := &kgo.Record{Topic: cfg.CommandsTopic, Partition: 0, Value: []byte("slow")}
	if err := writer.ProduceSync(ctx, slow).FirstErr(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-probe.started:
	case <-ctx.Done():
		t.Fatal("slow partition never started")
	}

	fastCtx, cancelFast := context.WithTimeout(ctx, 3*time.Second)
	defer cancelFast()
	fast := &kgo.Record{Topic: cfg.CommandsTopic, Partition: 1, Value: []byte("fast")}
	if err := writer.ProduceSync(fastCtx, fast).FirstErr(); err != nil {
		t.Fatal(err)
	}
	waitForCommit(t, fastCtx, cfg, kadm.NewClient(writer), 1, fast.Offset+1)
}
