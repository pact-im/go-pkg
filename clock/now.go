package clock

import "time"

// NowScheduler is an optional interface implemented by a [Scheduler] that
// provides a direct implementation of [Clock.Now].
type NowScheduler interface {
	Scheduler

	// Now returns the current clock time.
	Now() time.Time
}

// Now returns the current time according to c.
//
// If the underlying [Scheduler] does not implement [NowScheduler], Now falls
// back to scheduling an immediate zero-duration event via [Scheduler.Schedule].
func (c *Clock) Now() time.Time {
	s := c.sched()
	if ns, ok := s.(NowScheduler); ok {
		return ns.Now()
	}

	ch := make(chan time.Time, 1)
	s.Schedule(0, func(now time.Time) {
		ch <- now
	})
	return <-ch
}

// Since returns the time elapsed since t according to c. It is shorthand for
// c.Now().Sub(t).
func (c *Clock) Since(t time.Time) time.Duration {
	return c.Now().Sub(t)
}

// Until returns the duration until t according to c. It is shorthand for
// t.Sub(c.Now()).
func (c *Clock) Until(t time.Time) time.Duration {
	return t.Sub(c.Now())
}
