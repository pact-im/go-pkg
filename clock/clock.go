package clock

import "time"

var _ interface {
	Scheduler
	NowScheduler
	TimerScheduler
	TickerScheduler
	DeadlineScheduler
} = (*Clock)(nil)

// A Scheduler schedules callback events to run after a duration elapses.
//
// Scheduler is the minimal interface required by a [Clock]. Implementations may
// also satisfy [NowScheduler], [TimerScheduler], [TickerScheduler], or
// [DeadlineScheduler] to provide native operations.
//
// Scheduler is a low-level provider interface; application and library code
// should accept *Clock (or func() time.Time when only reading the current time).
type Scheduler interface {
	// Schedule arranges for f to be called in its own goroutine after at least
	// duration d has elapsed, passing the clock’s current time. If d <= 0, f is
	// scheduled to run immediately without waiting for clock progression.
	//
	// The returned Event may be used to cancel or reschedule the invocation.
	Schedule(d time.Duration, f func(now time.Time)) Event
}

// An Event represents a single scheduled callback invocation created by
// [Scheduler.Schedule]. When the Event expires, its callback runs in its own
// goroutine.
type Event interface {
	// Stop prevents the Event from firing. It returns true if the call stopped
	// the event before it fired, or false if the event had already expired (and
	// its callback goroutine was already scheduled to start) or was already
	// stopped.
	//
	// Stop does not wait for an already-started callback goroutine to finish.
	Stop() bool

	// Reset changes the event to expire after duration d. It returns true if
	// the event had been active, or false if it had already expired or been
	// stopped.
	//
	// If d <= 0, Reset schedules f to run immediately. Reset does not wait for
	// any prior callback invocation to finish; a newly scheduled invocation may
	// run concurrently with an earlier one.
	Reset(d time.Duration) bool
}

// A Clock provides operations for measuring time, waiting, and scheduling
// events using an underlying [Scheduler].
//
// A nil *Clock or zero-value Clock uses [System].
type Clock struct {
	Scheduler
}

// New returns a new [Clock] backed by the given [Scheduler]. If s is nil, the
// returned Clock falls back to [System].
func New(s Scheduler) *Clock {
	return &Clock{
		Scheduler: s,
	}
}

// Schedule implements [Scheduler]. If c is nil or c.Scheduler is nil, Schedule
// uses [System].
func (c *Clock) Schedule(d time.Duration, f func(now time.Time)) Event {
	return c.sched().Schedule(d, f)
}

func (c *Clock) sched() Scheduler {
	if c == nil || c.Scheduler == nil {
		return systemSched
	}
	return c.Scheduler
}

func drainTimeChan(ch <-chan time.Time) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
