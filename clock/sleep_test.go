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

				// Sleep with non-positive duration and open/nil done returns true immediately.
				if !c.Sleep(0, nil) {
					t.Fatal("Sleep(0, nil) = false, want true")
				}
				if !c.Sleep(-time.Second, nil) {
					t.Fatal("Sleep(-1s, nil) = false, want true")
				}

				// Already-closed done returns false immediately, even when d <= 0.
				closed := make(chan struct{})
				close(closed)
				if c.Sleep(0, closed) {
					t.Fatal("Sleep(0, closed) = true, want false")
				}
				if c.Sleep(time.Second, closed) {
					t.Fatal("Sleep(1s, closed) = true, want false")
				}

				// Unconditional Sleep completes after d.
				slept := make(chan bool, 1)
				go func() {
					slept <- c.Sleep(2*time.Second, nil)
				}()
				synctest.Wait()
				advance(time.Second)
				select {
				case <-slept:
					t.Fatal("Sleep returned early")
				default:
				}
				advance(time.Second)
				if !<-slept {
					t.Fatal("Sleep(2s, nil) = false, want true")
				}

				// Sleep with done channel canceled mid-wait returns false.
				stop := make(chan struct{})
				stopped := make(chan bool, 1)
				go func() {
					stopped <- c.Sleep(10*time.Second, stop)
				}()
				synctest.Wait()
				close(stop)
				if <-stopped {
					t.Fatal("Sleep canceled mid-wait = true, want false")
				}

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
				if err := c.SleepContext(canceledCtx, time.Second); !errors.Is(err, context.Canceled) {
					t.Fatalf("SleepContext(canceled, 1s) = %v, want context.Canceled", err)
				}

				// SleepContext with non-cancelable context (Done() == nil) completes after d.
				bgDone := make(chan error, 1)
				go func() {
					bgDone <- c.SleepContext(context.WithoutCancel(t.Context()), time.Second)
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
