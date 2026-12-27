package clock

import (
	"context"
	"time"
)

// Sleep pauses the current goroutine until at least duration d has elapsed
// according to c or done is closed, whichever happens first. It returns true if
// d elapsed, or false if done was closed first.
//
// If done is nil, Sleep waits unconditionally for d. If done is already closed,
// Sleep returns false immediately, even if d <= 0. If done is not closed and
// d <= 0, Sleep returns true immediately without allocating a timer.
func (c *Clock) Sleep(d time.Duration, done <-chan struct{}) bool {
	select {
	case <-done:
		return false
	default:
	}
	if d <= 0 {
		return true
	}

	t := c.Timer(d)
	defer t.Stop()

	select {
	case <-done:
		return false
	case <-t.C():
		return true
	}
}

// SleepContext waits for at least duration d to elapse according to c, or until
// ctx is done. It returns ctx.Err() if ctx is canceled before d elapses, and
// nil otherwise.
//
// If ctx is already canceled when SleepContext is called, SleepContext returns
// ctx.Err() immediately, even if d <= 0. If ctx is not canceled and d <= 0,
// SleepContext returns nil immediately without allocating a timer.
func (c *Clock) SleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if !c.Sleep(d, ctx.Done()) {
		return ctx.Err()
	}
	return nil
}
