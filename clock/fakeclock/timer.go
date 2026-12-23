package fakeclock

import (
	"time"

	"go.pact.im/x/clock"
)

// Timer implements [clock.TimerScheduler]. If d <= 0, the timer fires
// immediately without waiting for Advance or Next.
func (c *Clock) Timer(d time.Duration) clock.Timer {
	tm := &timer{
		c:     c,
		kind:  kindTimer,
		index: -1,
		ch:    make(chan time.Time, 1),
	}
	tm.Reset(d)
	return tm
}

type timer struct {
	c *Clock
	entry
}

func (t *timer) C() <-chan time.Time {
	return t.ch
}

func (t *timer) Stop() bool {
	c := t.c
	c.mu.Lock()
	defer c.mu.Unlock()

	wasScheduled := c.unscheduleLocked(&t.entry)
	drained := drainTimeChan(t.ch)
	return wasScheduled || drained
}

func (t *timer) Reset(d time.Duration) {
	c := t.c
	c.mu.Lock()
	defer c.mu.Unlock()

	drainTimeChan(t.ch)
	if d <= 0 {
		c.unscheduleLocked(&t.entry)
		t.ch <- c.wall
		return
	}
	c.scheduleLocked(&t.entry, d)
}
