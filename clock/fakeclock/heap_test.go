package fakeclock_test

import (
	"testing"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/clock/fakeclock"
)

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
