package clock

import (
	"sync"
	"time"
)

// eventTimer implements [Timer] over a bare [Scheduler] with no background
// goroutines. All Scheduler and Event calls run outside mu to avoid lock
// inversion with custom schedulers.
type eventTimer struct {
	s Scheduler
	c chan time.Time

	mu      sync.Mutex
	seq     uint64 // incremented on every Stop/Reset to reject stale callbacks
	pending bool   // true while generation seq has not yet delivered to c
	e       Event  // installed Event for generation seq, if any
}

func newEventTimer(s Scheduler, d time.Duration) *eventTimer {
	t := &eventTimer{
		s: s,
		c: make(chan time.Time, 1),
	}
	t.Reset(d)
	return t
}

func (t *eventTimer) C() <-chan time.Time {
	return t.c
}

func (t *eventTimer) Stop() bool {
	t.mu.Lock()
	wasActive := t.pending || drainTimeChan(t.c)
	t.seq++
	t.pending = false
	old := t.e
	t.e = nil
	t.mu.Unlock()

	if old != nil {
		old.Stop()
	}
	return wasActive
}

func (t *eventTimer) Reset(d time.Duration) {
	t.mu.Lock()
	t.seq++
	gen := t.seq
	t.pending = true
	old := t.e
	t.e = nil
	drainTimeChan(t.c)
	t.mu.Unlock()

	if old != nil {
		old.Stop()
	}
	e := t.s.Schedule(d, func(now time.Time) {
		t.fire(gen, now)
	})

	t.mu.Lock()
	if t.seq == gen && t.pending {
		t.e = e
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()

	// Superseded by a newer Reset/Stop or already fired before install.
	e.Stop()
}

func (t *eventTimer) fire(gen uint64, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.seq != gen || !t.pending {
		return
	}
	t.pending = false
	t.e = nil
	// Non-blocking: Reset drains c whenever pending becomes true, and fire
	// sends at most once per generation.
	t.c <- now
}
