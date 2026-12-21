package batchtraces

import (
	"context"
	"time"

	"go.pact.im/x/clock"
)

const (
	defaultMaxBatch      = 512
	defaultMaxExports    = 4
	defaultFlushInterval = 5 * time.Second
)

// Options configures a [Batcher].
type Options struct {
	// Clock is the clock used for periodic flush timers.
	// If nil, [clock.System] is used.
	Clock *clock.Clock

	// FlushInterval is the interval between periodic flushes.
	// Non-positive values default to 5s.
	FlushInterval time.Duration

	// MaxBatch is the maximum number of spans per export batch and the
	// threshold that triggers an immediate flush.
	// Non-positive values default to 512.
	MaxBatch int

	// MaxExports is the maximum number of concurrent export calls in flight.
	// When all export slots are busy, new flushes drop the batch and count
	// the spans in [Stats.Dropped].
	// Non-positive values default to 4.
	MaxExports int

	// OnError is an optional callback invoked when [Exporter.Export] returns a
	// non-nil error. It may be called concurrently with [Batcher.Run]’s ctx
	// after counters are updated, so calling [Batcher.Stats] or
	// [Batcher.Handle] inside OnError is safe.
	OnError func(context.Context, error)
}

// setDefaults sets default values for unspecified options.
func (o *Options) setDefaults() {
	if o.Clock == nil {
		o.Clock = clock.System()
	}
	if o.FlushInterval <= 0 {
		o.FlushInterval = defaultFlushInterval
	}
	if o.MaxBatch <= 0 {
		o.MaxBatch = defaultMaxBatch
	}
	if o.MaxExports <= 0 {
		o.MaxExports = defaultMaxExports
	}
}
