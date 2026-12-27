package fakeclock_test

import (
	"testing"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

func TestTicker(t *testing.T) {
	t.Run("PeriodicNext", func(t *testing.T) {
		const (
			period = time.Second
			count  = 3
		)
		fc := fakeclock.Go()
		start := fc.Now()
		tk := fc.Ticker(period)
		defer tk.Stop()

		for i := 1; i <= count; i++ {
			got, ok := fc.Next()
			want := start.Add(time.Duration(i) * period)
			if !ok || !got.Equal(want) {
				t.Fatalf("Next() #%d = (%v, %v), want (%v, true)", i, got, ok, want)
			}
			expectChan(t, tk.C(), want)
		}
	})

	t.Run("PhasePreservedAcrossOvershoot", func(t *testing.T) {
		fc := fakeclock.Unix()
		tk := fc.Ticker(5 * time.Second)
		defer tk.Stop()

		// Advance 12s overshoots ticks at 5s and 10s: delivers wall=12s, next tick at mono=15s.
		fc.Advance(12 * time.Second)
		expectChan(t, tk.C(), time.Unix(12, 0).UTC())

		fc.Advance(2 * time.Second)
		expectEmpty(t, tk.C())

		fc.Advance(time.Second)
		expectChan(t, tk.C(), time.Unix(15, 0).UTC())
	})

	t.Run("DropsTicksOnSlowReceiver", func(t *testing.T) {
		fc := fakeclock.Unix()
		tk := fc.Ticker(time.Second)
		defer tk.Stop()

		first := fc.Advance(time.Second)
		fc.Advance(time.Second) // unread tick retained, second tick dropped
		expectChan(t, tk.C(), first)
		expectEmpty(t, tk.C())
	})

	t.Run("StaleFreeStopAndReset", func(t *testing.T) {
		fc := fakeclock.Unix()
		tk := fc.Ticker(time.Second)

		fc.Advance(time.Second)
		// Stop drains unread tick.
		tk.Stop()
		expectEmpty(t, tk.C())

		fc.Advance(5 * time.Second)
		expectEmpty(t, tk.C())

		// Reset restarts stopped ticker and drains unread tick on active reset.
		tk.Reset(2 * time.Second)
		fc.Advance(2 * time.Second)
		tk.Reset(3 * time.Second) // must drain unread tick!
		expectEmpty(t, tk.C())

		fc.Advance(2 * time.Second)
		expectEmpty(t, tk.C())
		want := fc.Advance(time.Second)
		expectChan(t, tk.C(), want)
		tk.Stop()
	})

	t.Run("PanicsOnNonPositivePeriod", func(t *testing.T) {
		fc := fakeclock.Go()
		t.Run("Ticker", func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("Ticker(0) did not panic")
				}
			}()
			fc.Ticker(0)
		})
		t.Run("Reset", func(t *testing.T) {
			tk := fc.Ticker(time.Second)
			defer tk.Stop()
			defer func() {
				if recover() == nil {
					t.Fatal("Ticker.Reset(-1) did not panic")
				}
			}()
			tk.Reset(-1)
		})
	})
}
