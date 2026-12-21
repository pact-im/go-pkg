package otelbridge_test

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/otelbridge"
)

func BenchmarkStartEnd(b *testing.B) {
	noop := traces.HandlerFunc(func(context.Context, traces.Record) error { return nil })

	b.Run("Default", func(b *testing.B) {
		ot := otelbridge.NewProvider(traces.New(noop)).Tracer("bench")
		ctx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			_, sp := ot.Start(ctx, "op")
			sp.End()
		}
	})

	b.Run("WithAttrs", func(b *testing.B) {
		ot := otelbridge.NewProvider(traces.New(noop)).Tracer("bench")
		ctx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			_, sp := ot.Start(ctx, "op",
				oteltrace.WithSpanKind(oteltrace.SpanKindClient),
				oteltrace.WithAttributes(
					attribute.String("db.system.name", "redis"),
					attribute.Int64("db.count", 1),
				),
			)
			sp.End()
		}
	})

	b.Run("Unsampled", func(b *testing.B) {
		ot := otelbridge.NewProvider(traces.New(noop).WithSampler(traces.NeverSample())).Tracer("bench")
		ctx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			_, sp := ot.Start(ctx, "op")
			sp.End()
		}
	})

	b.Run("Discard", func(b *testing.B) {
		ot := otelbridge.NewProvider(traces.New(traces.DiscardHandler())).Tracer("bench")
		ctx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			_, sp := ot.Start(ctx, "op")
			sp.End()
		}
	})
}
