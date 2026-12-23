package clock

import "time"

// TimerScheduler is an optional interface implemented by a [Scheduler] that
// provides a native implementation of [Clock.Timer].
type TimerScheduler interface {
	Scheduler

	// Timer returns a new [Timer] that sends the current time on its channel
	// after at least duration d. If d <= 0, the timer fires immediately.
	Timer(d time.Duration) Timer
}

// A Timer represents a single future event. When the Timer expires, the current
// time is sent on C.
//
// Stop and Reset discard any unread timestamp buffered in C, so callers never
// observe a stale expiration after Stop or Reset returns and do not need to
// drain C manually.
type Timer interface {
	// C returns the channel on which the current time is sent when the timer
	// expires. Callers must not depend on cap(C()) or len(C()).
	C() <-chan time.Time

	// Stop prevents the Timer from firing and discards any unread timestamp in
	// C. It returns true if the timer was still waiting to fire or held an
	// unread timestamp in C before Stop, or false if it had already been
	// stopped or its timestamp had already been received.
	//
	// Stop does not close C, to prevent a read from the channel succeeding
	// incorrectly.
	Stop() bool

	// Reset changes the timer to expire after duration d and discards any
	// unread timestamp in C. Reset may be called on an active, expired, or
	// stopped timer without calling Stop or draining C first. If d <= 0, the
	// timer fires immediately.
	Reset(d time.Duration)
}

// Timer returns a new [Timer] that sends the current time on its channel after
// at least duration d. If d <= 0, the timer fires immediately.
//
// If the underlying [Scheduler] does not implement [TimerScheduler], Timer
// builds a portable timer over [Scheduler.Schedule]. Always call Stop when a
// timer is no longer needed so custom schedulers release resources.
func (c *Clock) Timer(d time.Duration) Timer {
	s := c.sched()
	if ts, ok := s.(TimerScheduler); ok {
		return ts.Timer(d)
	}
	return newEventTimer(s, d)
}
