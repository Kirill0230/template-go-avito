package container

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc"
	grpchealth "google.golang.org/grpc/health"

	"github.com/Kirill0230/template-go-avito/internal/config"
	"github.com/Kirill0230/template-go-avito/internal/consumer/tripcommands"
	pushgateway "github.com/Kirill0230/template-go-avito/internal/gateway/push"
	grpcserver "github.com/Kirill0230/template-go-avito/internal/grpc"
	grpctrip "github.com/Kirill0230/template-go-avito/internal/grpc/trip"
	httpserver "github.com/Kirill0230/template-go-avito/internal/http"
	"github.com/Kirill0230/template-go-avito/internal/http/health"
	httpmiddleware "github.com/Kirill0230/template-go-avito/internal/http/middleware"
	positioncreatehandler "github.com/Kirill0230/template-go-avito/internal/http/position/create"
	positionlisthandler "github.com/Kirill0230/template-go-avito/internal/http/position/list"
	createhandler "github.com/Kirill0230/template-go-avito/internal/http/trip/create"
	finishhandler "github.com/Kirill0230/template-go-avito/internal/http/trip/finish"
	gethandler "github.com/Kirill0230/template-go-avito/internal/http/trip/get"
	"github.com/Kirill0230/template-go-avito/internal/infra/cache"
	"github.com/Kirill0230/template-go-avito/internal/infra/kafka"
	"github.com/Kirill0230/template-go-avito/internal/infra/postgres"
	"github.com/Kirill0230/template-go-avito/internal/infra/postgres/transaction"
	"github.com/Kirill0230/template-go-avito/internal/infra/rpc"
	"github.com/Kirill0230/template-go-avito/internal/infra/telemetry"
	"github.com/Kirill0230/template-go-avito/internal/repository/idempotency"
	positionrepository "github.com/Kirill0230/template-go-avito/internal/repository/position"
	"github.com/Kirill0230/template-go-avito/internal/repository/processedcommand"
	triprepository "github.com/Kirill0230/template-go-avito/internal/repository/trip"
	statushistory "github.com/Kirill0230/template-go-avito/internal/repository/trip_status_history"
	positioncreateusecase "github.com/Kirill0230/template-go-avito/internal/usecase/position/create"
	positionlistusecase "github.com/Kirill0230/template-go-avito/internal/usecase/position/list"
	"github.com/Kirill0230/template-go-avito/internal/usecase/trip/activity"
	createusecase "github.com/Kirill0230/template-go-avito/internal/usecase/trip/create"
	finishusecase "github.com/Kirill0230/template-go-avito/internal/usecase/trip/finish"
	getusecase "github.com/Kirill0230/template-go-avito/internal/usecase/trip/get"
	positionworker "github.com/Kirill0230/template-go-avito/internal/worker/positions"
)

const serviceName = "trip-service"

type Container struct {
	Handler    http.Handler
	Logger     *slog.Logger
	GRPC       *grpc.Server
	GRPCHealth *grpchealth.Server

	pool           *pgxpool.Pool
	tracerProvider *sdktrace.TracerProvider
	meterProvider  *sdkmetric.MeterProvider
	activeTrips    metric.Registration
	positionWorker *positionworker.Worker
	pushGateway    *pushgateway.Gateway
	broker         *kafka.Clients
	stopConsumer   context.CancelFunc
	abortConsumer  context.CancelFunc
	consumerDone   chan struct{}
	stopCache      context.CancelFunc
	cacheDone      chan struct{}
}

func New(ctx context.Context, cfg config.Config) (_ *Container, startupErr error) {
	logger, err := telemetry.NewLogger(
		serviceName,
		cfg.LogLevel,
	)
	if err != nil {
		return nil, fmt.Errorf(
			"create logger: %w",
			err,
		)
	}

	tracerProvider, err := telemetry.NewTracerProvider(ctx)
	if err != nil {
		return nil, fmt.Errorf(
			"create tracer provider: %w",
			err,
		)
	}

	meterProvider, err := telemetry.NewMeterProvider(ctx)
	if err != nil {
		_ = tracerProvider.Shutdown(ctx)

		return nil, fmt.Errorf(
			"create meter provider: %w",
			err,
		)
	}

	defer func() {
		if startupErr != nil {
			_ = meterProvider.Shutdown(ctx)
			_ = tracerProvider.Shutdown(ctx)
		}
	}()

	meter := meterProvider.Meter(
		"github.com/Kirill0230/template-go-avito/internal/http/middleware",
	)

	httpMetrics, err := httpmiddleware.NewHTTPMetrics(meter)
	if err != nil {
		return nil, fmt.Errorf(
			"create HTTP metrics: %w",
			err,
		)
	}

	tripMetrics, err := telemetry.NewTripMetrics(meter)
	if err != nil {
		return nil, fmt.Errorf(
			"create trip metrics: %w",
			err,
		)
	}

	positionMetrics, err := telemetry.NewPositionMetrics(meter)
	if err != nil {
		return nil, fmt.Errorf("create position metrics: %w", err)
	}

	pool, err := postgres.NewPool(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf(
			"create postgres pool: %w",
			err,
		)
	}

	defer func() {
		if startupErr != nil {
			pool.Close()
		}
	}()

	tripRepo := triprepository.NewTripRepository(pool, cfg.DatabaseQueryTimeout)
	activeTrips, err := telemetry.ObserveActiveTrips(meter, tripRepo.CountActive)
	if err != nil {
		return nil, fmt.Errorf("register active trips gauge: %w", err)
	}
	defer func() {
		if startupErr != nil {
			_ = activeTrips.Unregister()
		}
	}()
	positionRepo := positionrepository.NewRepository(pool, cfg.DatabaseQueryTimeout)

	tripStatusHistoryRepo := statushistory.NewTripStatusHistoryRepository(pool, cfg.DatabaseQueryTimeout)

	idempotencyRepo := idempotency.NewIdempotencyKeyRepository(pool, cfg.DatabaseQueryTimeout)

	txManager := transaction.NewTxManagerImpl(pool, cfg.DatabaseQueryTimeout)

	createService := createusecase.NewService(tripRepo, tripStatusHistoryRepo, idempotencyRepo, txManager, tripMetrics)

	getService := getusecase.NewService(tripRepo)
	trips, err := cache.NewTrips(getService.GetTrip, cfg.Cache.TTL, cfg.Cache.Shards, cfg.Cache.MaxEntries, time.Now, meter)
	if err != nil {
		return nil, fmt.Errorf("create trip cache: %w", err)
	}
	createService.SetInvalidator(trips.Invalidate)

	finishService := finishusecase.NewService(tripRepo, tripStatusHistoryRepo, txManager, tripMetrics)

	clientDuration, err := rpc.NewDuration(meter, "rpc.client.duration")
	if err != nil {
		return nil, err
	}
	serverDuration, err := rpc.NewDuration(meter, "rpc.server.duration")
	if err != nil {
		return nil, err
	}
	pushGateway, err := pushgateway.NewGateway(cfg.Push.GRPCAddr, cfg.Push.RequestTimeout, clientDuration)
	if err != nil {
		return nil, err
	}
	if err := pushGateway.ConfigureResilience(cfg.Push.Retry, cfg.Push.RPS, cfg.Push.Burst, meter); err != nil {
		_ = pushGateway.Close()
		return nil, err
	}
	commandService := createusecase.NewCommandService(createService, processedcommand.New(pool, cfg.DatabaseQueryTimeout))
	broker, err := kafka.New(cfg.Broker, tripcommands.New(commandService), meter, logger)
	if err != nil {
		_ = pushGateway.Close()
		return nil, err
	}
	positionWorker := positionworker.New(
		tripRepo,
		pushGateway,
		positionMetrics,
		logger,
		cfg.Positions.CheckInterval,
		cfg.Positions.StaleAfter,
		cfg.Push.RequestTimeout,
		cfg.Positions.Workers,
		cfg.Positions.QueueSize,
		cfg.Positions.ScanBatchSize,
	)

	positionCreateService := positioncreateusecase.NewService(
		tripRepo, positionRepo, txManager, positionWorker, positionMetrics, time.Now,
	)
	positionListService := positionlistusecase.NewService(tripRepo, positionRepo)

	createHandler := createhandler.NewHandler(createService, logger)

	getHandler := gethandler.NewHandler(trips)

	tripActivity := activity.New(positionCreateService, finishService, trips, broker.Producer)
	tripActivity.SetInvalidator(trips.Invalidate)
	grpcService := grpctrip.NewService(ctx, createService, trips, tripActivity, positionListService)
	grpcServer, grpcHealth := grpcserver.New(grpcService, logger, serverDuration)

	finishHandler := finishhandler.NewHandler(tripActivity, logger)
	positionCreateHandler := positioncreatehandler.NewHandler(tripActivity)
	positionListHandler := positionlisthandler.NewHandler(positionListService)

	healthHandler := health.NewHandler(pool, cfg.DatabaseQueryTimeout)

	server := httpserver.NewServer(
		createHandler, getHandler, finishHandler, healthHandler,
		positionCreateHandler, positionListHandler,
	)

	handler := httpserver.NewRouter(server, logger, httpMetrics)

	cacheCtx, stopCache := context.WithCancel(ctx)
	cacheDone := make(chan struct{})
	go func() {
		defer close(cacheDone)
		trips.Run(cacheCtx)
	}()

	positionWorker.Start(ctx)
	consumerCtx, stopConsumer := context.WithCancel(context.WithoutCancel(ctx))
	drainCtx, abortConsumer := context.WithCancel(context.WithoutCancel(ctx))
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		broker.Consumer.Run(consumerCtx, drainCtx)
	}()

	return &Container{
		Handler:        handler,
		Logger:         logger,
		pool:           pool,
		tracerProvider: tracerProvider,
		meterProvider:  meterProvider,
		activeTrips:    activeTrips,
		positionWorker: positionWorker,
		pushGateway:    pushGateway,
		GRPC:           grpcServer,
		GRPCHealth:     grpcHealth,
		broker:         broker,
		stopConsumer:   stopConsumer,
		abortConsumer:  abortConsumer,
		consumerDone:   consumerDone,
		stopCache:      stopCache,
		cacheDone:      cacheDone,
	}, nil
}

func (c *Container) Shutdown(ctx context.Context) error {
	c.stopCache()
	<-c.cacheDone
	c.stopConsumer()
	defer c.abortConsumer()
	stopAbort := context.AfterFunc(ctx, c.abortConsumer)
	defer stopAbort()
	workerErr := c.positionWorker.Stop(ctx)
	<-c.consumerDone
	brokerErr := c.broker.Close(ctx)
	pushErr := c.pushGateway.Close()
	gaugeErr := c.activeTrips.Unregister()
	c.pool.Close()

	return errors.Join(
		workerErr,
		brokerErr,
		pushErr,
		gaugeErr,
		c.meterProvider.Shutdown(ctx),
		c.tracerProvider.Shutdown(ctx),
	)
}
