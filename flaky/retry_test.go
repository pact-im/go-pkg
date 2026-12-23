package flaky

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

func TestRetry(t *testing.T) {
	t.Run("Backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			opError := errors.New("op")
			backoff := []time.Duration{
				time.Nanosecond,
				time.Second,
				time.Minute,
				time.Hour,
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			fc := fakeclock.Unix()
			executor := Retry(Constant(backoff...)).WithClock(fc.Clock())

			var n int
			done := make(chan error, 1)
			go func() {
				done <- executor.Execute(ctx, func(_ context.Context) error {
					n++
					return opError
				})
			}()

			for _, d := range backoff[:len(backoff)-1] {
				synctest.Wait()
				fc.Advance(d)
			}
			synctest.Wait()
			cancel()

			if err := <-done; err != opError {
				t.Fatalf("expected opError, got %v", err)
			}
			if n != len(backoff) {
				t.Fatalf("expected n==%d, got %d", len(backoff), n)
			}
		})
	})

	t.Run("Limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			opError := errors.New("op")
			const backoff = time.Second

			fc := fakeclock.Unix()
			executor := Retry(Limit(1, Constant(backoff))).WithClock(fc.Clock())

			var n int
			done := make(chan error, 1)
			go func() {
				done <- executor.Execute(t.Context(), func(_ context.Context) error {
					n++
					return opError
				})
			}()

			synctest.Wait()
			fc.Advance(backoff)

			if err := <-done; err != opError {
				t.Fatalf("expected opError, got %v", err)
			}
			if n != 2 {
				t.Fatalf("expected n==2, got %d", n)
			}
		})
	})

	t.Run("WithinDeadlineUsesClock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			opError := errors.New("op")
			fc := fakeclock.Unix()
			c := fc.Clock()

			ctx, cancel := c.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			// Backoff (10s) exceeds remaining fakeclock deadline (5s), so Retry
			// must bail immediately without waiting for the timer.
			var n int
			err := Retry(Constant(10*time.Second)).WithClock(c).Execute(ctx, func(_ context.Context) error {
				n++
				return opError
			})
			if err != opError {
				t.Fatalf("expected opError, got %v", err)
			}
			if n != 1 {
				t.Fatalf("expected n==1, got %d", n)
			}
		})
	})
}
