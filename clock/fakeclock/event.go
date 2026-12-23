package fakeclock

import (
	"time"

	"go.pact.im/x/clock"
)

// Schedule implements [clock.Scheduler]. If d <= 0, f is invoked immediately in
// its own goroutine without waiting for Advance or Next.
func (c *Clock) Schedule(d time.Duration, f func(now time.Time)) clock.Event {
	ev := &event{
		c:     c,
		kind:  kindEvent,
		index: -1,
		f:     f,
	}
	ev.Reset(d)
	return ev
}

type event struct {
	c *Clock
	entry
}

func (t *event) Stop() bool {
	c := t.c
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.unscheduleLocked(&t.entry)
}

func (t *event) Reset(d time.Duration) bool {
	c := t.c
	c.mu.Lock()
	wasActive := t.index >= 0
	if d <= 0 {
		if wasActive {
			c.items.remove(t.index)
		}
		now := c.wall
		c.mu.Unlock()
		go t.f(now)
		return wasActive
	}

	c.scheduleLocked(&t.entry, d)
	c.mu.Unlock()
	return wasActive
}
