package clock

import (
	"context"
	"time"
)

// Sleep pauses the current goroutine for at least duration d according to c. A
// negative or zero duration causes Sleep to return immediately.
//
// When c uses [System], Sleep delegates directly to [time.Sleep].
func (c *Clock) Sleep(d time.Duration) {
	if d <= 0 {
		return
	}
	if _, ok := c.sched().(runtimeClock); ok {
		time.Sleep(d)
		return
	}
	<-c.Timer(d).C()
}

// SleepContext waits for at least duration d to elapse according to c, or until
// ctx is done. It returns ctx.Err() if ctx is canceled before d elapses, and
// nil otherwise.
//
// If ctx is already canceled when SleepContext is called, SleepContext returns
// ctx.Err() immediately, even if d <= 0. If ctx is not canceled and d <= 0,
// SleepContext returns nil immediately without allocating a timer.
func (c *Clock) SleepContext(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	if ctx.Done() == nil {
		c.Sleep(d)
		return nil
	}

	t := c.Timer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}
