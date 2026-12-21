package batchtraces_test

import (
	"context"
	"testing"
	"time"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/batchtraces"
)

func BenchmarkBatcher_Handle(b *testing.B) {
	ctx := context.Background()
	rec := traces.Record{Name: "op"}

	b.Run("SteadyState", func(b *testing.B) {
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			return len(batch), nil
		})
		batcher := batchtraces.NewBatcher(exp, batchtraces.Options{
			MaxBatch:      512,
			MaxExports:    4,
			FlushInterval: time.Hour,
		})
		_ = batcher.Run(ctx, func(ctx context.Context) error {
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_ = batcher.Handle(ctx, rec)
			}
			b.StopTimer()
			return nil
		})
	})

	b.Run("SaturatedDrop", func(b *testing.B) {
		release := make(chan struct{})
		started := make(chan struct{}, 1)
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			return len(batch), nil
		})
		batcher := batchtraces.NewBatcher(exp, batchtraces.Options{
			MaxBatch:      64,
			MaxExports:    1,
			FlushInterval: time.Hour,
		})
		_ = batcher.Run(ctx, func(ctx context.Context) error {
			for range 64 {
				_ = batcher.Handle(ctx, rec)
			}
			<-started
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				_ = batcher.Handle(ctx, rec)
			}
			b.StopTimer()
			close(release)
			return nil
		})
	})
}

func BenchmarkPassthrough_Handle(b *testing.B) {
	ctx := context.Background()
	rec := traces.Record{Name: "op"}
	h := batchtraces.Passthrough(batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
		return len(batch), nil
	}))
	b.ReportAllocs()
	for b.Loop() {
		_ = h.Handle(ctx, rec)
	}
}
