package clock_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

func TestWithDeadlineAndTimeout(t *testing.T) {
	t.Run("Semantics", func(t *testing.T) {
		for _, h := range allClockHarnesses() {
			t.Run(h.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, advance := h.make()
					myCause := errors.New("custom timeout cause")
					parentCause := errors.New("parent boom")
					type ctxKey struct{}
					baseCtx := context.WithValue(t.Context(), ctxKey{}, "val")

					// 1. WithTimeoutCause expires with DeadlineExceeded and custom cause,
					//    preserving Value and propagating to derived child and AfterFunc.
					ctx, cancel := c.WithTimeoutCause(baseCtx, 3*time.Second, myCause)
					defer cancel()

					dl, ok := ctx.Deadline()
					if !ok || !dl.Equal(c.Now().Add(3*time.Second)) {
						t.Fatalf("Deadline() = (%v, %v), want (+3s, true)", dl, ok)
					}
					if got := ctx.Value(ctxKey{}); got != "val" {
						t.Fatalf("Value() = %v, want val", got)
					}

					child, childCancel := context.WithCancel(ctx)
					defer childCancel()

					afterCh := make(chan struct{})
					context.AfterFunc(ctx, func() { close(afterCh) })

					advance(2 * time.Second)
					if err := ctx.Err(); err != nil {
						t.Fatalf("ctx.Err() before deadline = %v, want nil", err)
					}
					advance(time.Second)
					<-ctx.Done()
					<-child.Done()
					<-afterCh

					if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
						t.Fatalf("ctx.Err() = %v, want DeadlineExceeded", ctx.Err())
					}
					if !errors.Is(context.Cause(ctx), myCause) {
						t.Fatalf("Cause(ctx) = %v, want %v", context.Cause(ctx), myCause)
					}
					if !errors.Is(child.Err(), context.DeadlineExceeded) {
						t.Fatalf("child.Err() = %v, want DeadlineExceeded", child.Err())
					}
					if !errors.Is(context.Cause(child), myCause) {
						t.Fatalf("Cause(child) = %v, want %v", context.Cause(child), myCause)
					}

					// 2. WithDeadline without custom cause sets Cause == DeadlineExceeded.
					ctxNoCause, cancelNoCause := c.WithDeadline(baseCtx, c.Now().Add(time.Second))
					defer cancelNoCause()
					advance(time.Second)
					<-ctxNoCause.Done()
					if !errors.Is(ctxNoCause.Err(), context.DeadlineExceeded) {
						t.Fatalf("WithDeadline Err() = %v, want DeadlineExceeded", ctxNoCause.Err())
					}
					if !errors.Is(context.Cause(ctxNoCause), context.DeadlineExceeded) {
						t.Fatalf("WithDeadline Cause() = %v, want DeadlineExceeded", context.Cause(ctxNoCause))
					}

					// 3. Manual cancel before Done() is ever called uses shared closed channel
					//    and ensures Done() is closed whenever Err() != nil.
					ctxManual, cancelManual := c.WithTimeoutCause(baseCtx, 10*time.Second, myCause)
					cancelManual()
					if !errors.Is(ctxManual.Err(), context.Canceled) {
						t.Fatalf("manual cancel Err() = %v, want Canceled", ctxManual.Err())
					}
					select {
					case <-ctxManual.Done():
					default:
						t.Fatal("Done() not closed after Err() != nil")
					}
					if !errors.Is(context.Cause(ctxManual), context.Canceled) {
						t.Fatalf("manual cancel Cause() = %v, want Canceled", context.Cause(ctxManual))
					}

					// 4. Parent cancellation propagates parent's Err and Cause.
					parent, parentCancel := context.WithCancelCause(baseCtx)
					ctxParent, cancelParent := c.WithTimeoutCause(parent, 10*time.Second, myCause)
					defer cancelParent()
					parentCancel(parentCause)
					<-ctxParent.Done()
					if !errors.Is(ctxParent.Err(), context.Canceled) {
						t.Fatalf("parent cancel Err() = %v, want Canceled", ctxParent.Err())
					}
					if !errors.Is(context.Cause(ctxParent), parentCause) {
						t.Fatalf("parent cancel Cause() = %v, want %v", context.Cause(ctxParent), parentCause)
					}

					// 5. Already-canceled parent takes precedence over already-elapsed deadline.
					ctxAlreadyParent, cancelAlreadyParent := c.WithTimeoutCause(parent, -time.Second, myCause)
					defer cancelAlreadyParent()
					if !errors.Is(ctxAlreadyParent.Err(), context.Canceled) {
						t.Fatalf("already-canceled parent Err() = %v, want Canceled", ctxAlreadyParent.Err())
					}
					if !errors.Is(context.Cause(ctxAlreadyParent), parentCause) {
						t.Fatalf("already-canceled parent Cause() = %v, want %v", context.Cause(ctxAlreadyParent), parentCause)
					}

					// 6. Already-elapsed deadline expires immediately with custom cause.
					ctxPast, cancelPast := c.WithDeadlineCause(baseCtx, c.Now().Add(-time.Second), myCause)
					defer cancelPast()
					<-ctxPast.Done()
					if !errors.Is(ctxPast.Err(), context.DeadlineExceeded) {
						t.Fatalf("past deadline Err() = %v, want DeadlineExceeded", ctxPast.Err())
					}
					if !errors.Is(context.Cause(ctxPast), myCause) {
						t.Fatalf("past deadline Cause() = %v, want %v", context.Cause(ctxPast), myCause)
					}

					// 7. Parent with earlier deadline short-circuits to WithCancel(parent).
					earlyParent, earlyCancel := c.WithTimeout(baseCtx, time.Second)
					defer earlyCancel()
					laterCtx, laterCancel := c.WithTimeoutCause(earlyParent, 5*time.Second, myCause)
					defer laterCancel()
					laterDL, _ := laterCtx.Deadline()
					earlyDL, _ := earlyParent.Deadline()
					if !laterDL.Equal(earlyDL) {
						t.Fatalf("laterCtx Deadline = %v, want earlier parent %v", laterDL, earlyDL)
					}
					laterDL2, laterCancel2 := c.WithDeadlineCause(earlyParent, c.Now().Add(5*time.Second), myCause)
					defer laterCancel2()
					gotDL2, _ := laterDL2.Deadline()
					if !gotDL2.Equal(earlyDL) {
						t.Fatalf("WithDeadlineCause later Deadline = %v, want %v", gotDL2, earlyDL)
					}
					advance(time.Second)
					<-laterCtx.Done()
					if !errors.Is(context.Cause(laterCtx), context.DeadlineExceeded) {
						t.Fatalf("earlier-parent Cause = %v, want DeadlineExceeded", context.Cause(laterCtx))
					}

					// 8. Non-cancelable parent (Done() == nil) works without parent watcher.
					bgCtx, bgCancel := c.WithTimeout(context.WithoutCancel(t.Context()), time.Second)
					defer bgCancel()
					advance(time.Second)
					<-bgCtx.Done()
					if !errors.Is(bgCtx.Err(), context.DeadlineExceeded) {
						t.Fatalf("background parent Err() = %v, want DeadlineExceeded", bgCtx.Err())
					}
				})
			})
		}
	})

	t.Run("NilParentPanics", func(t *testing.T) {
		for _, h := range allClockHarnesses() {
			t.Run(h.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, _ := h.make()
					var nilContext context.Context
					func() {
						defer func() {
							if recover() == nil {
								t.Fatal("WithDeadlineCause(nil) did not panic")
							}
						}()
						_, _ = c.WithDeadlineCause(nilContext, time.Now(), nil)
					}()
					func() {
						defer func() {
							if recover() == nil {
								t.Fatal("WithTimeoutCause(nil) did not panic")
							}
						}()
						_, _ = c.WithTimeoutCause(nilContext, time.Second, nil)
					}()
				})
			})
		}
	})
}

func TestDeadlineCtxAdversarial(t *testing.T) {
	t.Run("ParentCancelDuringSchedule", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			c := clock.New(s)

			parentCause := errors.New("parent canceled mid-schedule")
			parent, parentCancel := context.WithCancelCause(t.Context())
			gate := newStepGate()

			// Schedule #1 is c.Now() fallback; Schedule #2 is the deadline event.
			s.onSched = func(id int, _ time.Duration, ev *scriptedEvent) {
				switch id {
				case 1:
					ev.fire(time.Unix(100, 0).UTC())
				case 2:
					gate.entered <- id
					<-gate.release
				}
			}

			var (
				ctx    context.Context
				cancel context.CancelFunc
				wg     sync.WaitGroup
			)
			wg.Go(func() {
				ctx, cancel = c.WithTimeoutCause(parent, 5*time.Second, errors.New("deadline"))
			})

			<-gate.entered
			parentCancel(parentCause)
			synctest.Wait()
			close(gate.release)
			wg.Wait()
			defer cancel()

			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("ctx.Err() = %v, want Canceled", ctx.Err())
			}
			if !errors.Is(context.Cause(ctx), parentCause) {
				t.Fatalf("Cause = %v, want %v", context.Cause(ctx), parentCause)
			}
			if s.event(2).State() != evStopped {
				t.Fatalf("ev2 state = %v, want evStopped", s.event(2).State())
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("ExpiryBeforeScheduleReturns", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			c := clock.New(s)
			myCause := errors.New("expired before install")
			gate := newStepGate()

			s.onSched = func(id int, _ time.Duration, ev *scriptedEvent) {
				switch id {
				case 1:
					ev.fire(time.Unix(100, 0).UTC())
				case 2:
					ev.fire(time.Unix(105, 0).UTC())
					gate.entered <- id
					<-gate.release
				}
			}

			var (
				ctx    context.Context
				cancel context.CancelFunc
				wg     sync.WaitGroup
			)
			wg.Go(func() {
				ctx, cancel = c.WithTimeoutCause(t.Context(), 5*time.Second, myCause)
			})

			<-gate.entered
			synctest.Wait()
			close(gate.release)
			wg.Wait()
			defer cancel()

			<-ctx.Done()
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("ctx.Err() = %v, want DeadlineExceeded", ctx.Err())
			}
			if !errors.Is(context.Cause(ctx), myCause) {
				t.Fatalf("Cause = %v, want %v", context.Cause(ctx), myCause)
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})
}

type spyDeadlineScheduler struct {
	base  *clock.Clock
	calls int
}

func (s *spyDeadlineScheduler) Schedule(d time.Duration, f func(time.Time)) clock.Event {
	return s.base.Schedule(d, f)
}

func (s *spyDeadlineScheduler) Now() time.Time {
	return s.base.Now()
}

func (s *spyDeadlineScheduler) WithDeadlineCause(
	parent context.Context,
	d time.Time,
	cause error,
) (context.Context, context.CancelFunc) {
	s.calls++
	return s.base.WithDeadlineCause(parent, d, cause)
}

func TestDeadlineSchedulerDelegation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spy := &spyDeadlineScheduler{base: clock.System()}
		c := clock.New(spy)

		myCause := errors.New("custom deadline")
		ctx1, cancel1 := c.WithDeadlineCause(t.Context(), c.Now().Add(time.Second), myCause)
		defer cancel1()
		ctx2, cancel2 := c.WithTimeoutCause(t.Context(), time.Second, myCause)
		defer cancel2()

		if spy.calls != 2 {
			t.Fatalf("DeadlineScheduler.WithDeadlineCause calls = %d, want 2", spy.calls)
		}

		synctest.Sleep(time.Second)
		if !errors.Is(context.Cause(ctx1), myCause) || !errors.Is(context.Cause(ctx2), myCause) {
			t.Fatalf("causes = (%v, %v), want %v", context.Cause(ctx1), context.Cause(ctx2), myCause)
		}

		// Wrapping clock.System() in clock.New preserves DeadlineScheduler delegation.
		wrapped := clock.New(clock.System())
		ctx3, cancel3 := wrapped.WithTimeout(t.Context(), time.Second)
		defer cancel3()
		synctest.Sleep(time.Second)
		if !errors.Is(ctx3.Err(), context.DeadlineExceeded) {
			t.Fatalf("wrapped WithTimeout Err = %v, want DeadlineExceeded", ctx3.Err())
		}
	})
}
