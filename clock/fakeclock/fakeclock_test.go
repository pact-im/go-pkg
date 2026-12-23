package fakeclock_test

import (
	"math"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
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

			// Reset(0) on already-fired event fires immediately and returns false.
			if ev.Reset(-time.Second) {
				t.Fatal("Reset(-1s) on inactive event = true, want false")
			}
			synctest.Wait()
			expectChan(t, ch, fc.Now())
		})
	})
}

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

func TestHeapOrderingAndUpdates(t *testing.T) {
	fc := fakeclock.Unix()

	// Insert deadlines in non-monotonic order to exercise sift-up and sift-down.
	secs := []int64{50, 20, 40, 10, 30, 60, 15}
	timers := make([]clock.Timer, len(secs))
	for i, s := range secs {
		timers[i] = fc.Timer(time.Duration(s) * time.Second)
	}

	// Shorten timer 0 from 50s -> 5s (sift up), lengthen timer 3 from 10s -> 55s (sift down),
	// remove mid-heap timer 2 (40s).
	timers[0].Reset(5 * time.Second)
	timers[3].Reset(55 * time.Second)
	if !timers[2].Stop() {
		t.Fatal("mid-heap Stop() = false, want true")
	}

	// Remaining active deadlines: 5, 15, 20, 30, 55, 60.
	wantSecs := []int64{5, 15, 20, 30, 55, 60}
	for _, want := range wantSecs {
		got, ok := fc.Next()
		if !ok {
			t.Fatalf("Next() = false before %ds", want)
		}
		if got.Unix() != want {
			t.Fatalf("Next() = %ds, want %ds", got.Unix(), want)
		}
	}
	if _, ok := fc.Next(); ok {
		t.Fatal("Next() = true after all timers fired")
	}
	expectEmpty(t, timers[2].C())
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
