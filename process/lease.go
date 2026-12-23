package process

import (
	"context"
	"sync/atomic"
)

const drainBit uint64 = 1 << 63

// activeRun isolates lease tracking per run generation so leases that outlive a
// timed-out stop cannot interfere with a subsequent run on the same key.
//
// state packs a 63-bit active lease count in bits 0..62 and a monotonic drain
// bit in bit 63 (drainBit). acquire runs under tableCore.mu.RLock while the
// slot is EntryRunning; startDrain runs under tableCore.mu.Lock as the slot
// leaves EntryRunning. Because the locks exclude concurrent acquire and
// startDrain, acquire is wait-free and the last release (or startDrain itself
// if the count was already 0) closes drained exactly once.
type activeRun[T Runner] struct {
	proc    *Process
	inst    T
	state   atomic.Uint64
	drained chan struct{}
}

func newActiveRun[T Runner](proc *Process, inst T) *activeRun[T] {
	return &activeRun[T]{
		proc:    proc,
		inst:    inst,
		drained: make(chan struct{}),
	}
}

// acquire increments the lease count. Callers must hold tableCore.mu.RLock
// while the slot is EntryRunning so startDrain cannot run concurrently.
func (r *activeRun[T]) acquire() {
	r.state.Add(1)
}

// release decrements the lease count and closes drained if draining is active
// and this was the last lease.
func (r *activeRun[T]) release() {
	if r.state.Add(^uint64(0)) == drainBit {
		close(r.drained)
	}
}

// startDrain marks the run as draining and closes drained immediately if no
// leases are held. Callers must invoke startDrain at most once per activeRun.
func (r *activeRun[T]) startDrain() {
	if r.state.Or(drainBit) == 0 {
		close(r.drained)
	}
}

// drain waits until all active leases on r are released or ctx is canceled.
func (r *activeRun[T]) drain(ctx context.Context) error {
	select {
	case <-r.drained:
		return nil
	default:
	}
	select {
	case <-r.drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
