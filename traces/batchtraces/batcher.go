package batchtraces

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.pact.im/x/clock"

	"go.pact.im/x/traces"
)

var errAlreadyRunning = errors.New("batchtraces: already running")

// Stats is a point-in-time snapshot of [Batcher] counters.
//
// Once idle (no exports in flight and no buffered spans), Exported + Dropped +
// Failed equals the total number of spans passed to [Batcher.Handle].
type Stats struct {
	// Exported is the number of spans accepted by [Exporter.Export].
	Exported uint64
	// Dropped is the number of spans dropped because all export slots were
	// busy or because the batcher was not running (stopped or draining).
	Dropped uint64
	// Failed is the number of spans not accepted by [Exporter.Export]
	// (len(batch) - exported, with exported clamped to [0, len(batch)]).
	// Warning-only errors where exported == len(batch) add 0 to Failed.
	Failed uint64
}

type batcherState uint8

const (
	// stateStopped is the idle state: Handle drops records and a new Run may start.
	stateStopped batcherState = iota
	// stateRunning is the active state: Handle appends/dispatches records and
	// concurrent Run calls are rejected with errAlreadyRunning.
	stateRunning
	// stateDraining is the shutdown state entered after Run's callback returns:
	// Handle drops new records (so no new work can be spawned while draining),
	// and concurrent Run calls are still rejected until all in-flight exports
	// finish and the batcher returns to stateStopped.
	stateDraining
)

const (
	// minBatchCap is the minimum initial capacity for dynamically grown batch
	// slices (32 * ~256 B = 8 KiB) when maxBatch is larger.
	minBatchCap = 32
)

// runSession holds synchronization primitives and reusable batch buffers scoped
// to a single [Batcher.Run] invocation. A fresh session is created per Run so
// WaitGroups, channels, and buffers are never reused across consecutive runs
// and all buffers are released as soon as Run finishes.
type runSession struct {
	ctx   context.Context
	sem   chan struct{}  // capacity == maxExports; bounds concurrent Export calls
	wg    sync.WaitGroup // tracks all async export goroutines spawned during this Run
	stopc chan struct{}  // closed during shutdown to terminate flushLoop

	// Buffer reuse and adaptive sizing state protected by Batcher.mu:
	// - free is a LIFO stack (coldest at index 0, hottest at len-1) of cleared
	//   slices returned by finished exports (bounded by maxExports).
	// - minFree tracks the minimum len(free) observed during the current
	//   flushInterval: because pops always take from the top of the stack,
	//   free[:minFree] is provably untouched for the entire interval and is
	//   evicted on the next flush tick (reaching 0 B in complete idle within
	//   at most two flushIntervals).
	// - prevPeak and curPeak record the maximum dispatched batch length in the
	//   previous completed interval and the current interval respectively, so
	//   oversized buffers shrink after traffic drops without thrashing on small
	//   periodic remainder flushes (e.g. full maxBatch + small timer tail).
	free     [][]traces.Record
	minFree  int
	prevPeak int
	curPeak  int
}

var _ traces.Handler = (*Batcher)(nil)

// Batcher buffers finished spans in memory and periodically flushes them in
// batches to an [Exporter].
//
// Construct a Batcher with [NewBatcher]; it is safe for concurrent use, starts
// no goroutines until [Batcher.Run] is called, and may be run again after Run
// returns. Spans recorded while stopped or draining are dropped.
type Batcher struct {
	exp     Exporter
	clock   *clock.Clock
	onError func(context.Context, error)

	flushInterval time.Duration
	maxBatch      int
	maxExports    int

	// Concurrency model and invariants protected by mu:
	//
	// 1. Single linearization point: Every Handle call, periodic flush, and
	//    Run state transition (stateStopped -> stateRunning -> stateDraining ->
	//    stateStopped) acquires mu. A Handle call therefore strictly linearizes
	//    either before stateDraining (guaranteed to be dropped on saturation or
	//    exported via dispatchLocked/tail) or after stateDraining (counted in
	//    dropped). No span can be silently lost: Exported + Dropped + Failed
	//    always equals the total number of handled spans once idle.
	//
	// 2. Exclusive slice ownership: Every []traces.Record buffer has exactly
	//    one owner at any instant: b.batch (under mu), s.free (under mu), or a
	//    single export goroutine (borrowing synchronously during exp.Export).
	//    When dispatched (or taken as tail during shutdown), b.batch is set to
	//    nil, transferring exclusive ownership to that export goroutine. After
	//    exp.Export returns, clear(batch) zeros all Record pointers outside mu
	//    before conditionally returning batch[:0] to s.free under mu.
	//
	// 3. WaitGroup happens-before: s.wg.Go (which calls s.wg.Add(1)
	//    synchronously before spawning the goroutine) is called only inside
	//    dispatchLocked while holding mu and with b.state == stateRunning.
	//    Run transitions b.state = stateDraining under mu strictly before
	//    calling s.wg.Wait(), so every Add(1) happens-before Wait().
	//
	// 4. Bounded concurrency (<= maxExports): Every call to b.export (both
	//    async dispatches and the shutdown tail) holds one token from s.sem
	//    and releases it unconditionally in defer.
	//
	// 5. Deadlock-freedom (acyclic wait-for graph): No blocking operation or
	//    user callback (exp.Export, onError) ever executes while holding mu.
	//    Inside dispatchLocked, s.sem is acquired via non-blocking select.
	//    Blocking waits (tickerWg.Wait, s.sem <- struct{}{}, s.wg.Wait) happen
	//    only in Run's shutdown defer outside mu, and releasing <-s.sem never
	//    acquires mu. Re-entrant calls to Stats or Handle from Export/OnError
	//    therefore cannot deadlock.
	mu       sync.Mutex
	state    batcherState
	session  *runSession
	batch    []traces.Record
	exported uint64
	dropped  uint64
	failed   uint64
}

// NewBatcher returns a new [Batcher] for exp configured with o. It panics if
// exp is nil.
func NewBatcher(exp Exporter, o Options) *Batcher {
	if exp == nil {
		panic("batchtraces: nil Exporter")
	}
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

// Handle implements [traces.Handler]. It buffers rec for batched export without
// blocking on I/O and always returns nil.
//
// Handle ignores ctx cancellation so spans from canceled or timed-out
// operations are still recorded. Spans are dropped and counted in
// [Stats.Dropped] when the batcher is not running (stopped or draining) or
// when all [Options.MaxExports] slots are busy.
func (b *Batcher) Handle(_ context.Context, rec traces.Record) error {
	// Intentionally ignores ctx.Done(): finished spans from canceled or
	// timed-out operations still need to be recorded, and Handle performs only
	// O(1) in-memory work under mu.
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state != stateRunning {
		b.dropped++
		return nil
	}
	b.appendLocked(rec)
	if len(b.batch) >= b.maxBatch {
		b.dispatchLocked()
	}
	return nil
}

func (b *Batcher) minCap() int {
	return min(b.maxBatch, minBatchCap)
}

func (b *Batcher) acquireBatchLocked() []traces.Record {
	s := b.session
	if n := len(s.free); n > 0 {
		batch := s.free[n-1]
		s.free[n-1] = nil // clear unused tail slot so GC can reclaim dropped slices
		s.free = s.free[:n-1]
		if len(s.free) < s.minFree {
			s.minFree = len(s.free)
		}
		return batch
	}
	return make([]traces.Record, 0, b.minCap())
}

func (b *Batcher) appendLocked(rec traces.Record) {
	if len(b.batch) == cap(b.batch) {
		b.growBatchLocked()
	}
	b.batch = append(b.batch, rec)
}

func (b *Batcher) growBatchLocked() {
	if b.batch == nil {
		b.batch = b.acquireBatchLocked()
		return
	}
	// Grow manually capped at b.maxBatch so capacity never overshoots maxBatch.
	nextCap := min(b.maxBatch, cap(b.batch)*2)
	grown := make([]traces.Record, len(b.batch), nextCap)
	copy(grown, b.batch)
	b.batch = grown
}

// Run implements [go.pact.im/x/process.Runner]. It starts the periodic flush
// loop, invokes callback(ctx), and drains remaining spans before returning.
//
// The context ctx governs all [Exporter.Export] and [Options.OnError] calls,
// including shutdown draining: for a graceful drain, callback must return
// while ctx is active; canceling ctx aborts in-flight and drain exports. Run
// returns an error if called while already running or draining.
func (b *Batcher) Run(
	ctx context.Context,
	callback func(ctx context.Context) error,
) error {
	s := &runSession{
		ctx:   ctx,
		sem:   make(chan struct{}, b.maxExports),
		stopc: make(chan struct{}),
		free:  make([][]traces.Record, 0, b.maxExports),
	}

	b.mu.Lock()
	if b.state != stateStopped {
		b.mu.Unlock()
		return errAlreadyRunning
	}
	b.state = stateRunning
	b.session = s
	b.mu.Unlock()

	// tickerWg is kept separate from s.wg so shutdown can stop the periodic
	// ticker and release its timer resources before draining the tail batch.
	var tickerWg sync.WaitGroup
	tickerWg.Go(func() {
		b.flushLoop(s)
	})

	defer func() {
		// Step 1: Stop the periodic ticker goroutine and wait for ticker.Stop()
		// BEFORE transitioning to stateDraining. Because flush() performs only
		// non-blocking work under mu, tickerWg.Wait() cannot deadlock and
		// establishes happens-before so flush() never observes stateDraining.
		close(s.stopc)
		tickerWg.Wait()

		// Step 2: Atomically close ingestion and detach any buffered tail.
		// After unlocking mu, Handle cannot observe stateRunning or call s.wg.Go.
		b.mu.Lock()
		b.state = stateDraining
		tail := b.batch
		b.batch = nil
		b.mu.Unlock()

		// Register Steps 4-5 in a defer before Step 3 so that even if the
		// synchronous tail export or onError panics, in-flight async exports
		// are still joined and state returns to stateStopped.
		defer func() {
			// Step 4: Join every async export goroutine spawned during this session
			// (structured concurrency: no goroutine can outlive Run).
			s.wg.Wait()

			// Step 5: Transition back to stateStopped only after all goroutines
			// have exited so a subsequent Run cannot overlap with this drain.
			b.mu.Lock()
			b.session = nil
			b.state = stateStopped
			b.mu.Unlock()
		}()

		// Step 3: Export the remaining tail synchronously on Run's goroutine
		// while still acquiring a slot from s.sem so total concurrent exports
		// never exceed maxExports.
		if len(tail) > 0 {
			s.sem <- struct{}{}
			b.export(s, tail)
		}
	}()

	return callback(ctx)
}

func (b *Batcher) flushLoop(s *runSession) {
	ticker := b.clock.Ticker(b.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopc:
			return
		case <-ticker.C():
			b.flush()
		}
	}
}

func (b *Batcher) flush() {
	b.mu.Lock()
	defer b.mu.Unlock()

	s := b.session
	// Evict bottom buffers that were never popped during the entire previous
	// flushInterval (including all idle buffers in complete idle).
	if k := min(s.minFree, len(s.free)); k > 0 {
		n := copy(s.free, s.free[k:])
		clear(s.free[n:])
		s.free = s.free[:n]
	}
	if len(b.batch) > 0 {
		b.dispatchLocked()
	} else {
		// Release any empty backing slice kept after a saturation drop so
		// complete idle reclaims all buffered memory.
		b.batch = nil
	}
	// Rotate the peak-size and idle-watermark window for the next interval.
	s.prevPeak = s.curPeak
	s.curPeak = 0
	s.minFree = len(s.free)
}

// dispatchLocked must be called with b.mu held while b.state == stateRunning
// and len(b.batch) > 0. It either hands off exclusive ownership of b.batch to
// an async export goroutine bound to the current runSession, or drops and
// clears b.batch in place if all maxExports slots are occupied.
func (b *Batcher) dispatchLocked() {
	s := b.session
	if len(b.batch) > s.curPeak {
		s.curPeak = len(b.batch)
	}
	select {
	case s.sem <- struct{}{}:
	default:
		// All export slots are busy: drop immediately without blocking Handle
		// and clear/reuse the backing array to avoid allocating under load.
		b.dropped += uint64(len(b.batch))
		clear(b.batch)
		b.batch = b.batch[:0]
		return
	}

	batch := b.batch
	b.batch = nil

	// s.wg.Go executes s.wg.Add(1) synchronously while b.mu is held and
	// b.state == stateRunning, establishing happens-before with Run's s.wg.Wait.
	s.wg.Go(func() {
		b.export(s, batch)
	})
}

func (b *Batcher) export(s *runSession, batch []traces.Record) {
	n := len(batch)
	var accounted bool
	defer func() {
		if !accounted {
			b.mu.Lock()
			b.failed += uint64(n)
			b.mu.Unlock()
		}
		<-s.sem
	}()
	exported, err := b.exp.Export(s.ctx, batch)
	exported = min(max(exported, 0), n)
	failed := n - exported

	// Clear Record pointers outside b.mu during normal export so GC can reclaim
	// spans immediately without holding b.mu during O(N) clearing. (Under drop
	// saturation, dispatchLocked clears in place to reuse the buffer without
	// allocating or re-acquiring b.mu.)
	clear(batch)
	batch = batch[:0]

	// Update counters and return reusable buffers before invoking onError so
	// callbacks calling Stats() observe the completed attempt without holding
	// b.mu across onError.
	b.mu.Lock()
	b.exported += uint64(exported)
	b.failed += uint64(failed)
	accounted = true
	if b.state == stateRunning && len(s.free) < b.maxExports {
		peak := max(n, s.prevPeak, s.curPeak)
		if cap(batch) <= b.minCap() || peak > cap(batch)/4 {
			s.free = append(s.free, batch)
		}
	}
	b.mu.Unlock()

	if err != nil && b.onError != nil {
		b.onError(s.ctx, err)
	}
}

// Stats returns a consistent point-in-time snapshot of the batcher’s counters.
func (b *Batcher) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Stats{
		Exported: b.exported,
		Dropped:  b.dropped,
		Failed:   b.failed,
	}
}
