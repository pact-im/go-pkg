package process

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
)

func TestGroupSizes(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(...Runner) Runner
	}{
		{"Parallel", Parallel},
		{"Sequential", Sequential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for count := range 5 {
				t.Run("N="+strconv.Itoa(count), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						expected := make([]int, count)
						for i := range expected {
							expected[i] = i
						}

						values := make([]int, count)
						deps := make([]Runner, count)
						for i := range deps {
							deps[i] = RunnerFunc(func(ctx context.Context, callback Callback) error {
								values[i] = i
								return callback(ctx)
							})
						}

						r := tc.make(deps...)
						if count > 0 {
							// Mutating caller slice must not affect r.
							deps[0] = RunnerFunc(func(_ context.Context, _ Callback) error {
								return errors.New("mutated")
							})
						}

						if err := r.Run(t.Context(), func(_ context.Context) error {
							return nil
						}); err != nil {
							t.Fatalf("Run() = %v, want nil", err)
						}
						if !slices.Equal(values, expected) {
							t.Fatalf("values = %v, want %v", values, expected)
						}
					})
				})
			}
		})
	}
}

func TestSequentialLIFOOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var started, stopped []int
		deps := make([]Runner, 3)
		for i := range deps {
			deps[i] = RunnerFunc(func(ctx context.Context, callback Callback) error {
				started = append(started, i)
				err := callback(ctx)
				stopped = append(stopped, i)
				return err
			})
		}

		if err := Sequential(deps...).Run(t.Context(), func(_ context.Context) error {
			return nil
		}); err != nil {
			t.Fatalf("Sequential.Run() = %v, want nil", err)
		}
		if want := []int{0, 1, 2}; !slices.Equal(started, want) {
			t.Fatalf("started = %v, want %v", started, want)
		}
		if want := []int{2, 1, 0}; !slices.Equal(stopped, want) {
			t.Fatalf("stopped = %v, want %v", stopped, want)
		}
	})
}

func TestGroupStartFailureStopsStartedDeps(t *testing.T) {
	errBoom := errors.New("start boom")

	for _, tc := range []struct {
		name string
		make func(...Runner) Runner
	}{
		{"Parallel", Parallel},
		{"Sequential", Sequential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dep0Entered := make(chan struct{})
				failDep1 := make(chan struct{})
				var dep0Stopped bool
				var dep2Started bool
				var cbCalled bool

				dep0 := RunnerFunc(func(ctx context.Context, callback Callback) error {
					close(dep0Entered)
					err := callback(ctx)
					dep0Stopped = true
					return err
				})
				dep1 := RunnerFunc(func(_ context.Context, _ Callback) error {
					<-failDep1
					return errBoom
				})
				dep2 := RunnerFunc(func(ctx context.Context, _ Callback) error {
					dep2Started = true
					<-ctx.Done()
					return nil
				})

				deps := []Runner{dep0, dep1}
				if tc.name == "Sequential" {
					deps = append(deps, dep2)
				}

				errCh := make(chan error, 1)
				go func() {
					errCh <- tc.make(deps...).Run(t.Context(), func(_ context.Context) error {
						cbCalled = true
						return nil
					})
				}()

				<-dep0Entered
				synctest.Wait()
				close(failDep1)
				synctest.Wait()

				err := <-errCh
				if !errors.Is(err, errBoom) {
					t.Fatalf("Run() = %v, want %v", err, errBoom)
				}
				if cbCalled {
					t.Fatal("callback was invoked despite startup failure")
				}
				if !dep0Stopped {
					t.Fatal("started dependency was not stopped")
				}
				if tc.name == "Sequential" && dep2Started {
					t.Fatal("dep2 started after dep1 failed in Sequential")
				}
			})
		})
	}
}

func TestGroupStartEarlyCrashAbortsWithoutCallback(t *testing.T) {
	errCrash := errors.New("startup crash")

	for _, tc := range []struct {
		name string
		make func(...Runner) Runner
	}{
		{"Parallel", Parallel},
		{"Sequential", Sequential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dep1Starting := make(chan struct{})
				crashDep0 := make(chan struct{})
				var dep1Aborted bool
				var cbCalled bool

				dep0 := RunnerFunc(func(ctx context.Context, callback Callback) error {
					cbctx, cbcancel := context.WithCancel(ctx)
					var wg sync.WaitGroup
					wg.Go(func() {
						<-crashDep0
						cbcancel()
					})
					_ = callback(cbctx)
					wg.Wait()
					return errCrash
				})
				dep1 := RunnerFunc(func(ctx context.Context, _ Callback) error {
					close(dep1Starting)
					<-ctx.Done()
					dep1Aborted = true
					return ctx.Err()
				})

				errCh := make(chan error, 1)
				go func() {
					errCh <- tc.make(dep0, dep1).Run(t.Context(), func(_ context.Context) error {
						cbCalled = true
						return nil
					})
				}()

				<-dep1Starting
				synctest.Wait()
				close(crashDep0)
				synctest.Wait()

				err := <-errCh
				if !errors.Is(err, errCrash) {
					t.Fatalf("Run() = %v, want %v", err, errCrash)
				}
				if cbCalled {
					t.Fatal("callback was invoked despite dependency crash during startup")
				}
				if !dep1Aborted {
					t.Fatal("sibling startup was not aborted")
				}
			})
		})
	}
}

func TestGroupStartCancelNotSwallowed(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(...Runner) Runner
	}{
		{"Parallel", Parallel},
		{"Sequential", Sequential},
	} {
		t.Run(tc.name+"/PreCanceled", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				cancel()

				var spawned, cbCalled bool
				dep := RunnerFunc(func(ctx context.Context, callback Callback) error {
					spawned = true
					return callback(ctx)
				})

				err := tc.make(dep, dep).Run(ctx, func(_ context.Context) error {
					cbCalled = true
					return nil
				})
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Run() = %v, want context.Canceled", err)
				}
				if spawned || cbCalled {
					t.Fatalf("spawned=%v cbCalled=%v, want both false", spawned, cbCalled)
				}
			})
		})

		t.Run(tc.name+"/MidStartup", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				dep0InStart := make(chan struct{})
				dep1Ready := make(chan struct{})
				allowDep0Exit := make(chan struct{})
				allowDep1Exit := make(chan struct{})
				var cbCalled bool

				dep0 := RunnerFunc(func(ctx context.Context, _ Callback) error {
					close(dep0InStart)
					<-ctx.Done()
					<-allowDep0Exit
					return nil
				})
				dep1 := RunnerFunc(func(_ context.Context, callback Callback) error {
					close(dep1Ready)
					// Use t.Context() for callback so parent cancel triggers graceful
					// stopAll rather than racing abortStart against startDone.
					err := callback(t.Context())
					<-allowDep1Exit
					return err
				})

				errCh := make(chan error, 1)
				go func() {
					errCh <- tc.make(dep0, dep1).Run(ctx, func(_ context.Context) error {
						cbCalled = true
						return nil
					})
				}()

				<-dep0InStart
				if tc.name == "Parallel" {
					<-dep1Ready
				}
				synctest.Wait()
				cancel()
				synctest.Wait()
				close(allowDep0Exit)
				close(allowDep1Exit)
				synctest.Wait()

				err := <-errCh
				if err == nil {
					t.Fatal("Run() returned nil after startup cancellation")
				}
				if cbCalled {
					t.Fatal("callback was invoked despite canceled startup")
				}
			})
		})
	}
}

func TestGroupDependencyEarlyExitCancelsCallback(t *testing.T) {
	errCrash := errors.New("dep crashed")

	for _, tc := range []struct {
		name string
		make func(...Runner) Runner
	}{
		{"Parallel", Parallel},
		{"Sequential", Sequential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				crash := make(chan struct{})
				allowCBReturn := make(chan struct{})
				var cbReturned bool
				var unwoundAfterCB bool
				var dep1Stopped bool

				dep0 := RunnerFunc(func(ctx context.Context, callback Callback) error {
					cbctx, cbcancel := context.WithCancel(ctx)
					var wg sync.WaitGroup
					wg.Go(func() {
						<-crash
						cbcancel()
					})
					_ = callback(cbctx)
					unwoundAfterCB = cbReturned
					wg.Wait()
					return errCrash
				})
				dep1 := RunnerFunc(func(ctx context.Context, callback Callback) error {
					err := callback(ctx)
					dep1Stopped = true
					return err
				})

				errCh := make(chan error, 1)
				inCB := make(chan struct{})
				go func() {
					errCh <- tc.make(dep0, dep1).Run(t.Context(), func(ctx context.Context) error {
						close(inCB)
						<-ctx.Done()
						<-allowCBReturn
						cbReturned = true
						return nil
					})
				}()

				<-inCB
				synctest.Wait()
				close(crash)
				synctest.Wait()
				close(allowCBReturn)
				synctest.Wait()

				err := <-errCh
				if !errors.Is(err, errCrash) {
					t.Fatalf("Run() = %v, want %v", err, errCrash)
				}
				if !unwoundAfterCB {
					t.Fatal("crashed dependency unwound before main callback returned")
				}
				if !dep1Stopped {
					t.Fatal("sibling dependency was not stopped")
				}
			})
		})
	}
}

func TestGroupCleanShutdownOnParentCancel(t *testing.T) {
	for _, tc := range []struct {
		name string
		make func(...Runner) Runner
	}{
		{"Parallel", Parallel},
		{"Sequential", Sequential},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				inCB := make(chan struct{})

				errCh := make(chan error, 1)
				go func() {
					errCh <- tc.make(Nop(), Nop()).Run(ctx, func(cbctx context.Context) error {
						close(inCB)
						<-cbctx.Done()
						return nil
					})
				}()

				<-inCB
				synctest.Wait()
				cancel()
				synctest.Wait()

				if err := <-errCh; err != nil {
					t.Fatalf("Run() = %v, want nil on clean shutdown", err)
				}
			})
		})
	}
}

func TestGroupErrorPrecedenceAndEarlyNilExit(t *testing.T) {
	errCB := errors.New("callback error")
	errStop := errors.New("stop error")

	for _, tc := range []struct {
		name string
		make func(...Runner) Runner
	}{
		{"Parallel", Parallel},
		{"Sequential", Sequential},
	} {
		t.Run(tc.name+"/CallbackOverridesStop", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dep := RunnerFunc(func(ctx context.Context, callback Callback) error {
					_ = callback(ctx)
					return errStop
				})
				err := tc.make(dep, Nop()).Run(t.Context(), func(_ context.Context) error {
					return errCB
				})
				if !errors.Is(err, errCB) {
					t.Fatalf("Run() = %v, want %v", err, errCB)
				}
			})
		})

		t.Run(tc.name+"/EarlyNilExit", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				allowExit := make(chan struct{})
				dep1Ready := make(chan struct{})
				earlyNil := RunnerFunc(func(_ context.Context, _ Callback) error {
					<-allowExit
					return nil
				})
				dep1 := RunnerFunc(func(ctx context.Context, callback Callback) error {
					close(dep1Ready)
					return callback(ctx)
				})

				errCh := make(chan error, 1)
				go func() {
					errCh <- tc.make(earlyNil, dep1).Run(t.Context(), func(_ context.Context) error {
						t.Error("callback should not run on early nil exit")
						return nil
					})
				}()

				if tc.name == "Parallel" {
					<-dep1Ready
				}
				synctest.Wait()
				close(allowExit)
				synctest.Wait()

				if err := <-errCh; !errors.Is(err, ErrEarlyExit) {
					t.Fatalf("Run() = %v, want ErrEarlyExit", err)
				}
			})
		})
	}
}
