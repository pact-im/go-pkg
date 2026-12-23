package clock_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestSleep(t *testing.T) {
	for _, h := range allClockHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, advance := h.make()

				// Sleep with non-positive duration returns immediately.
				c.Sleep(0)
				c.Sleep(-time.Second)

				// Sleep completes after d.
				slept := make(chan struct{})
				go func() {
					c.Sleep(2 * time.Second)
					close(slept)
				}()
				synctest.Wait()
				advance(time.Second)
				select {
				case <-slept:
					t.Fatal("Sleep returned early")
				default:
				}
				advance(time.Second)
				<-slept

				// SleepContext with non-positive duration returns nil.
				if err := c.SleepContext(t.Context(), 0); err != nil {
					t.Fatalf("SleepContext(0) = %v, want nil", err)
				}
				if err := c.SleepContext(t.Context(), -time.Second); err != nil {
					t.Fatalf("SleepContext(-1s) = %v, want nil", err)
				}

				// Already-canceled context returns ctx.Err() even when d <= 0.
				canceledCtx, cancelNow := context.WithCancel(t.Context())
				cancelNow()
				if err := c.SleepContext(canceledCtx, 0); !errors.Is(err, context.Canceled) {
					t.Fatalf("SleepContext(canceled, 0) = %v, want context.Canceled", err)
				}

				// SleepContext with non-cancelable Background context completes after d.
				bgDone := make(chan error, 1)
				go func() {
					//nolint:usetesting // Explicitly testing context.Background() whose Done() is nil.
					bgDone <- c.SleepContext(context.Background(), time.Second)
				}()
				synctest.Wait()
				advance(time.Second)
				if err := <-bgDone; err != nil {
					t.Fatalf("SleepContext(Background, 1s) = %v, want nil", err)
				}

				// Normal SleepContext completes after d.
				done := make(chan error, 1)
				go func() {
					done <- c.SleepContext(t.Context(), 2*time.Second)
				}()
				synctest.Wait()
				advance(time.Second)
				select {
				case err := <-done:
					t.Fatalf("SleepContext returned early: %v", err)
				default:
				}
				advance(time.Second)
				if err := <-done; err != nil {
					t.Fatalf("SleepContext(2s) = %v, want nil", err)
				}

				// Canceled mid-sleep returns ctx.Err().
				ctx, cancel := context.WithCancel(t.Context())
				done2 := make(chan error, 1)
				go func() {
					done2 <- c.SleepContext(ctx, 10*time.Second)
				}()
				synctest.Wait()
				cancel()
				if err := <-done2; !errors.Is(err, context.Canceled) {
					t.Fatalf("SleepContext canceled mid-wait = %v, want context.Canceled", err)
				}
			})
		})
	}
}
