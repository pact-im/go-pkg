package clock_test

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestNowSinceUntil(t *testing.T) {
	for _, h := range allClockHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, advance := h.make()
				start := c.Now()
				target := start.Add(5 * time.Second)

				if got := c.Until(target); got != 5*time.Second {
					t.Fatalf("Until = %v, want 5s", got)
				}
				advance(2 * time.Second)
				if got := c.Since(start); got != 2*time.Second {
					t.Fatalf("Since = %v, want 2s", got)
				}
				if got := c.Until(target); got != 3*time.Second {
					t.Fatalf("Until after 2s = %v, want 3s", got)
				}
			})
		})
	}
}
