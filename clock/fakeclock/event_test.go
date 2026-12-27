package fakeclock_test

import (
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

func TestEvent(t *testing.T) {
	t.Run("ScheduleAndStop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fc := fakeclock.Go()
			start := fc.Now()
			ch := make(chan time.Time, 1)

			ev := fc.Schedule(time.Second, func(now time.Time) {
				ch <- now
			})
			expectEmpty(t, ch)

			fc.Advance(time.Second)
			synctest.Wait()
			expectChan(t, ch, start.Add(time.Second))

			if ev.Stop() {
				t.Fatal("Stop() = true after event already fired")
			}
		})
	})

	t.Run("ImmediateOnNonPositiveDuration", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fc := fakeclock.Go()
			start := fc.Now()

			for _, d := range []time.Duration{0, -time.Second} {
				ch := make(chan time.Time, 1)
				ev := fc.Schedule(d, func(now time.Time) {
					ch <- now
				})
				synctest.Wait()
				expectChan(t, ch, start)
				if ev.Stop() {
					t.Fatalf("Stop() = true after immediate Schedule(%v)", d)
				}
			}
		})
	})

	t.Run("StopAndReset", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fc := fakeclock.Go()
			ch := make(chan time.Time, 2)

			ev := fc.Schedule(time.Second, func(now time.Time) {
				ch <- now
			})
			if !ev.Stop() {
				t.Fatal("first Stop() = false, want true")
			}
			if ev.Stop() {
				t.Fatal("second Stop() = true, want false")
			}
			if ev.Reset(time.Second) {
				t.Fatal("Reset() on stopped event = true, want false")
			}
			if !ev.Reset(2 * time.Second) {
				t.Fatal("Reset() on active event = false, want true")
			}

			fc.Advance(time.Second)
			synctest.Wait()
			expectEmpty(t, ch)

			// Reset(0) on active event cancels pending deadline and fires immediately.
			if !ev.Reset(0) {
				t.Fatal("Reset(0) on active event = false, want true")
			}
			synctest.Wait()
			expectChan(t, ch, fc.Now())

			// Reset(-1s) on already-fired event fires immediately and returns false.
			if ev.Reset(-time.Second) {
				t.Fatal("Reset(-1s) on inactive event = true, want false")
			}
			synctest.Wait()
			expectChan(t, ch, fc.Now())
		})
	})
}
