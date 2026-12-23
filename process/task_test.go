package process

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestLeaf(t *testing.T) {
	errCB := errors.New("callback error")
	errStop := errors.New("stop error")
	errRun := errors.New("run error")

	t.Run("CallbackReturnsGracefulStopNil", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			leaf := Leaf(func(ctx context.Context) error {
				<-ctx.Done()
				return errRun
			}, nil)
			err := leaf.Run(t.Context(), func(_ context.Context) error {
				return nil
			})
			if !errors.Is(err, errRun) {
				t.Fatalf("Leaf.Run() = %v, want %v", err, errRun)
			}
		})
	})

	t.Run("CallbackErrorOverridesStopAndRun", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			leaf := Leaf(
				func(ctx context.Context) error {
					<-ctx.Done()
					return errRun
				},
				func(_ context.Context) error {
					return errStop
				},
			)
			err := leaf.Run(t.Context(), func(_ context.Context) error {
				return errCB
			})
			if !errors.Is(err, errCB) {
				t.Fatalf("Leaf.Run() = %v, want %v", err, errCB)
			}
		})
	})

	t.Run("GracefulStopErrorOverridesRun", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			leaf := Leaf(
				func(ctx context.Context) error {
					<-ctx.Done()
					return errRun
				},
				func(_ context.Context) error {
					return errStop
				},
			)
			err := leaf.Run(t.Context(), func(_ context.Context) error {
				return nil
			})
			if !errors.Is(err, errStop) {
				t.Fatalf("Leaf.Run() = %v, want %v", err, errStop)
			}
		})
	})

	t.Run("BgCtxAliveDuringGracefulStop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fgStarted := make(chan struct{})
			inStop := make(chan struct{})
			allowStop := make(chan struct{})
			var bgCanceledDuringStop bool
			var bgCanceledAfterStop bool

			leaf := Leaf(
				func(ctx context.Context) error {
					close(fgStarted)
					<-inStop
					bgCanceledDuringStop = ctx.Err() != nil
					close(allowStop)
					<-ctx.Done()
					bgCanceledAfterStop = true
					return nil
				},
				func(_ context.Context) error {
					close(inStop)
					<-allowStop
					return nil
				},
			)

			err := leaf.Run(t.Context(), func(_ context.Context) error {
				<-fgStarted
				return nil
			})
			if err != nil {
				t.Fatalf("Leaf.Run() = %v, want nil", err)
			}
			if bgCanceledDuringStop {
				t.Fatal("bgctx was canceled before gracefulStop returned")
			}
			if !bgCanceledAfterStop {
				t.Fatal("bgctx was not canceled after gracefulStop returned")
			}
		})
	})

	t.Run("ForegroundEarlyExitCancelsCallbackAndRunsStop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var stopCalled bool
			leaf := Leaf(
				func(_ context.Context) error {
					return errRun
				},
				func(_ context.Context) error {
					stopCalled = true
					return nil
				},
			)
			err := leaf.Run(t.Context(), func(ctx context.Context) error {
				<-ctx.Done()
				return nil
			})
			if !errors.Is(err, errRun) {
				t.Fatalf("Leaf.Run() = %v, want %v", err, errRun)
			}
			if !stopCalled {
				t.Fatal("gracefulStop was not invoked after foreground early exit")
			}
		})
	})

	t.Run("ForegroundEarlyExitNilWithCallbackError", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			leaf := Leaf(func(_ context.Context) error {
				return nil
			}, nil)
			err := leaf.Run(t.Context(), func(ctx context.Context) error {
				<-ctx.Done()
				return errCB
			})
			if !errors.Is(err, errCB) {
				t.Fatalf("Leaf.Run() = %v, want %v", err, errCB)
			}
		})
	})
}

func TestStartStop(t *testing.T) {
	errStart := errors.New("start error")
	errCB := errors.New("callback error")
	errStop := errors.New("stop error")

	t.Run("StartErrorSkipsCallbackAndStop", func(t *testing.T) {
		var cbCalled, stopCalled bool
		r := StartStop(
			func(_ context.Context) error { return errStart },
			func(_ context.Context) error {
				stopCalled = true
				return nil
			},
		)
		err := r.Run(t.Context(), func(_ context.Context) error {
			cbCalled = true
			return nil
		})
		if !errors.Is(err, errStart) {
			t.Fatalf("StartStop.Run() = %v, want %v", err, errStart)
		}
		if cbCalled || stopCalled {
			t.Fatalf("cbCalled=%v stopCalled=%v, want both false", cbCalled, stopCalled)
		}
	})

	t.Run("NilGracefulStop", func(t *testing.T) {
		r := StartStop(func(_ context.Context) error { return nil }, nil)
		if err := r.Run(t.Context(), func(_ context.Context) error { return nil }); err != nil {
			t.Fatalf("StartStop(nil stop).Run() = %v, want nil", err)
		}
		if err := r.Run(t.Context(), func(_ context.Context) error { return errCB }); !errors.Is(err, errCB) {
			t.Fatalf("StartStop(nil stop).Run() = %v, want %v", err, errCB)
		}
	})

	t.Run("CallbackErrorOverridesStopError", func(t *testing.T) {
		r := StartStop(
			func(_ context.Context) error { return nil },
			func(_ context.Context) error { return errStop },
		)
		err := r.Run(t.Context(), func(_ context.Context) error { return errCB })
		if !errors.Is(err, errCB) {
			t.Fatalf("StartStop.Run() = %v, want %v", err, errCB)
		}
	})

	t.Run("StopErrorReturnedWhenCallbackNil", func(t *testing.T) {
		r := StartStop(
			func(_ context.Context) error { return nil },
			func(_ context.Context) error { return errStop },
		)
		err := r.Run(t.Context(), func(_ context.Context) error { return nil })
		if !errors.Is(err, errStop) {
			t.Fatalf("StartStop.Run() = %v, want %v", err, errStop)
		}
	})

	t.Run("WrapsLeafProcess", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			started := make(chan struct{})
			stopped := make(chan struct{})
			p := New(
				t.Context(),
				Leaf(func(ctx context.Context) error {
					close(started)
					<-ctx.Done()
					<-stopped
					return nil
				}, func(_ context.Context) error {
					close(stopped)
					return nil
				}),
			)
			r := StartStop(p.Start, p.Stop)
			if err := r.Run(t.Context(), func(_ context.Context) error {
				<-started
				return nil
			}); err != nil {
				t.Fatalf("StartStop(Process).Run() = %v, want nil", err)
			}
		})
	})
}
