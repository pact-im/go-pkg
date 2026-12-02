package batchtraces

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"go.pact.im/x/clock"

	"go.pact.im/x/traces"
)

var errAlreadyRunning = errors.New("batchtraces: already running")

// Stats is a point-in-time snapshot of [Batcher] counters.
type Stats struct {
	// Exported is the number of spans successfully exported.
	Exported uint64
	// Dropped is the number of spans dropped because all export slots were
	// busy or because the batcher was not running.
	Dropped uint64
	// Failed is the number of spans whose Export call returned an error.
	Failed uint64
}

var _ traces.Handler = (*Batcher)(nil)

// Batcher buffers finished spans in memory and periodically flushes them in
// batches to an [Exporter].
//
// Batcher starts no goroutines in [NewBatcher]. Call [Batcher.Run] to run the
// flush loop; spans recorded while the batcher is not running are dropped and
// counted in [Stats.Dropped].
type Batcher struct {
	exp     Exporter
	clock   *clock.Clock
	onError func(context.Context, error)

	flushInterval time.Duration
	maxBatch      int
	maxExports    int

	state atomic.Pointer[runState]

	exported atomic.Uint64
	dropped  atomic.Uint64
	failed   atomic.Uint64
}

type runState struct {
	recsc chan traces.Record
	stopc chan struct{}
}

// NewBatcher returns a new [Batcher] instance.
func NewBatcher(exp Exporter, o Options) *Batcher {
	o.setDefaults()
	return &Batcher{
		exp:           exp,
		clock:         o.Clock,
		onError:       o.OnError,
		flushInterval: o.FlushInterval,
		maxBatch:      o.MaxBatch,
		maxExports:    o.MaxExports,
	}
}

// Handle implements the [traces.Handler] interface. It enqueues rec for
// batched export, or drops it if the batcher is not running.
func (b *Batcher) Handle(_ context.Context, rec traces.Record) error {
	s := b.state.Load()
	if s == nil {
		b.dropped.Add(1)
		return nil
	}
	// Intentionally select on s.stopc rather than ctx.Done(): finished spans
	// from canceled or timed-out operations still need to be recorded, and the
	// event loop only performs in-memory appends before receiving again.
	select {
	case <-s.stopc:
		b.dropped.Add(1)
	case s.recsc <- rec:
	}
	return nil
}

// Run implements the [go.pact.im/x/process.Runner] interface. It starts the
// flush loop, invokes callback, and flushes remaining spans after callback
// returns.
func (b *Batcher) Run(
	ctx context.Context,
	callback func(ctx context.Context) error,
) error {
	s := &runState{
		recsc: make(chan traces.Record),
		stopc: make(chan struct{}),
	}
	if !b.state.CompareAndSwap(nil, s) {
		return errAlreadyRunning
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		b.eventLoop(ctx, s)
	})
	defer func() {
		b.state.Store(nil)
		close(s.stopc)
		wg.Wait()
	}()
	return callback(ctx)
}

func (b *Batcher) eventLoop(ctx context.Context, s *runState) {
	timer := b.clock.Timer(b.flushInterval)
	defer timer.Stop()

	var wg sync.WaitGroup
	defer wg.Wait()

	sem := make(chan struct{}, b.maxExports)
	batch := make([]traces.Record, 0, b.maxBatch)

	nonBlockingFlush := func() {
		if len(batch) == 0 {
			return
		}
		select {
		case sem <- struct{}{}:
		default:
			b.dropped.Add(uint64(len(batch)))
			clear(batch)
			batch = batch[:0]
			return
		}
		oldBatch := batch
		batch = make([]traces.Record, 0, b.maxBatch)
		wg.Go(func() {
			defer func() { <-sem }()
			b.export(ctx, oldBatch)
		})
	}

	for {
		select {
		case <-s.stopc:
			if len(batch) > 0 {
				b.export(ctx, batch)
			}
			return
		case rec := <-s.recsc:
			batch = append(batch, rec)
			if len(batch) >= b.maxBatch {
				nonBlockingFlush()
			}
		case <-timer.C():
			nonBlockingFlush()
			timer.Reset(b.flushInterval)
		}
	}
}

func (b *Batcher) export(ctx context.Context, batch []traces.Record) {
	if err := b.exp.Export(ctx, batch); err != nil {
		b.failed.Add(uint64(len(batch)))
		if b.onError != nil {
			b.onError(ctx, err)
		}
		return
	}
	b.exported.Add(uint64(len(batch)))
}

// Stats returns a snapshot of the batcher’s counters.
func (b *Batcher) Stats() Stats {
	return Stats{
		Exported: b.exported.Load(),
		Dropped:  b.dropped.Load(),
		Failed:   b.failed.Load(),
	}
}
