package fakeclock_test

import (
	"testing"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

func TestTimer(t *testing.T) {
	t.Run("ImmediateOnNonPositiveDuration", func(t *testing.T) {
		fc := fakeclock.Go()
		start := fc.Now()

		for _, d := range []time.Duration{0, -time.Second} {
			timer := fc.Timer(d)
			expectChan(t, timer.C(), start)
			if timer.Stop() {
				t.Fatalf("Stop() after reading immediate Timer(%v) = true, want false", d)
			}
		}

		// Stop on immediate unread Timer(0) returns true and drains C.
		timer := fc.Timer(0)
		if !timer.Stop() {
			t.Fatal("Stop() on unread Timer(0) = false, want true")
		}
		expectEmpty(t, timer.C())
		if timer.Stop() {
			t.Fatal("second Stop() = true, want false")
		}
	})

	t.Run("StaleFreeStopAndReset", func(t *testing.T) {
		fc := fakeclock.Go()

		timer := fc.Timer(time.Second)
		fc.Advance(time.Second)

		// Timer expired with unread value in C: Stop returns true and drains C.
		if !timer.Stop() {
			t.Fatal("Stop() on expired unread timer = false, want true")
		}
		expectEmpty(t, timer.C())
		if timer.Stop() {
			t.Fatal("second Stop() = true, want false")
		}

		// Reset on expired unread timer atomically drains stale timestamp.
		timer.Reset(time.Second)
		fc.Advance(time.Second)
		timer.Reset(2 * time.Second)
		expectEmpty(t, timer.C())

		fc.Advance(time.Second)
		expectEmpty(t, timer.C())

		want := fc.Advance(time.Second)
		expectChan(t, timer.C(), want)
		if timer.Stop() {
			t.Fatal("Stop() after reading C() = true, want false")
		}

		// Reset(0) on an active timer cancels old deadline and fires immediately.
		timer.Reset(10 * time.Second)
		timer.Reset(0)
		expectChan(t, timer.C(), want)
	})

	t.Run("StepAdvance", func(t *testing.T) {
		const (
			step = time.Second
			n    = 3
		)
		fc := fakeclock.Unix()
		timer := fc.Timer(n * step)
		defer timer.Stop()

		for range n - 1 {
			fc.Advance(step)
			expectEmpty(t, timer.C())
		}
		want := fc.Advance(step)
		expectChan(t, timer.C(), want)
	})
}
