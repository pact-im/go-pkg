package fakeclock_test

import (
	"math"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

func TestConstructors(t *testing.T) {
	t.Run("ZeroValue", func(t *testing.T) {
		var fc fakeclock.Clock
		if got := fc.Now(); !got.IsZero() {
			t.Fatalf("zero Clock.Now() = %v, want zero time", got)
		}
		if got := fc.Advance(time.Second); !got.Equal(time.Time{}.Add(time.Second)) {
			t.Fatalf("zero Clock.Advance(1s) = %v, want +1s", got)
		}
	})

	t.Run("Unix", func(t *testing.T) {
		fc := fakeclock.Unix()
		want := time.Unix(0, 0).UTC()
		if got := fc.Now(); !got.Equal(want) || got.Location() != time.UTC {
			t.Fatalf("Unix().Now() = %v (%v), want %v (UTC)", got, got.Location(), want)
		}
	})

	t.Run("Go", func(t *testing.T) {
		fc := fakeclock.Go()
		want := time.Date(2009, time.November, 10, 23, 0, 0, 0, time.UTC)
		if got := fc.Now(); !got.Equal(want) || got.Location() != time.UTC {
			t.Fatalf("Go().Now() = %v, want %v", got, want)
		}
	})

	t.Run("Y2038", func(t *testing.T) {
		fc := fakeclock.Y2038(time.Second)
		want := time.Unix(math.MaxInt32, 0).UTC().Add(time.Second)
		if got := fc.Now(); !got.Equal(want) || got.Location() != time.UTC {
			t.Fatalf("Y2038(1s).Now() = %v, want %v", got, want)
		}
	})

	t.Run("TimeStripsMonotonic", func(t *testing.T) {
		raw := time.Now()
		fc := fakeclock.Time(raw)
		if got := fc.Now(); got != raw.Round(0) {
			t.Fatalf("Time(time.Now()).Now() = %v, want stripped %v", got, raw.Round(0))
		}
	})

	t.Run("ClockAdapter", func(t *testing.T) {
		fc := fakeclock.Go()
		c := fc.Clock()
		if got := c.Now(); !got.Equal(fc.Now()) {
			t.Fatalf("Clock().Now() = %v, want %v", got, fc.Now())
		}
	})
}

func TestDualAxisNTPJumps(t *testing.T) {
	t.Run("BackwardJumpPreservesTimer", func(t *testing.T) {
		fc := fakeclock.Unix()
		fc.SetWall(time.Unix(100, 0).UTC())

		timer := fc.Timer(10 * time.Second)
		defer timer.Stop()

		fc.Advance(3 * time.Second) // mono=3s, wall=103s
		expectEmpty(t, timer.C())

		// NTP steps wall clock backward by 100s; mono stays at 3s.
		if got := fc.AddWall(-100 * time.Second); !got.Equal(time.Unix(3, 0).UTC()) {
			t.Fatalf("AddWall(-100s) = %v, want 3s", got)
		}
		expectEmpty(t, timer.C())

		// Remaining 7s monotonic time triggers timer at wall=10s.
		fc.Advance(6 * time.Second)
		expectEmpty(t, timer.C())

		fc.Advance(time.Second)
		expectChan(t, timer.C(), time.Unix(10, 0).UTC())
	})

	t.Run("ForwardJumpDoesNotFireTimerOrTicker", func(t *testing.T) {
		fc := fakeclock.Unix()

		timer := fc.Timer(10 * time.Second)
		defer timer.Stop()
		ticker := fc.Ticker(5 * time.Second)
		defer ticker.Stop()

		// NTP jumps wall clock forward by 1 hour; neither timer nor ticker fires.
		future := time.Unix(3600, 0).UTC()
		fc.SetWall(future)
		if got := fc.Now(); !got.Equal(future) {
			t.Fatalf("Now() after SetWall = %v, want %v", got, future)
		}
		expectEmpty(t, timer.C())
		expectEmpty(t, ticker.C())

		fc.Advance(5 * time.Second)
		expectEmpty(t, timer.C())
		expectChan(t, ticker.C(), future.Add(5*time.Second))

		fc.Advance(5 * time.Second)
		expectChan(t, timer.C(), future.Add(10*time.Second))
		expectChan(t, ticker.C(), future.Add(10*time.Second))
	})

	t.Run("SetWallStripsMonotonic", func(t *testing.T) {
		fc := fakeclock.Unix()
		raw := time.Now()
		fc.SetWall(raw)
		if got := fc.Now(); got != raw.Round(0) {
			t.Fatalf("Now() = %v, want stripped %v", got, raw.Round(0))
		}
	})
}

func TestAdvance(t *testing.T) {
	t.Run("ZeroAdvance", func(t *testing.T) {
		fc := fakeclock.Go()
		start := fc.Now()
		timer := fc.Timer(time.Second)
		defer timer.Stop()

		if got := fc.Advance(0); !got.Equal(start) {
			t.Fatalf("Advance(0) = %v, want %v", got, start)
		}
		expectEmpty(t, timer.C())
	})

	t.Run("NegativeAdvancePanics", func(t *testing.T) {
		fc := fakeclock.Go()
		defer func() {
			if recover() == nil {
				t.Fatal("Advance(-1) did not panic")
			}
		}()
		fc.Advance(-1)
	})

	t.Run("OvershootDeliversNewWall", func(t *testing.T) {
		fc := fakeclock.Unix()
		t1 := fc.Timer(2 * time.Second)
		t2 := fc.Timer(5 * time.Second)
		defer t1.Stop()
		defer t2.Stop()

		now := fc.Advance(10 * time.Second)
		expectChan(t, t1.C(), now)
		expectChan(t, t2.C(), now)
	})

	t.Run("SaturatesNearMaxInt64", func(t *testing.T) {
		fc := fakeclock.Unix()
		// Advance to near MaxInt64 in two steps.
		fc.Advance(math.MaxInt64 - 10)
		tk := fc.Ticker(5)
		defer tk.Stop()
		tm := fc.Timer(100) // saturates to MaxInt64
		defer tm.Stop()

		// Advance past saturation: must terminate without looping or wrapping.
		fc.Advance(100)
		expectChan(t, tk.C(), fc.Now())
		expectChan(t, tm.C(), fc.Now())

		// A subsequent Advance(0) at saturated MaxInt64 must also terminate cleanly.
		fc.Advance(0)
		tk.Stop()
	})
}

func TestNext(t *testing.T) {
	t.Run("Empty", func(t *testing.T) {
		fc := fakeclock.Y2038(time.Second)
		start := fc.Now()

		got, ok := fc.Next()
		if ok {
			t.Fatal("Next() returned ok=true with no scheduled items")
		}
		if !got.Equal(start) {
			t.Fatalf("Next() changed time from %v to %v", start, got)
		}
	})

	t.Run("FiresTiedDeadlinesTogether", func(t *testing.T) {
		fc := fakeclock.Go()
		start := fc.Now()

		t1 := fc.Timer(2 * time.Second)
		t2 := fc.Timer(2 * time.Second)
		t3 := fc.Timer(5 * time.Second)
		defer t1.Stop()
		defer t2.Stop()
		defer t3.Stop()

		got, ok := fc.Next()
		if !ok || !got.Equal(start.Add(2*time.Second)) {
			t.Fatalf("first Next() = (%v, %v), want (%v, true)", got, ok, start.Add(2*time.Second))
		}
		expectChan(t, t1.C(), got)
		expectChan(t, t2.C(), got)
		expectEmpty(t, t3.C())

		got, ok = fc.Next()
		if !ok || !got.Equal(start.Add(5*time.Second)) {
			t.Fatalf("second Next() = (%v, %v), want (%v, true)", got, ok, start.Add(5*time.Second))
		}
		expectChan(t, t3.C(), got)

		_, ok = fc.Next()
		if ok {
			t.Fatal("third Next() returned ok=true after all timers fired")
		}
	})

	t.Run("FiresScheduledCallback", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fc := fakeclock.Go()
			start := fc.Now()
			ch := make(chan time.Time, 1)

			ev := fc.Schedule(3*time.Second, func(now time.Time) {
				ch <- now
			})
			defer ev.Stop()

			got, ok := fc.Next()
			if !ok || !got.Equal(start.Add(3*time.Second)) {
				t.Fatalf("Next() = (%v, %v), want (%v, true)", got, ok, start.Add(3*time.Second))
			}
			synctest.Wait()
			expectChan(t, ch, got)
		})
	})
}

func expectEmpty(t *testing.T, c <-chan time.Time) {
	t.Helper()
	select {
	case v := <-c:
		t.Fatalf("expected empty channel, got %v", v)
	default:
	}
}

func expectChan(t *testing.T, c <-chan time.Time, want time.Time) {
	t.Helper()
	select {
	case got := <-c:
		if !got.Equal(want) {
			t.Fatalf("channel value = %v, want %v", got, want)
		}
	default:
		t.Fatalf("expected %v on channel, but channel was empty", want)
	}
}
