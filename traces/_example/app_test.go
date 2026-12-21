package main

import (
	"log/slog"
	"testing"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/logs"
	"go.pact.im/x/traces"
	"go.pact.im/x/traces/otlptraces"
)

func TestProvideTracerAndBuild(t *testing.T) {
	logger := logs.New(slog.DiscardHandler)
	c := clock.System()

	t.Run("empty endpoint returns DiscardHandler", func(t *testing.T) {
		tr, runner := provideTracer(TracingConfig{}, logger, c)
		if tr.Handler() != traces.DiscardHandler() || runner == nil {
			t.Fatalf("unexpected tracer/runner for empty endpoint")
		}
	})

	t.Run("configured endpoint builds tracer and app runner", func(t *testing.T) {
		runner, err := build(Config{
			HTTPAddress: ":0",
			GRPCAddress: ":0",
			AuditURL:    "http://audit.internal/events",
			DatabaseDSN: "postgres://localhost:5432/greeter",
			Tracing: TracingConfig{
				Endpoint:      otlptraces.DefaultEndpoint,
				ServiceName:   "greeter",
				Headers:       map[string]string{"X-Api-Key": "test"},
				SampleRatio:   0.5,
				FlushInterval: time.Second,
				MaxBatch:      64,
				MaxExports:    2,
			},
		}, logger)
		if err != nil || runner == nil {
			t.Fatalf("build = (%v, %v), want non-nil runner", runner, err)
		}
	})

	t.Run("invalid DSN returns error", func(t *testing.T) {
		if _, err := build(Config{DatabaseDSN: "postgres://[::1"}, logger); err == nil {
			t.Fatal("expected error for invalid DSN")
		}
	})
}
