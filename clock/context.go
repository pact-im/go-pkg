package clock

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// DeadlineScheduler is an optional interface implemented by a [Scheduler] that
// provides a native implementation of [Clock.WithDeadlineCause].
type DeadlineScheduler interface {
	Scheduler

	// WithDeadlineCause returns a derived context that is canceled when the
	// clock reaches deadline d, when the returned cancel function is called, or
	// when parent is canceled, whichever happens first.
	WithDeadlineCause(parent context.Context, d time.Time, cause error) (context.Context, context.CancelFunc)
}

// WithDeadline returns a derived context that is canceled when c reaches
// deadline d, when the returned cancel function is called, or when the parent
// context’s Done channel is closed, whichever happens first.
//
// If the underlying [Scheduler] implements [DeadlineScheduler] (including
// [System]), WithDeadline delegates to it. Canceling this context releases
// resources associated with it, so callers should invoke cancel as soon as
// operations running in this context complete.
func (c *Clock) WithDeadline(parent context.Context, d time.Time) (context.Context, context.CancelFunc) {
	return c.WithDeadlineCause(parent, d, nil)
}

// WithDeadlineCause behaves like [Clock.WithDeadline] but also sets the cause
// of the returned context when the deadline is exceeded. The returned
// [context.CancelFunc] does not set the cause.
//
// If the underlying [Scheduler] implements [DeadlineScheduler] (including
// [System]), WithDeadlineCause delegates directly to it.
func (c *Clock) WithDeadlineCause(parent context.Context, d time.Time, cause error) (context.Context, context.CancelFunc) {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	if ds, ok := c.sched().(DeadlineScheduler); ok {
		return ds.WithDeadlineCause(parent, d, cause)
	}
	return c.withDeadlineCause(parent, d, c.Until(d), cause)
}

// WithTimeout returns a derived context that is canceled after timeout elapses
// according to c, when the returned cancel function is called, or when the
// parent context’s Done channel is closed, whichever happens first.
//
// If the underlying [Scheduler] implements [DeadlineScheduler] (including
// [System]), WithTimeout delegates to it.
func (c *Clock) WithTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return c.WithTimeoutCause(parent, timeout, nil)
}

// WithTimeoutCause behaves like [Clock.WithTimeout] but also sets the cause of
// the returned context when the timeout expires. The returned
// [context.CancelFunc] does not set the cause.
//
// If the underlying [Scheduler] implements [DeadlineScheduler] (including
// [System]), WithTimeoutCause delegates to it with c.Now().Add(timeout).
func (c *Clock) WithTimeoutCause(parent context.Context, timeout time.Duration, cause error) (context.Context, context.CancelFunc) {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	if ds, ok := c.sched().(DeadlineScheduler); ok {
		return ds.WithDeadlineCause(parent, c.Now().Add(timeout), cause)
	}
	return c.withDeadlineCause(parent, c.Now().Add(timeout), timeout, cause)
}

func (c *Clock) withDeadlineCause(
	parent context.Context,
	deadline time.Time,
	dur time.Duration,
	cause error,
) (context.Context, context.CancelFunc) {
	if cur, ok := parent.Deadline(); ok && cur.Before(deadline) {
		return context.WithCancel(parent)
	}

	// inner carries parent’s values and stdlib’s internal cancelCtx key so
	// context.Cause and context.AfterFunc work without extra goroutines.
	// Exposing deadlineCtx’s own Done channel ensures stdlib children attach
	// via deadlineCtx.AfterFunc rather than directly to inner.
	inner, innerCancel := context.WithCancelCause(context.WithoutCancel(parent))
	d := &deadlineCtx{
		inner:       inner,
		innerCancel: innerCancel,
		deadline:    deadline,
		done:        make(chan struct{}),
	}

	// Match context.WithDeadlineCause: an already-canceled parent takes
	// precedence over an already-elapsed deadline.
	if err := parent.Err(); err != nil {
		d.finish(err, context.Cause(parent))
		return d, func() {}
	}
	if dur <= 0 {
		d.finish(context.DeadlineExceeded, cause)
		return d, func() {}
	}

	var stopParent func() bool
	if parent.Done() != nil {
		stopParent = context.AfterFunc(parent, func() {
			d.finish(parent.Err(), context.Cause(parent))
		})
	}
	ev := c.Schedule(dur, func(time.Time) {
		d.finish(context.DeadlineExceeded, cause)
	})

	d.mu.Lock()
	if d.err.Load() != nil {
		d.mu.Unlock()
		ev.Stop()
		if stopParent != nil {
			stopParent()
		}
		return d, func() {}
	}
	d.stopParent = stopParent
	d.event = ev
	d.mu.Unlock()

	return d, func() {
		d.finish(context.Canceled, nil)
	}
}

type deadlineCtx struct {
	inner       context.Context
	innerCancel context.CancelCauseFunc
	deadline    time.Time
	done        chan struct{}

	err atomic.Pointer[error]

	mu         sync.Mutex
	event      Event
	stopParent func() bool
}

func (d *deadlineCtx) Deadline() (time.Time, bool) {
	return d.deadline, true
}

func (d *deadlineCtx) Done() <-chan struct{} {
	return d.done
}

func (d *deadlineCtx) Err() error {
	if p := d.err.Load(); p != nil {
		// Ensure Done is already closed before returning a non-nil error.
		<-d.done
		return *p
	}
	return nil
}

func (d *deadlineCtx) Value(key any) any {
	return d.inner.Value(key)
}

// AfterFunc implements context’s internal afterFuncer interface so derived
// contexts and context.AfterFunc attach without spawning a watcher goroutine.
func (d *deadlineCtx) AfterFunc(f func()) func() bool {
	return context.AfterFunc(d.inner, f)
}

func (d *deadlineCtx) finish(err, cause error) {
	if cause == nil {
		cause = err
	}

	d.mu.Lock()
	if d.err.Load() != nil {
		d.mu.Unlock()
		return
	}
	d.err.Store(&err)
	// Cancel inner before closing done so both <-d.Done() waiters and AfterFunc
	// callbacks observe d.Err() and context.Cause(d).
	d.innerCancel(cause)
	close(d.done)
	ev := d.event
	d.event = nil
	stopParent := d.stopParent
	d.stopParent = nil
	d.mu.Unlock()

	if ev != nil {
		ev.Stop()
	}
	if stopParent != nil {
		stopParent()
	}
}
