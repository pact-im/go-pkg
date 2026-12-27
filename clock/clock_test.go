package clock_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/clock/fakeclock"
)

// bareScheduler embeds only clock.Scheduler so Clock exercises its portable
// fallbacks instead of NowScheduler, TimerScheduler, or TickerScheduler.
type bareScheduler struct {
	clock.Scheduler
}

type clockHarness struct {
	name string
	make func() (c *clock.Clock, advance func(time.Duration))
}

func allClockHarnesses() []clockHarness {
	return []clockHarness{
		{
			name: "System",
			make: func() (*clock.Clock, func(time.Duration)) {
				return clock.System(), func(d time.Duration) {
					time.Sleep(d)
					synctest.Wait()
				}
			},
		},
		{
			name: "FakeClock",
			make: func() (*clock.Clock, func(time.Duration)) {
				fc := fakeclock.Go()
				return fc.Clock(), func(d time.Duration) {
					fc.Advance(d)
					synctest.Wait()
				}
			},
		},
		{
			name: "BareFakeClock",
			make: func() (*clock.Clock, func(time.Duration)) {
				fc := fakeclock.Go()
				return clock.New(bareScheduler{fc}), func(d time.Duration) {
					fc.Advance(d)
					synctest.Wait()
				}
			},
		},
		{
			name: "BareSystem",
			make: func() (*clock.Clock, func(time.Duration)) {
				return clock.New(bareScheduler{clock.System()}), func(d time.Duration) {
					time.Sleep(d)
					synctest.Wait()
				}
			},
		},
	}
}

func expectEmpty(t *testing.T, ch <-chan time.Time) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("expected empty channel, got %v", v)
	default:
	}
}

func expectChan(t *testing.T, ch <-chan time.Time, want time.Time) {
	t.Helper()
	select {
	case got := <-ch:
		if !got.Equal(want) {
			t.Fatalf("channel value = %v, want %v", got, want)
		}
	default:
		t.Fatalf("expected %v on channel, but channel was empty", want)
	}
}

type scriptedEventState uint8

const (
	evActive scriptedEventState = iota
	evStopped
	evFired
)

type scriptedEvent struct {
	id int
	f  func(time.Time)

	mu    sync.Mutex
	state scriptedEventState
}

func (e *scriptedEvent) Stop() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == evActive {
		e.state = evStopped
		return true
	}
	return false
}

func (e *scriptedEvent) Reset(d time.Duration) bool {
	e.mu.Lock()
	wasActive := e.state == evActive
	e.state = evActive
	e.mu.Unlock()
	if d <= 0 {
		e.fire(time.Unix(0, 0).UTC())
	}
	return wasActive
}

func (e *scriptedEvent) State() scriptedEventState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state
}

func (e *scriptedEvent) expire() func(time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state != evActive {
		return nil
	}
	e.state = evFired
	return e.f
}

func (e *scriptedEvent) fire(ts time.Time) {
	if f := e.expire(); f != nil {
		go f(ts)
	}
}

type stepGate struct {
	entered chan int
	release chan struct{}
}

func newStepGate() *stepGate {
	return &stepGate{
		entered: make(chan int, 1),
		release: make(chan struct{}),
	}
}

// scriptedScheduler implements only clock.Scheduler with deterministic hooks
// for forcing fine-grained interleavings.
type scriptedScheduler struct {
	mu      sync.Mutex
	nextID  int
	events  map[int]*scriptedEvent
	onSched func(id int, d time.Duration, ev *scriptedEvent)
}

func newScriptedScheduler() *scriptedScheduler {
	return &scriptedScheduler{
		events: make(map[int]*scriptedEvent),
	}
}

func (s *scriptedScheduler) Schedule(d time.Duration, f func(now time.Time)) clock.Event {
	s.mu.Lock()
	s.nextID++
	id := s.nextID
	ev := &scriptedEvent{
		id:    id,
		f:     f,
		state: evActive,
	}
	s.events[id] = ev
	hook := s.onSched
	s.mu.Unlock()

	if hook != nil {
		hook(id, d, ev)
	}
	return ev
}

func (s *scriptedScheduler) event(id int) *scriptedEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.events[id]
}

func (s *scriptedScheduler) activeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ev := range s.events {
		if ev.State() == evActive {
			n++
		}
	}
	return n
}

func TestSchedule(t *testing.T) {
	for _, h := range allClockHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, advance := h.make()
				start := c.Now()

				// Immediate firing for d <= 0.
				immCh := make(chan time.Time, 1)
				immEv := c.Schedule(0, func(now time.Time) {
					immCh <- now
				})
				synctest.Wait()
				expectChan(t, immCh, start)
				if immEv.Stop() {
					t.Fatal("Stop() after Schedule(0) fired = true, want false")
				}

				// Positive duration, Stop, Reset, then fire.
				ch := make(chan time.Time, 2)
				ev := c.Schedule(time.Second, func(now time.Time) {
					ch <- now
				})
				if !ev.Stop() {
					t.Fatal("Stop() on active event = false, want true")
				}
				if ev.Stop() {
					t.Fatal("second Stop() = true, want false")
				}
				if ev.Reset(2 * time.Second) {
					t.Fatal("Reset() on stopped event = true, want false")
				}
				if !ev.Reset(3 * time.Second) {
					t.Fatal("Reset() on active event = false, want true")
				}

				advance(2 * time.Second)
				expectEmpty(t, ch)

				advance(time.Second)
				expectChan(t, ch, start.Add(3*time.Second))
				if ev.Stop() {
					t.Fatal("Stop() after firing = true, want false")
				}
			})
		})
	}
}

func TestNilAndZeroClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var nilClock *clock.Clock
		zeroClock := &clock.Clock{}
		fromNilSched := clock.New(nil)

		for _, c := range []*clock.Clock{nilClock, zeroClock, fromNilSched} {
			start := c.Now()
			if !c.Sleep(time.Second, nil) {
				t.Fatal("Sleep(1s, nil) = false, want true")
			}
			if err := c.SleepContext(t.Context(), time.Second); err != nil {
				t.Fatalf("SleepContext = %v, want nil", err)
			}
			if got := c.Since(start); got != 2*time.Second {
				t.Fatalf("Since = %v, want 2s", got)
			}
		}
	})
}

func TestSystemOutsideSynctest(t *testing.T) {
	c := clock.System()
	if c.Now().IsZero() {
		t.Fatal("System().Now() returned zero time")
	}
	if !c.Sleep(0, nil) {
		t.Fatal("System().Sleep(0, nil) = false, want true")
	}
	if err := c.SleepContext(t.Context(), 0); err != nil {
		t.Fatalf("System().SleepContext(0) = %v, want nil", err)
	}
	ctx, cancel := c.WithTimeout(t.Context(), 0)
	defer cancel()
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("WithTimeout(0) Err = %v, want DeadlineExceeded", ctx.Err())
	}
}
