package clock_test

import (
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

func TestTimer(t *testing.T) {
	for _, h := range allClockHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, advance := h.make()
				start := c.Now()

				// Immediate firing for d <= 0.
				imm := c.Timer(0)
				synctest.Wait()
				expectChan(t, imm.C(), start)
				if imm.Stop() {
					t.Fatal("Stop() after receiving Timer(0) = true, want false")
				}

				// Negative duration fires immediately too.
				neg := c.Timer(-time.Second)
				synctest.Wait()
				if !neg.Stop() {
					t.Fatal("Stop() on unread Timer(-1s) = false, want true")
				}
				expectEmpty(t, neg.C())

				// Stop drains unread fired timer and returns true.
				tm := c.Timer(time.Second)
				advance(time.Second)
				if !tm.Stop() {
					t.Fatal("Stop() on fired unread timer = false, want true")
				}
				expectEmpty(t, tm.C())
				if tm.Stop() {
					t.Fatal("second Stop() = true, want false")
				}

				// Reset drains unread fired timer (no stale timestamp delivered).
				tm.Reset(time.Second)
				advance(time.Second) // fires at start+2s (left unread)
				tm.Reset(2 * time.Second)
				expectEmpty(t, tm.C())

				advance(time.Second)
				expectEmpty(t, tm.C())

				advance(time.Second)
				expectChan(t, tm.C(), start.Add(4*time.Second))
				if tm.Stop() {
					t.Fatal("Stop() after reading C() = true, want false")
				}
			})
		})
	}
}

func TestEventTimerAdversarial(t *testing.T) {
	t.Run("FireBeforeInstall", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			ts := time.Unix(42, 0).UTC()
			gate := newStepGate()

			s.onSched = func(id int, _ time.Duration, ev *scriptedEvent) {
				if id == 1 {
					ev.fire(ts)
					gate.entered <- id
					<-gate.release
				}
			}

			c := clock.New(s)
			var (
				tm clock.Timer
				wg sync.WaitGroup
			)
			wg.Go(func() {
				tm = c.Timer(time.Second)
			})

			<-gate.entered
			synctest.Wait() // fireCommit runs while Reset is still inside Schedule
			close(gate.release)
			wg.Wait()

			expectChan(t, tm.C(), ts)
			if tm.Stop() {
				t.Fatal("Stop() after reading C = true, want false")
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("StopBeforeFireCommit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tm := clock.New(s).Timer(time.Second)

			cb := s.event(1).expire()
			if cb == nil {
				t.Fatal("ev1 was not active")
			}
			if !tm.Stop() {
				t.Fatal("Stop() before fireCommit = false, want true")
			}

			go cb(time.Unix(99, 0).UTC())
			synctest.Wait()

			expectEmpty(t, tm.C())
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("StopDrainsUnreadChan", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tm := clock.New(s).Timer(time.Second)

			s.event(1).fire(time.Unix(7, 0).UTC())
			synctest.Wait()

			if !tm.Stop() {
				t.Fatal("Stop() on unread channel = false, want true")
			}
			expectEmpty(t, tm.C())
			if tm.Stop() {
				t.Fatal("second Stop() = true, want false")
			}
		})
	})

	t.Run("ConcurrentStopDuringResetSchedule", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			gate := newStepGate()
			tm := clock.New(s).Timer(time.Second)

			s.onSched = func(id int, _ time.Duration, _ *scriptedEvent) {
				if id == 2 {
					gate.entered <- id
					<-gate.release
				}
			}

			var wg sync.WaitGroup
			wg.Go(func() {
				tm.Reset(2 * time.Second)
			})

			<-gate.entered
			if !tm.Stop() {
				t.Fatal("Stop() during ResetSchedule = false, want true")
			}
			close(gate.release)
			wg.Wait()

			if s.event(1).State() != evStopped {
				t.Fatalf("ev1 state = %v, want evStopped", s.event(1).State())
			}
			if s.event(2).State() != evStopped {
				t.Fatalf("ev2 state = %v, want evStopped", s.event(2).State())
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("NoLockInversionInSchedule", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tm := clock.New(s).Timer(time.Second)

			s.onSched = func(id int, _ time.Duration, _ *scriptedEvent) {
				if id == 2 && !tm.Stop() {
					t.Error("re-entrant Stop() = false, want true")
				}
			}

			tm.Reset(2 * time.Second)
			if s.event(2).State() != evStopped {
				t.Fatalf("ev2 state = %v, want evStopped", s.event(2).State())
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})
}
