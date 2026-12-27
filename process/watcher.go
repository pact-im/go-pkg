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
// Lock order: slot.lock -> tableCore.mu -> Process.mu. tableCore.mu is a leaf
// lock and is never held across channel waits, process Start/Stop, or user
// callbacks.
type tableSlot[T Runner] struct {
	lock         chan struct{} // cap 1; ctx-cancelable per-key mutex
	spawnWatcher func(run *activeRun[T])

	// Protected by tableCore.mu:
	state EntryState
	run   *activeRun[T]
	refs  int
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

func (t *Table[K, T]) releaseSlotRef(key K, sl *tableSlot[T]) {
	t.core.mu.Lock()
	t.releaseSlotRefLocked(key, sl)
	t.core.mu.Unlock()
}

func (t *Table[K, T]) releaseSlotRefLocked(key K, sl *tableSlot[T]) {
	sl.refs--
	if sl.refs == 0 && sl.state == EntryAbsent {
		delete(t.slots, key)
	}
}

func (t *Table[K, T]) finishActiveOp(key K, sl *tableSlot[T]) {
	t.core.mu.Lock()
	<-sl.lock
	t.releaseSlotRefLocked(key, sl)
	t.activeOps--
	if t.phase == tableClosing && t.activeOps == 0 {
		close(t.opsDrained)
	}
	t.core.mu.Unlock()
}

// spawnWatcherLocked registers and spawns the exit watcher for run. Caller must
// hold t.core.mu and an activeOp so Table.Run cannot reach watchers.Wait
// concurrently.
func (t *Table[K, T]) spawnWatcherLocked(key K, sl *tableSlot[T], run *activeRun[T]) {
	t.watchers.Add(1)
	go t.watchExit(key, sl, run)
}

func (t *Table[K, T]) watchExit(key K, sl *tableSlot[T], run *activeRun[T]) {
	defer t.watchers.Done()

	<-run.proc.Done()

	t.core.mu.Lock()
	if t.phase != tableOpen || sl.run != run || sl.state != EntryRunning {
		t.core.mu.Unlock()
		return
	}
	sl.refs++
	closing := t.closing
	t.core.mu.Unlock()

	select {
	case sl.lock <- struct{}{}:
	case <-closing:
		t.releaseSlotRef(key, sl)
		return
	}

	t.core.mu.Lock()
	if t.phase != tableOpen || sl.run != run || sl.state != EntryRunning {
		<-sl.lock
		t.releaseSlotRefLocked(key, sl)
		t.core.mu.Unlock()
		return
	}
	run.rundown.Close()
	sl.run = nil
	t.core.setStateLocked(sl, EntryStopped)
	onExit := t.OnExit
	if onExit == nil {
		<-sl.lock
		t.releaseSlotRefLocked(key, sl)
		t.core.mu.Unlock()
		return
	}
	t.activeOps++
	runCtx := t.runCtx
	t.core.mu.Unlock()

	defer t.finishActiveOp(key, sl)

	e := t.openEntry(runCtx, sl, closing)
	defer e.valid.Store(false)
	onExit(runCtx, key, e, run.inst, run.proc.Err())
}
