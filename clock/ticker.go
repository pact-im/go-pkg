package clock

import "time"

// TickerScheduler is an optional interface implemented by a [Scheduler] that
// provides a native implementation of [Clock.Ticker].
type TickerScheduler interface {
	Scheduler

	// Ticker returns a new [Ticker] containing a channel that delivers the
	// current time at intervals of duration d. The ticker adjusts intervals or
	// drops ticks to make up for slow receivers. The duration d must be greater
	// than zero; otherwise, Ticker panics.
	Ticker(d time.Duration) Ticker
}

// A Ticker holds a channel that delivers “ticks” of a clock at intervals.
//
// Stop and Reset discard any unread tick buffered in C, so callers never
// observe a stale tick after Stop or Reset returns.
type Ticker interface {
	// C returns the channel on which ticks are delivered. Callers must not
	// depend on cap(C()) or len(C()).
	C() <-chan time.Time

	// Stop turns off the ticker and discards any unread tick in C. After Stop
	// returns, no more ticks will be delivered. Stop does not close C, to
	// prevent a concurrent goroutine reading from C from observing a spurious
	// zero value.
	Stop()

	// Reset stops the ticker, discards any unread tick in C, and resets its
	// period to d. The next tick arrives after the new period elapses. The
	// duration d must be greater than zero; otherwise, Reset panics.
	Reset(d time.Duration)
}

// Ticker returns a new [Ticker] that sends the current time on its channel
// after each period d. The ticker adjusts intervals or drops ticks to make up
// for slow receivers. The duration d must be greater than zero; otherwise,
// Ticker panics.
//
// If the underlying [Scheduler] does not implement [TickerScheduler], Ticker
// builds a portable ticker over [Scheduler.Schedule]. Always call Stop when a
// ticker is no longer needed so custom schedulers release resources.
func (c *Clock) Ticker(d time.Duration) Ticker {
	if d <= 0 {
		panic("non-positive interval for Ticker")
	}

	s := c.sched()
	if ts, ok := s.(TickerScheduler); ok {
		return ts.Ticker(d)
	}
	return newEventTicker(s, d)
}
