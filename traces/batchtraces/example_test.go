package batchtraces_test

import (
	"context"
	"fmt"
	"time"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/batchtraces"
)

func ExampleBatcher() {
	var total int
	exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
		total += len(batch)
		return len(batch), nil
	})
	batcher := batchtraces.NewBatcher(exp, batchtraces.Options{
		MaxBatch:      64,
		FlushInterval: time.Second,
	})
	tr := traces.New(batcher)

	_ = batcher.Run(context.Background(), func(ctx context.Context) error {
		sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "work")
		sp.End(ctx)
		return nil
	})

	fmt.Println(total, batcher.Stats().Exported)
	// Output: 1 1
}

func ExamplePassthrough() {
	var names []string
	exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
		for _, rec := range batch {
			names = append(names, rec.Name)
		}
		return len(batch), nil
	})
	tr := traces.New(batchtraces.Passthrough(exp))
	ctx := context.Background()
	sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "sync-op")
	sp.End(ctx)

	fmt.Println(names)
	// Output: [sync-op]
}
