// Command example demonstrates a Greeter service exposing both HTTP and gRPC
// endpoints, wired with go.pact.im/x/traces across HTTP, gRPC, pgx, slog,
// OTLP/HTTP, flaky retries, and process.Chain.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"time"

	"go.pact.im/x/logs"
	"go.pact.im/x/process"
	"go.pact.im/x/traces/slogtraces"
)

func main() {
	ctx := context.Background()

	logHandler := logs.Wrap(
		slog.NewJSONHandler(os.Stderr, nil),
		slogtraces.Hooks("trace"),
	)
	logger := logs.New(logHandler)

	cfg := Config{
		HTTPAddress: ":8080",
		GRPCAddress: ":9090",
		AuditURL:    "http://audit.internal/events",
		DatabaseDSN: "postgres://localhost:5432/greeter",
		Tracing: TracingConfig{
			Endpoint:      "http://localhost:4318/v1/traces",
			Timeout:       10 * time.Second,
			ServiceName:   "greeter",
			SampleRatio:   0.1,
			FlushInterval: 5 * time.Second,
			MaxBatch:      512,
			MaxExports:    4,
		},
	}

	runner, err := build(cfg, logger)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "failed to build application", slog.Any("error", err))
		os.Exit(1)
	}

	p := process.NewProcess(ctx, runner)
	if err := p.Start(ctx); err != nil {
		logger.Log(ctx, slog.LevelError, "failed to start application", slog.Any("error", err))
		os.Exit(1)
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt)
	select {
	case <-quit:
	case <-ctx.Done():
	}
	signal.Stop(quit)

	if err := p.Stop(ctx); err != nil {
		logger.Log(ctx, slog.LevelError, "failed to stop application", slog.Any("error", err))
		os.Exit(1)
	}
}
