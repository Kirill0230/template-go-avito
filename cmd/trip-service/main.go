package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os/signal"
	"syscall"

	"google.golang.org/grpc"

	"github.com/Kirill0230/template-go-avito/internal/config"
	"github.com/Kirill0230/template-go-avito/internal/container"
	httpserver "github.com/Kirill0230/template-go-avito/internal/http"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen for gRPC: %w", err)
	}
	defer listener.Close()

	app, err := container.New(ctx, cfg)
	if err != nil {
		return fmt.Errorf("create container: %w", err)
	}

	server := httpserver.NewHTTPServer(app.Handler, cfg.HTTP)
	app.Logger.InfoContext(ctx, "servers starting", "http_address", cfg.HTTP.Addr, "grpc_address", listener.Addr())

	serverErrors := make(chan error, 2)
	go func() { serverErrors <- server.Run() }()
	go func() {
		err := app.GRPC.Serve(listener)
		if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			err = fmt.Errorf("serve gRPC: %w", err)
		}
		serverErrors <- err
	}()

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-serverErrors:
	}
	stop()

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	return errors.Join(runErr, withinShutdownBudget(shutdownCtx, func() error {
		app.GRPCHealth.Shutdown()
		httpDone := make(chan error, 1)
		go func() { httpDone <- server.Shutdown(shutdownCtx) }()
		grpcErr := shutdownGRPC(shutdownCtx, app.GRPC)
		return errors.Join(<-httpDone, grpcErr, app.Shutdown(shutdownCtx))
	}))
}

func withinShutdownBudget(ctx context.Context, shutdown func() error) error {
	done := make(chan error, 1)
	go func() { done <- shutdown() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("shutdown budget exhausted: %w", ctx.Err())
	}
}

func shutdownGRPC(ctx context.Context, server *grpc.Server) error {
	done := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		server.Stop()
		<-done
		return fmt.Errorf("gRPC shutdown deadline exceeded: %w", ctx.Err())
	}
}
