package process

import (
	"context"
	"sync"
	"sync/atomic"
)

const (
	rundownDrainBit uint64 = 1 << 63
	rundownMask     uint64 = ^rundownDrainBit
)

var closedChan = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// Rundown coordinates one-shot graceful draining of active references to a
// resource (rundown protection). Callers pin the resource with [Rundown.Acquire]
// and unpin it with [Rundown.Release] (or spawn tracked goroutines with
// [Rundown.Go]). Once [Rundown.Close] is called, subsequent [Rundown.Acquire]
// and [Rundown.Go] calls fail, and the channel returned by [Rundown.Done] is
// closed as soon as all active references have been released.
//
// The zero value of Rundown is ready for use. A Rundown must not be copied
// after first use.
type Rundown struct {
	// state packs a 63-bit active reference count in bits 0..62 and a
	// monotonic draining flag in bit 63 (rundownDrainBit).
	state   atomic.Uint64
	mu      sync.Mutex
	drained chan struct{}
}

// Acquire increments the active reference count and reports whether the
// reference was acquired. It returns false once [Rundown.Close] has been
// called. Every successful Acquire must be paired with a [Rundown.Release].
func (r *Rundown) Acquire() bool {
	for {
		cur := r.state.Load()
		if cur&rundownDrainBit != 0 {
			return false
		}
		if r.state.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

// Release decrements the active reference count. If [Rundown.Close] has been
// called and this was the last active reference, the [Rundown.Done] channel is
// closed. Release panics if the active reference count is already zero.
func (r *Rundown) Release() {
	next := r.state.Add(^uint64(0))
	if next&rundownMask == rundownMask {
		panic("process: negative Rundown counter")
	}
	if next == rundownDrainBit {
		r.closeDrained()
	}
}

// Go atomically acquires a reference and starts fn in a new goroutine,
// releasing the reference when fn returns. If [Rundown.Close] has already been
// called, Go returns false without starting a goroutine.
func (r *Rundown) Go(fn func()) bool {
	if !r.Acquire() {
		return false
	}
	go func() {
		defer r.Release()
		fn()
	}()
	return true
}

// Close transitions the Rundown into the draining state, rejecting future
// [Rundown.Acquire] and [Rundown.Go] calls. If no references are currently
// active, the [Rundown.Done] channel is closed immediately. Close is idempotent
// and returns true only for the first call that transitions it to closed.
func (r *Rundown) Close() bool {
	old := r.state.Or(rundownDrainBit)
	if old == 0 {
		r.closeDrained()
	}
	return old&rundownDrainBit == 0
}

// Done returns a channel that is closed once [Rundown.Close] has been called
// and all active references have been released.
func (r *Rundown) Done() <-chan struct{} {
	if r.state.Load() == rundownDrainBit {
		return closedChan
	}
	r.mu.Lock()
	if r.drained == nil {
		r.drained = make(chan struct{})
	}
	ch := r.drained
	r.mu.Unlock()
	return ch
}

// Wait blocks until [Rundown.Close] has been called and all active references
// have been released, or until ctx is canceled. If the rundown is already
// drained, Wait returns nil even if ctx is already canceled.
func (r *Rundown) Wait(ctx context.Context) error {
	done := r.Done()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Len returns the current number of active references.
func (r *Rundown) Len() int {
	return int(r.state.Load() & rundownMask)
}

// Closed reports whether [Rundown.Close] has been called.
func (r *Rundown) Closed() bool {
	return r.state.Load()&rundownDrainBit != 0
}

func (r *Rundown) closeDrained() {
	r.mu.Lock()
	if r.drained == nil {
		r.drained = closedChan
	} else {
		close(r.drained)
	}
	r.mu.Unlock()
}
