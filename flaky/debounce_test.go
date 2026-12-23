package flaky

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/clock/fakeclock"
)

type hookTimerScheduler struct {
	*fakeclock.Clock
	onTimer func(d time.Duration) clock.Timer
}

func (s *hookTimerScheduler) Timer(d time.Duration) clock.Timer {
	return s.onTimer(d)
}

func TestDebounceExecutor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wait = time.Second

		var n uint64
		op := func(_ context.Context) error {
			n++
			return nil
		}

		fc := fakeclock.Unix()
		d := new(DebounceExecutor).WithClock(fc.Clock()).WithWait(wait)

		done := make(chan error, 1)
		go func() {
			done <- d.Execute(t.Context(), op)
		}()

		synctest.Wait()
		fc.Advance(wait)

		if err := <-done; err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 1 {
			t.Fatalf("expected n==1, got %d", n)
		}
	})
}

func TestDebounceExecutorCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wait = time.Second

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var n uint64
		op := func(_ context.Context) error {
			n++
			return nil
		}

		fc := fakeclock.Unix()
		debouncer := Debounce(wait).WithClock(fc.Clock())

		done := make(chan error, 1)
		go func() {
			done <- debouncer.Execute(ctx, op)
		}()

		synctest.Wait()
		cancel()

		if err := <-done; err != ctx.Err() {
			t.Fatalf("expected ctx.Err()==err, got err=%v, ctx.Err()=%v", err, ctx.Err())
		}
		if n != 0 {
			t.Fatalf("expected n==0, got %d", n)
		}
	})
}

func TestDebounceExecutorConcurrentExecute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wait = time.Second

		var n uint64
		op := Op(func(_ context.Context) error {
			n++
			return nil
		})

		fc := fakeclock.Unix()
		debouncer := Debounce(wait).WithClock(fc.Clock())

		done := make(chan error, 1)
		go func() {
			done <- debouncer.Execute(t.Context(), func(ctx context.Context) error {
				err := debouncer.Execute(ctx, op)
				if err != ErrDebounced {
					t.Errorf("expected ErrDebounced, got %v", err)
				}
				return op(ctx)
			})
		}()

		synctest.Wait()
		fc.Advance(wait)

		if err := <-done; err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 1 {
			t.Fatalf("expected n==1, got %d", n)
		}
	})
}

func TestDebounceExecutorConcurrentCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wait = time.Second

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var n uint64
		op := Op(func(_ context.Context) error {
			n++
			return nil
		})

		fc := fakeclock.Unix()
		var debouncer *DebounceExecutor
		sched := &hookTimerScheduler{
			Clock: fc,
			onTimer: func(d time.Duration) clock.Timer {
				// While holding d.lock inside Timer(), cancel ctx and invoke
				// Execute concurrently so the nested call deterministically
				// selects <-ctx.Done() while neither lock nor steal is ready.
				cancel()
				if err := debouncer.Execute(ctx, op); err != ctx.Err() {
					t.Errorf("nested Execute: got err=%v, want %v", err, ctx.Err())
				}
				return fc.Timer(d)
			},
		}
		debouncer = Debounce(wait).WithClock(clock.New(sched))

		if err := debouncer.Execute(ctx, op); err != ctx.Err() {
			t.Fatalf("expected ctx.Err()==err, got err=%v, ctx.Err()=%v", err, ctx.Err())
		}
		if n != 0 {
			t.Fatalf("expected n==0, got %d", n)
		}
	})
}

func TestDebounceExecutorConcurrentSteal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wait = time.Second

		var n uint64
		op := Op(func(_ context.Context) error {
			n++
			return nil
		})

		fc := fakeclock.Unix()
		debouncer := Debounce(wait).WithClock(fc.Clock())

		first := make(chan error, 1)
		go func() {
			first <- debouncer.Execute(t.Context(), op)
		}()
		synctest.Wait() // first Execute is waiting on timer/steal/ctx

		second := make(chan error, 1)
		go func() {
			second <- debouncer.Execute(t.Context(), op)
		}()
		synctest.Wait() // second Execute stole the lock and reset timer

		if err := <-first; err != ErrDebounced {
			t.Fatalf("expected ErrDebounced, got %v", err)
		}

		fc.Advance(wait)
		if err := <-second; err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if n != 1 {
			t.Fatalf("expected n==1, got %d", n)
		}
	})
}

func TestDebounceExecutorStaleFreeReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const wait = time.Second

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var n uint64
		op := func(_ context.Context) error {
			n++
			return nil
		}

		fc := fakeclock.Unix()
		debouncer := Debounce(wait).WithClock(fc.Clock())

		// Cancel an in-flight debounce, then run a second debounce to confirm
		// Stop() leaves the reused timer cleanly drained and stale-free.
		first := make(chan error, 1)
		go func() {
			first <- debouncer.Execute(ctx, op)
		}()
		synctest.Wait()
		cancel()
		if err := <-first; err != ctx.Err() {
			t.Fatalf("first Execute: got %v, want %v", err, ctx.Err())
		}

		second := make(chan error, 1)
		go func() {
			second <- debouncer.Execute(t.Context(), op)
		}()
		synctest.Wait()

		fc.Advance(wait / 2)
		synctest.Wait()
		if n != 0 {
			t.Fatalf("second Execute ran early before full wait: n=%d", n)
		}

		fc.Advance(wait / 2)
		if err := <-second; err != nil {
			t.Fatalf("second Execute: unexpected error %v", err)
		}
		if n != 1 {
			t.Fatalf("expected n==1, got %d", n)
		}
	})
}
