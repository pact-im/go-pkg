package flaky

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/robfig/cron/v3"

	"go.pact.im/x/clock/fakeclock"
)

func TestScheduleExecutorCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sched, err := cron.ParseStandard("20 4 * * *") // At 04:20.
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		fc := fakeclock.Unix()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		executor := WithSchedule(Once(), sched).WithClock(fc.Clock())

		done := make(chan error, 1)
		go func() {
			done <- executor.Execute(ctx, func(_ context.Context) error {
				panic("canceled operation should not be executed")
			})
		}()

		synctest.Wait()
		cancel()

		if err := <-done; err != ctx.Err() {
			t.Fatalf("expected ctx.Err()==err, got err=%v, ctx.Err()=%v", err, ctx.Err())
		}
	})
}

func TestScheduleExecutorRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const backoff = time.Second

		sched, err := cron.ParseStandard("20 4 * * *") // At 04:20.
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		fc := fakeclock.Time(time.Date(2038, time.January, 19, 3, 14, 7, 0, time.UTC)) // 03:14
		c := fc.Clock()

		inner := Retry(Constant(backoff)).WithClock(c)
		executor := WithSchedule(inner, sched).WithClock(c)

		var init bool
		done := make(chan error, 1)
		go func() {
			done <- executor.Execute(t.Context(), func(_ context.Context) error {
				if !init {
					init = true
					return errors.New("retry")
				}
				return nil
			})
		}()

		synctest.Wait()
		fc.Advance(time.Hour + 6*time.Minute) // 04:20

		synctest.Wait()
		fc.Advance(backoff)

		if err := <-done; err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
