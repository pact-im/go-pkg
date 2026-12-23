package clock

import (
	"sync"
	"time"
)

// eventTicker implements [Ticker] over a bare [Scheduler] with no background
// goroutines. Each tick schedules and installs step+1 before delivering step to
// c so receiving from C happens-after scheduling the next tick and overtaken
// ticks are dropped rather than reordered.
type eventTicker struct {
	s Scheduler
	c chan time.Time

	mu   sync.Mutex
	gen  uint64 // incremented on every Stop/Reset
	step uint64 // 0 when stopped; >= 1 for the active tick step within gen
	e    Event  // installed Event for (gen, step), if any
}

func newEventTicker(s Scheduler, d time.Duration) *eventTicker {
	t := &eventTicker{
		s: s,
		c: make(chan time.Time, 1),
	}
	t.reset(d)
	return t
}

func (t *eventTicker) C() <-chan time.Time {
	return t.c
}

func (t *eventTicker) Stop() {
	t.mu.Lock()
	t.gen++
	t.step = 0
	old := t.e
	t.e = nil
	drainTimeChan(t.c)
	t.mu.Unlock()

	if old != nil {
		old.Stop()
	}
}

func (t *eventTicker) Reset(d time.Duration) {
	if d <= 0 {
		panic("non-positive interval for Ticker.Reset")
	}
	t.reset(d)
}

func (t *eventTicker) reset(d time.Duration) {
	t.mu.Lock()
	t.gen++
	gen := t.gen
	t.step = 1
	old := t.e
	t.e = nil
	drainTimeChan(t.c)
	t.mu.Unlock()

	if old != nil {
		old.Stop()
	}
	e := t.s.Schedule(d, func(now time.Time) {
		t.tick(gen, 1, d, now)
	})

	t.mu.Lock()
	if t.gen == gen && t.step == 1 {
		t.e = e
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()

	// Superseded by a newer Reset/Stop or already advanced before install.
	e.Stop()
}

func (t *eventTicker) tick(gen, step uint64, d time.Duration, now time.Time) {
	t.mu.Lock()
	if t.gen != gen || t.step != step {
		t.mu.Unlock()
		return
	}
	nextStep := step + 1
	t.step = nextStep
	t.e = nil
	t.mu.Unlock()

	nextE := t.s.Schedule(d, func(nextNow time.Time) {
		t.tick(gen, nextStep, d, nextNow)
	})

	t.mu.Lock()
	if t.gen == gen && t.step == nextStep {
		t.e = nextE
		select {
		case t.c <- now:
		default:
		}
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()

	// Superseded while scheduling the next tick.
	nextE.Stop()
}
