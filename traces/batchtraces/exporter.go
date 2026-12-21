package batchtraces

import (
	"context"

	"go.pact.im/x/traces"
)

// Exporter sends a batch of finished span records to a downstream destination.
//
// Implementations are synchronous, perform a single attempt (compose retries
// and backoff by wrapping Exporter), and must be safe for concurrent use
// (required by [Batcher] when [Options.MaxExports] > 1 and by [Passthrough]).
type Exporter interface {
	// Export sends batch to the destination and returns the number of spans
	// accepted by the destination along with any error.
	//
	// On partial success, Export returns the accepted count together with a
	// non-nil error (including warning-only errors where exported == len(batch)).
	// [Batcher] clamps exported to [0, len(batch)].
	//
	// Implementations must not modify batch or use it after Export returns.
	Export(ctx context.Context, batch []traces.Record) (exported int, err error)
}

// ExporterFunc is a function that implements the [Exporter] interface.
type ExporterFunc func(ctx context.Context, batch []traces.Record) (int, error)

// Export implements the [Exporter] interface.
func (f ExporterFunc) Export(ctx context.Context, batch []traces.Record) (int, error) {
	return f(ctx, batch)
}
