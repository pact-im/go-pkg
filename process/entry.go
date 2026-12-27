package process

import (
	"cmp"
	"context"
	"strconv"
	"sync"
	"sync/atomic"
)

// EntryState represents the lifecycle state of a keyed entry in a [Table].
type EntryState uint8

const (
	// EntryAbsent indicates that no entry exists for the key.
	EntryAbsent EntryState = iota
	// EntryStopped indicates that the key is registered in the table without a
	// running process.
	EntryStopped
	// EntryStarting indicates that a process for the key is starting.
	EntryStarting
	// EntryRunning indicates that a process for the key is running and visible
	// to read-side lookups and leases.
	EntryRunning
	// EntryStopping indicates that a process for the key is draining leases and
	// shutting down.
	EntryStopping
)

// String returns a human-readable representation of s.
func (s EntryState) String() string {
	switch s {
	case EntryAbsent:
		return "absent"
	case EntryStopped:
		return "stopped"
	case EntryStarting:
		return "starting"
	case EntryRunning:
		return "running"
	case EntryStopping:
		return "stopping"
	default:
		return "process.EntryState(" + strconv.Itoa(int(s)) + ")"
	}
}

// tableCore holds the non-keyed lock and entry counter shared between a
// [Table] and its scoped [*Entry] handles.
type tableCore struct {
	mu        sync.RWMutex
	nonAbsent int
}

func (c *tableCore) setStateLocked[T Runner](sl *tableSlot[T], next EntryState) {
	wasPresent := sl.state != EntryAbsent
	nowPresent := next != EntryAbsent
	if !wasPresent && nowPresent {
		c.nonAbsent++
	} else if wasPresent && !nowPresent {
		c.nonAbsent--
	}
	sl.state = next
}

// Entry provides exclusive access to a single key inside a [Table.Edit],
// [Table.EditResult], or [Table.OnExit] callback. Calling any method on an
// Entry after its callback has returned panics.
type Entry[T Runner] struct {
	slot    *tableSlot[T]
	core    *tableCore
	runCtx  context.Context
	closing <-chan struct{}
	valid   atomic.Bool
}

func (e *Entry[T]) checkValid() {
	if !e.valid.Load() {
		panic("process: Entry used after callback returned")
	}
}

// State returns the entry’s current state ([EntryAbsent], [EntryStopped], or
// [EntryRunning]).
func (e *Entry[T]) State() EntryState {
	e.checkValid()
	e.core.mu.RLock()
	defer e.core.mu.RUnlock()
	return e.slot.state
}

// Value returns the running value and true if the entry is in [EntryRunning],
// or the zero value and false otherwise.
func (e *Entry[T]) Value() (T, bool) {
	e.checkValid()
	e.core.mu.RLock()
	defer e.core.mu.RUnlock()

	var zero T
	if e.slot.state != EntryRunning || e.slot.run == nil {
		return zero, false
	}
	return e.slot.run.inst, true
}

// Context returns the context passed to [Table.Run]. It remains uncanceled
// during graceful table shutdown and is canceled on forced shutdown.
func (e *Entry[T]) Context() context.Context {
	e.checkValid()
	return e.runCtx
}

// Closing returns a channel that is closed when the table begins shutting down.
// Callbacks that wait on external events may select on Closing to exit early
// during graceful shutdown.
func (e *Entry[T]) Closing() <-chan struct{} {
	e.checkValid()
	return e.closing
}

// PutStopped registers an absent key in [EntryStopped]. It is idempotent if the
// entry is already [EntryStopped] and returns [ErrInvalidState] if the entry is
// [EntryRunning].
func (e *Entry[T]) PutStopped() error {
	e.checkValid()
	e.core.mu.Lock()
	defer e.core.mu.Unlock()

	switch e.slot.state {
	case EntryAbsent:
		e.core.setStateLocked(e.slot, EntryStopped)
		return nil
	case EntryStopped:
		return nil
	default:
		return ErrInvalidState
	}
}

// Start launches inst under [Entry.Context] and waits for its startup using
// ctx. It transitions [EntryAbsent] or [EntryStopped] to [EntryRunning] on
// success, or restores the previous state and drops inst on failure.
//
// Start returns [ErrInvalidState] if the entry is already [EntryRunning].
func (e *Entry[T]) Start(ctx context.Context, inst T) error {
	e.checkValid()

	e.core.mu.Lock()
	prev := e.slot.state
	if prev != EntryAbsent && prev != EntryStopped {
		e.core.mu.Unlock()
		return ErrInvalidState
	}
	proc := New(e.runCtx, inst)
	run := &activeRun[T]{proc: proc, inst: inst}
	e.slot.run = run
	e.core.setStateLocked(e.slot, EntryStarting)
	e.core.mu.Unlock()

	if err := proc.Start(ctx); err != nil {
		e.core.mu.Lock()
		e.slot.run = nil
		e.core.setStateLocked(e.slot, prev)
		e.core.mu.Unlock()
		return err
	}

	e.core.mu.Lock()
	e.core.setStateLocked(e.slot, EntryRunning)
	e.slot.spawnWatcher(run)
	e.core.mu.Unlock()
	return nil
}

// Stop drains active leases, stops the running process using ctx, drops the
// stored value, and leaves the entry in [EntryStopped].
//
// Stop is idempotent on [EntryStopped] and returns [ErrNotFound] on
// [EntryAbsent].
func (e *Entry[T]) Stop(ctx context.Context) error {
	e.checkValid()
	return e.stopTo(ctx, EntryStopped, false)
}

// Remove stops any running process using ctx, drops the stored value, and
// removes the entry ([EntryAbsent]). Remove is idempotent on [EntryAbsent].
func (e *Entry[T]) Remove(ctx context.Context) error {
	e.checkValid()
	return e.stopTo(ctx, EntryAbsent, true)
}

func (e *Entry[T]) stopTo(ctx context.Context, target EntryState, allowAbsent bool) error {
	e.core.mu.Lock()
	switch e.slot.state {
	case EntryAbsent:
		e.core.mu.Unlock()
		if allowAbsent {
			return nil
		}
		return ErrNotFound
	case EntryStopped:
		e.core.setStateLocked(e.slot, target)
		e.core.mu.Unlock()
		return nil
	case EntryRunning:
		run := e.slot.run
		e.core.setStateLocked(e.slot, EntryStopping)
		run.rundown.Close()
		e.core.mu.Unlock()

		drainErr := run.rundown.Wait(ctx)
		stopErr := run.proc.Stop(ctx)

		e.core.mu.Lock()
		e.slot.run = nil
		e.core.setStateLocked(e.slot, target)
		e.core.mu.Unlock()

		return cmp.Or(stopErr, drainErr)
	default:
		e.core.mu.Unlock()
		return ErrInvalidState
	}
}
