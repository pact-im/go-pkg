package process

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"sync"
	"sync/atomic"
)

type tablePhase uint8

const (
	tableIdle tablePhase = iota
	tableOpen
	tableClosing
)

// Table manages a dynamic keyed collection of [Runner] instances and implements
// [Runner]. Its zero value is ready to use.
//
// A Table can be run repeatedly in sequence. Concurrent [Table.Run] calls are
// rejected with [ErrInvalidState].
type Table[K comparable, T Runner] struct {
	// OnExit is called when a running entry exits on its own (without an
	// explicit [Entry.Stop], [Entry.Remove], or table shutdown). It runs under
	// the key’s exclusive lock after the entry has been reset to [EntryStopped]
	// with its stored value cleared. It does not wait for active leases from the
	// exited run because the process has already terminated.
	//
	// Inside OnExit, callers may inspect inst and err and use e to remove or
	// restart the entry without deadlocking. OnExit must not be modified while
	// [Table.Run] is active.
	OnExit func(ctx context.Context, key K, e *Entry[T], inst T, err error)

	core       tableCore
	phase      tablePhase
	runCtx     context.Context
	closing    chan struct{}
	activeOps  int
	opsDrained chan struct{}
	slots      map[K]*tableSlot[T]

	waiters  sync.WaitGroup
	watchers sync.WaitGroup
}

// Run opens the table, invokes callback, and shuts down all remaining entries
// when callback returns.
//
// When callback returns, the table begins shutting down: new operations fail
// with [ErrClosed], queued lock waiters wake immediately with [ErrClosed], and
// [Entry.Closing] is closed. Already-executing callbacks finish before
// remaining running entries have their leases drained and are stopped
// concurrently using ctx.
//
// Run returns callback’s error if non-nil, otherwise the combined errors from
// stopping remaining entries. Calling Run concurrently returns
// [ErrInvalidState].
func (t *Table[K, T]) Run(ctx context.Context, callback Callback) error {
	t.core.mu.Lock()
	if t.phase != tableIdle {
		t.core.mu.Unlock()
		return ErrInvalidState
	}
	t.phase = tableOpen
	t.runCtx = ctx
	t.closing = make(chan struct{})
	t.opsDrained = make(chan struct{})
	if t.slots == nil {
		t.slots = make(map[K]*tableSlot[T])
	}
	t.core.mu.Unlock()

	cbErr := callback(ctx)

	t.core.mu.Lock()
	t.phase = tableClosing
	close(t.closing)
	opsDone := t.opsDrained
	if t.activeOps == 0 {
		close(opsDone)
	}
	t.core.mu.Unlock()

	// Wait for in-flight Edit/EditResult/OnExit operations to finish.
	<-opsDone

	// Snapshot all remaining running processes and clear all entries.
	t.core.mu.Lock()
	var running []*activeRun[T]
	for key, sl := range t.slots {
		if sl.state == EntryRunning && sl.run != nil {
			run := sl.run
			run.rundown.Close()
			running = append(running, run)
		}
		sl.run = nil
		t.core.setStateLocked(sl, EntryAbsent)
		if sl.refs == 0 {
			delete(t.slots, key)
		}
	}
	t.core.mu.Unlock()

	// Drain leases and stop remaining processes concurrently.
	stopErrs := make([]error, len(running))
	var stopWG sync.WaitGroup
	for i, run := range running {
		stopWG.Go(func() {
			drainErr := run.rundown.Wait(ctx)
			stopErrs[i] = cmp.Or(run.proc.Stop(ctx), drainErr)
		})
	}
	stopWG.Wait()

	// Ensure all aborted waiters and exit watchers have released slot refs.
	t.waiters.Wait()
	t.watchers.Wait()

	t.core.mu.Lock()
	t.runCtx = nil
	t.closing = nil
	t.opsDrained = nil
	t.phase = tableIdle
	t.core.mu.Unlock()

	return cmp.Or(cbErr, errors.Join(stopErrs...))
}

// Edit acquires the exclusive per-key lock for key and invokes fn with a scoped
// [*Entry] handle. It is safe for concurrent use across the same or different
// keys.
//
// Edit returns [ErrClosed] if the table is not running or enters shutdown while
// waiting for the key’s lock, or ctx.Err() if ctx expires while waiting for the
// lock. Otherwise it returns fn’s error.
//
// The [*Entry] handle passed to fn is valid only until fn returns; calling its
// methods afterward panics.
func (t *Table[K, T]) Edit(ctx context.Context, key K, fn func(context.Context, *Entry[T]) error) error {
	t.core.mu.Lock()
	if t.phase != tableOpen {
		t.core.mu.Unlock()
		return ErrClosed
	}
	sl := t.slots[key]
	if sl == nil {
		sl = &tableSlot[T]{lock: make(chan struct{}, 1)}
		sl.spawnWatcher = func(run *activeRun[T]) { t.spawnWatcherLocked(key, sl, run) }
		t.slots[key] = sl
	}
	sl.refs++
	closing := t.closing
	t.waiters.Add(1)
	t.core.mu.Unlock()

	defer t.waiters.Done()

	// Wait for the per-key lock, waking immediately on shutdown or ctx cancel.
	select {
	case sl.lock <- struct{}{}:
	case <-closing:
		t.releaseSlotRef(key, sl)
		return ErrClosed
	case <-ctx.Done():
		t.releaseSlotRef(key, sl)
		return ctx.Err()
	}

	t.core.mu.Lock()
	if t.phase != tableOpen {
		<-sl.lock
		t.releaseSlotRefLocked(key, sl)
		t.core.mu.Unlock()
		return ErrClosed
	}
	t.activeOps++
	runCtx := t.runCtx
	t.core.mu.Unlock()

	e := t.openEntry(runCtx, sl, closing)
	defer func() {
		e.valid.Store(false)
		t.finishActiveOp(key, sl)
	}()

	return fn(ctx, e)
}

// EditResult is like [Table.Edit], but returns a typed result from fn.
func (t *Table[K, T]) EditResult[R any](ctx context.Context, key K, fn func(context.Context, *Entry[T]) (R, error)) (R, error) {
	var res R
	err := t.Edit(ctx, key, func(ctx context.Context, e *Entry[T]) error {
		var err error
		res, err = fn(ctx, e)
		return err
	})
	return res, err
}

// Start is a convenience wrapper around [Table.Edit] and [Entry.Start].
func (t *Table[K, T]) Start(ctx context.Context, key K, inst T) error {
	return t.Edit(ctx, key, func(ctx context.Context, e *Entry[T]) error {
		return e.Start(ctx, inst)
	})
}

// Stop is a convenience wrapper around [Table.Edit] and [Entry.Stop].
func (t *Table[K, T]) Stop(ctx context.Context, key K) error {
	return t.Edit(ctx, key, func(ctx context.Context, e *Entry[T]) error {
		return e.Stop(ctx)
	})
}

// Remove is a convenience wrapper around [Table.Edit] and [Entry.Remove].
func (t *Table[K, T]) Remove(ctx context.Context, key K) error {
	return t.Edit(ctx, key, func(ctx context.Context, e *Entry[T]) error {
		return e.Remove(ctx)
	})
}

// Get returns the running value for key without acquiring the per-key lock or
// taking a lease. It returns [ErrClosed] if the table is not open,
// [ErrNotFound] if key is absent, and [ErrNotRunning] if key exists but is not
// in [EntryRunning].
func (t *Table[K, T]) Get(key K) (T, error) {
	t.core.mu.RLock()
	defer t.core.mu.RUnlock()

	run, err := t.lookupRunningLocked(key)
	if err != nil {
		var zero T
		return zero, err
	}
	return run.inst, nil
}

// Acquire returns the running value for key together with an idempotent release
// function. While at least one lease is held, graceful stops, removals, and
// table shutdown wait for leases to be released (bounded by their context)
// before stopping the process. Spontaneous exits do not wait for active leases
// because the process has already exited.
//
// Acquire returns [ErrClosed] if the table is not open, [ErrNotFound] if key is
// absent, and [ErrNotRunning] if key exists but is not in [EntryRunning].
func (t *Table[K, T]) Acquire(key K) (T, func(), error) {
	run, err := t.acquireRun(key)
	if err != nil {
		var zero T
		return zero, nil, err
	}
	var released atomic.Bool
	release := func() {
		if released.CompareAndSwap(false, true) {
			run.rundown.Release()
		}
	}
	return run.inst, release, nil
}

// Use acquires a draining lease on key, invokes fn with the running value, and
// releases the lease when fn returns.
func (t *Table[K, T]) Use(key K, fn func(T) error) error {
	run, err := t.acquireRun(key)
	if err != nil {
		return err
	}
	defer run.rundown.Release()
	return fn(run.inst)
}

// UseResult is like [Table.Use], but returns a typed result from fn.
func (t *Table[K, T]) UseResult[R any](key K, fn func(T) (R, error)) (R, error) {
	run, err := t.acquireRun(key)
	if err != nil {
		var zero R
		return zero, err
	}
	defer run.rundown.Release()
	return fn(run.inst)
}

// State returns the current lifecycle state of key, or [EntryAbsent] if key is
// not present in the table.
func (t *Table[K, T]) State(key K) EntryState {
	t.core.mu.RLock()
	defer t.core.mu.RUnlock()

	if sl := t.slots[key]; sl != nil {
		return sl.state
	}
	return EntryAbsent
}

// Len returns the number of non-absent entries currently in the table.
func (t *Table[K, T]) Len() int {
	t.core.mu.RLock()
	defer t.core.mu.RUnlock()
	return t.core.nonAbsent
}

// All returns an iterator over a point-in-time snapshot of all non-absent
// entries in the table. The internal lock is released before yielding, so loop
// bodies may safely mutate the table or break early without deadlocking.
func (t *Table[K, T]) All() iter.Seq2[K, EntryState] {
	return func(yield func(K, EntryState) bool) {
		type item struct {
			key   K
			state EntryState
		}

		t.core.mu.RLock()
		items := make([]item, 0, t.core.nonAbsent)
		for k, sl := range t.slots {
			if sl.state != EntryAbsent {
				items = append(items, item{key: k, state: sl.state})
			}
		}
		t.core.mu.RUnlock()

		for _, it := range items {
			if !yield(it.key, it.state) {
				return
			}
		}
	}
}

func (t *Table[K, T]) lookupRunningLocked(key K) (*activeRun[T], error) {
	if t.phase != tableOpen {
		return nil, ErrClosed
	}
	sl := t.slots[key]
	if sl == nil || sl.state == EntryAbsent {
		return nil, ErrNotFound
	}
	if sl.state != EntryRunning || sl.run == nil {
		return nil, ErrNotRunning
	}
	return sl.run, nil
}

func (t *Table[K, T]) acquireRun(key K) (*activeRun[T], error) {
	t.core.mu.RLock()
	defer t.core.mu.RUnlock()

	run, err := t.lookupRunningLocked(key)
	if err != nil {
		return nil, err
	}
	// Holding t.core.mu.RLock while sl.state == EntryRunning excludes
	// run.rundown.Close (which runs under t.core.mu.Lock as the slot leaves
	// EntryRunning), so Acquire always succeeds.
	_ = run.rundown.Acquire()
	return run, nil
}
