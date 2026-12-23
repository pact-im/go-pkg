package fakeclock

import (
	"time"

	"go.pact.im/x/clock"
)

// Ticker implements [clock.TickerScheduler]. It panics if d <= 0.
func (c *Clock) Ticker(d time.Duration) clock.Ticker {
	if d <= 0 {
		panic("non-positive interval for Ticker")
	}
	tk := &ticker{
		c:     c,
		kind:  kindTicker,
		index: -1,
		ch:    make(chan time.Time, 1),
	}
	tk.Reset(d)
	return tk
}

type ticker struct {
	c *Clock
	entry
}

func (t *ticker) C() <-chan time.Time {
	return t.ch
}

func (t *ticker) Stop() {
	c := t.c
	c.mu.Lock()
	defer c.mu.Unlock()

	c.unscheduleLocked(&t.entry)
	drainTimeChan(t.ch)
}

func (t *ticker) Reset(d time.Duration) {
	if d <= 0 {
		panic("non-positive interval for Ticker.Reset")
	}
	c := t.c
	c.mu.Lock()
	defer c.mu.Unlock()

	drainTimeChan(t.ch)
	t.period = int64(d)
	c.scheduleLocked(&t.entry, d)
}
