package process

import "context"

// activeRun isolates lease tracking per run generation so leases that outlive a
// timed-out stop cannot interfere with a subsequent run on the same key.
//
// Callers acquire rundown under tableCore.mu.RLock while the slot is
// EntryRunning and close it under tableCore.mu.Lock as the slot leaves
// EntryRunning, so rundown.Acquire cannot observe a closed rundown.
type activeRun[T Runner] struct {
	proc    *Process
	inst    T
	rundown Rundown
}

// tableSlot holds per-key synchronization and state.
//
// Lock order: sl.locked (logical per-key lock) -> tableCore.mu -> Process.mu.
// tableCore.mu is a leaf lock and is never held across channel waits, process
// Start/Stop, or user callbacks. Callers release sl.locked before ops.Release.
type tableSlot[T Runner] struct {
	spawnWatcher func(run *activeRun[T])

	// Protected by tableCore.mu:
	locked   bool
	unlocked chan struct{}
	state    EntryState
	run      *activeRun[T]
	refs     int
}

func (t *Table[K, T]) slotLocked(key K) *tableSlot[T] {
	sl := t.slots[key]
	if sl == nil {
		sl = &tableSlot[T]{}
		sl.spawnWatcher = func(run *activeRun[T]) { t.spawnWatcherLocked(key, sl, run) }
		t.slots[key] = sl
	}
	return sl
}

func (t *Table[K, T]) openEntry(runCtx context.Context, sl *tableSlot[T], closing <-chan struct{}) *Entry[T] {
	e := &Entry[T]{
		slot:    sl,
		core:    &t.core,
		runCtx:  runCtx,
		closing: closing,
	}
	e.valid.Store(true)
	return e
}

func (t *Table[K, T]) releaseSlotRefLocked(key K, sl *tableSlot[T]) {
	sl.refs--
	if sl.refs == 0 && sl.state == EntryAbsent {
		delete(t.slots, key)
	}
}

// waitUnlockedLocked releases t.core.mu, waits until sl is unlocked, closing
// closes, or ctx is canceled, and re-acquires t.core.mu.
func (t *Table[K, T]) waitUnlockedLocked(ctx context.Context, sl *tableSlot[T], closing <-chan struct{}) error {
	if sl.unlocked == nil {
		sl.unlocked = make(chan struct{})
	}
	ch := sl.unlocked
	t.core.mu.Unlock()

	var err error
	select {
	case <-ch:
	case <-closing:
		err = ErrClosed
	case <-ctx.Done():
		err = ctx.Err()
	}

	t.core.mu.Lock()
	return err
}

func (t *Table[K, T]) unlockSlot(key K, sl *tableSlot[T]) {
	t.core.mu.Lock()
	sl.locked = false
	if sl.unlocked != nil {
		close(sl.unlocked)
		sl.unlocked = nil
	}
	t.releaseSlotRefLocked(key, sl)
	t.core.mu.Unlock()
}

// spawnWatcherLocked registers and spawns the exit watcher for run. Caller must
// hold t.core.mu and an active ops reference so Table.Run cannot reach
// watchers.Wait concurrently.
func (t *Table[K, T]) spawnWatcherLocked(key K, sl *tableSlot[T], run *activeRun[T]) {
	ops, closing := t.ops, t.closing
	t.watchers.Go(func() {
		t.watchExit(key, sl, run, ops, closing)
	})
}

func (t *Table[K, T]) watchExit(
	key K,
	sl *tableSlot[T],
	run *activeRun[T],
	ops *Rundown,
	closing <-chan struct{},
) {
	<-run.proc.Done()

	t.core.mu.Lock()
	if ops.Closed() || sl.run != run || sl.state != EntryRunning {
		t.core.mu.Unlock()
		return
	}
	sl.refs++
	for sl.locked {
		if err := t.waitUnlockedLocked(context.Background(), sl, closing); err != nil ||
			ops.Closed() || sl.run != run || sl.state != EntryRunning {
			t.releaseSlotRefLocked(key, sl)
			t.core.mu.Unlock()
			return
		}
	}

	run.rundown.Close()
	sl.run = nil
	t.core.setStateLocked(sl, EntryStopped)
	onExit := t.OnExit
	if onExit == nil {
		t.releaseSlotRefLocked(key, sl)
		t.core.mu.Unlock()
		return
	}
	// ops.Closed() was checked under t.core.mu and Table.Run closes ops under
	// t.core.mu, so Acquire always succeeds here.
	_ = ops.Acquire()
	sl.locked = true
	runCtx := t.runCtx
	t.core.mu.Unlock()

	defer func() {
		t.unlockSlot(key, sl)
		ops.Release()
	}()

	e := t.openEntry(runCtx, sl, closing)
	defer e.valid.Store(false)
	onExit(runCtx, key, e, run.inst, run.proc.Err())
}
