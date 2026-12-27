package amqpprocess

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
	"go.pact.im/x/process"
)

func TestSessionEpochNoOverlapAndGracefulStopOnLiveChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			conn connCore[*fakeConn, *fakeChannel]
			sess channelCore[*fakeConn, *fakeChannel]
		)

		var (
			activeEpochs atomic.Int32
			epochCount   atomic.Int32
			gracefulLive atomic.Bool
		)
		chans := make(chan *fakeChannel, 4)

		err := conn.run(
			t.Context(),
			func(ctx context.Context) error {
				return sess.run(
					ctx,
					func(_ context.Context) error {
						ch1 := <-chans
						synctest.Wait()
						// Drop ch1 -> epoch 1 must unwind completely before epoch 2 starts.
						ch1.drop(&amqp.Error{Code: 406, Reason: "precondition"})
						<-chans
						synctest.Wait()
						return nil
					},
					channelConfig[*fakeConn, *fakeChannel]{
						conn: &conn,
						exec: flaky.Retry(flaky.Limit(4, flaky.Constant(0))),
						build: func(_ context.Context, ch *fakeChannel) (process.Runner, error) {
							return process.RunnerFunc(func(ctx context.Context, cb process.Callback) error {
								if activeEpochs.Add(1) != 1 {
									t.Error("overlapping channel epochs detected")
								}
								defer activeEpochs.Add(-1)
								epochCount.Add(1)
								chans <- ch

								cbErr := cb(ctx)
								// During graceful shutdown, ctx is uncanceled and ch is still open.
								if ctx.Err() == nil && !ch.IsClosed() {
									gracefulLive.Store(true)
								}
								return cbErr
							}), nil
						},
					},
				)
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(_ context.Context) (*fakeConn, error) { return newFakeConn(), nil },
			},
		)
		if err != nil {
			t.Fatalf("conn.run() = %v, want nil", err)
		}
		if epochCount.Load() != 2 {
			t.Fatalf("epochCount = %d, want 2", epochCount.Load())
		}
		if !gracefulLive.Load() {
			t.Fatal("graceful stop did not observe live channel and uncanceled ctx")
		}
	})
}

func TestSessionRunnerSelfExitReopens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			conn connCore[*fakeConn, *fakeChannel]
			sess channelCore[*fakeConn, *fakeChannel]
		)

		exitEpoch1 := make(chan struct{})
		epochStarted := make(chan int32, 4)
		var (
			epochs   atomic.Int32
			errCount atomic.Int32
		)

		err := conn.run(
			t.Context(),
			func(ctx context.Context) error {
				return sess.run(
					ctx,
					func(_ context.Context) error {
						<-epochStarted
						synctest.Wait()
						close(exitEpoch1)
						<-epochStarted
						synctest.Wait()
						if epochs.Load() != 2 {
							t.Fatalf("epochs = %d, want 2", epochs.Load())
						}
						return nil
					},
					channelConfig[*fakeConn, *fakeChannel]{
						conn: &conn,
						exec: flaky.Retry(flaky.Limit(4, flaky.Constant(0))),
						build: func(_ context.Context, _ *fakeChannel) (process.Runner, error) {
							n := epochs.Add(1)
							return process.Leaf(
								func(ctx context.Context) error {
									epochStarted <- n
									if n == 1 {
										<-exitEpoch1
										return ErrConsumerClosed
									}
									<-ctx.Done()
									return nil
								},
								nil,
							), nil
						},
						onError: func(_ context.Context, err error) {
							if errors.Is(err, ErrConsumerClosed) {
								errCount.Add(1)
							}
						},
					},
				)
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(_ context.Context) (*fakeConn, error) { return newFakeConn(), nil },
			},
		)
		if err != nil {
			t.Fatalf("conn.run() = %v, want nil", err)
		}
		if errCount.Load() != 1 {
			t.Fatalf("errCount = %d, want 1", errCount.Load())
		}
	})
}

func TestSessionPanicsOnNilFields(t *testing.T) {
	t.Run("NilConnection", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic")
			}
		}()
		var s Session
		_ = s.Run(t.Context(), func(context.Context) error { return nil })
	})
	t.Run("NilBuild", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic")
			}
		}()
		s := Session{Connection: &Connection{}}
		_ = s.Run(t.Context(), func(context.Context) error { return nil })
	})
}

func TestSessionAlreadyRunningAndBuildErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			conn connCore[*fakeConn, *fakeChannel]
			sess channelCore[*fakeConn, *fakeChannel]
		)
		wantErr := errors.New("fatal build error")

		err := conn.run(
			t.Context(),
			func(ctx context.Context) error {
				synctest.Wait()
				err := sess.run(
					ctx,
					func(cbCtx context.Context) error {
						if err := sess.run(cbCtx, func(context.Context) error { return nil }, channelConfig[*fakeConn, *fakeChannel]{conn: &conn}); !errors.Is(err, errAlreadyRunning) {
							t.Fatalf("concurrent sess.run() = %v, want errAlreadyRunning", err)
						}
						<-cbCtx.Done()
						return cbCtx.Err()
					},
					channelConfig[*fakeConn, *fakeChannel]{
						conn: &conn,
						build: func(_ context.Context, _ *fakeChannel) (process.Runner, error) {
							return nil, wantErr
						},
					},
				)
				if !errors.Is(err, wantErr) {
					t.Fatalf("sess.run() = %v, want %v", err, wantErr)
				}

				startErr := errors.New("fatal runner start")
				err = sess.run(
					ctx,
					func(cbCtx context.Context) error {
						<-cbCtx.Done()
						return cbCtx.Err()
					},
					channelConfig[*fakeConn, *fakeChannel]{
						conn: &conn,
						build: func(_ context.Context, _ *fakeChannel) (process.Runner, error) {
							return process.RunnerFunc(func(context.Context, process.Callback) error {
								return startErr
							}), nil
						},
					},
				)
				if !errors.Is(err, startErr) {
					t.Fatalf("sess.run(startErr) = %v, want %v", err, startErr)
				}
				return nil
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(_ context.Context) (*fakeConn, error) { return newFakeConn(), nil },
			},
		)
		if err != nil {
			t.Fatalf("conn.run() = %v, want nil", err)
		}
	})
}

func TestSessionEdgeCases(t *testing.T) {
	t.Run("ExecutorDoesNotOpen", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				conn connCore[*fakeConn, *fakeChannel]
				sess channelCore[*fakeConn, *fakeChannel]
			)
			err := conn.run(
				t.Context(),
				func(ctx context.Context) error {
					synctest.Wait()
					return sess.run(
						ctx,
						func(cbCtx context.Context) error { <-cbCtx.Done(); return nil },
						channelConfig[*fakeConn, *fakeChannel]{
							conn:  &conn,
							exec:  flaky.ExecutorFunc(func(context.Context, flaky.Op) error { return nil }),
							build: func(context.Context, *fakeChannel) (process.Runner, error) { return process.Nop(), nil },
						},
					)
				},
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) { return newFakeConn(), nil },
				},
			)
			if err != nil {
				t.Fatalf("conn.run() = %v, want nil", err)
			}
		})
	})

	t.Run("OpenAttemptErrorsAndCloseError", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				conn connCore[*fakeConn, *fakeChannel]
				sess channelCore[*fakeConn, *fakeChannel]
			)
			fc := newFakeConn()
			fc.channelErr = errors.New("transient channel open error")
			var (
				attempts atomic.Int32
				gotErrs  []error
			)
			closeErr := errors.New("graceful channel close failed")
			chans := make(chan *fakeChannel, 4)

			err := conn.run(
				t.Context(),
				func(ctx context.Context) error {
					synctest.Wait()
					return sess.run(
						ctx,
						func(_ context.Context) error {
							ch1 := <-chans
							synctest.Wait()
							// Graceful ch.Close() sends nil on chClose -> amqp.ErrClosed.
							_ = ch1.Close()
							ch2 := <-chans
							synctest.Wait()
							ch2.closeErr = closeErr
							return nil
						},
						channelConfig[*fakeConn, *fakeChannel]{
							conn: &conn,
							exec: flaky.ExecutorFunc(func(ctx context.Context, op flaky.Op) error {
								for {
									err := op(ctx)
									if err == nil {
										return nil
									}
									if attempts.Add(1) == 1 {
										fc.channelErr = nil
									}
								}
							}),
							build: func(_ context.Context, ch *fakeChannel) (process.Runner, error) {
								chans <- ch
								return process.Nop(), nil
							},
							onError: func(_ context.Context, err error) {
								gotErrs = append(gotErrs, err)
							},
						},
					)
				},
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) { return fc, nil },
				},
			)
			if err != nil {
				t.Fatalf("conn.run() = %v, want nil", err)
			}
			if len(gotErrs) != 2 || !errors.Is(gotErrs[0], amqp.ErrClosed) || !errors.Is(gotErrs[1], closeErr) {
				t.Fatalf("gotErrs = %v, want [amqp.ErrClosed, %v]", gotErrs, closeErr)
			}
		})
	})

	t.Run("ConnClosedBeforeOpenAttemptAndReturnDrainCancel", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				conn connCore[*fakeConn, *fakeChannel]
				sess channelCore[*fakeConn, *fakeChannel]
			)
			conns := make(chan *fakeConn, 2)
			built := make(chan struct{})
			var droppedOnce atomic.Bool

			err := conn.run(
				t.Context(),
				func(ctx context.Context) error {
					synctest.Wait()
					c1 := <-conns
					return sess.run(
						ctx,
						func(_ context.Context) error {
							<-conns
							<-built
							synctest.Wait()
							return nil
						},
						channelConfig[*fakeConn, *fakeChannel]{
							conn: &conn,
							exec: flaky.ExecutorFunc(func(execCtx context.Context, op flaky.Op) error {
								if droppedOnce.CompareAndSwap(false, true) {
									c1.drop(&amqp.Error{Code: 320, Reason: "drop"}, false)
									synctest.Wait()
								}
								return op(execCtx)
							}),
							build: func(context.Context, *fakeChannel) (process.Runner, error) {
								close(built)
								return process.Nop(), nil
							},
						},
					)
				},
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) {
						fc := newFakeConn()
						conns <- fc
						return fc, nil
					},
					exec: flaky.Retry(flaky.Limit(2, flaky.Constant(0))),
				},
			)
			if err != nil {
				t.Fatalf("conn.run() = %v, want nil", err)
			}

			// Directly verify startReturnDrain exits cleanly on ctx cancellation
			// even when the returns channel remains open.
			rctx, rcancel := context.WithCancel(t.Context())
			var wg sync.WaitGroup
			startReturnDrain(rctx, &wg, make(chan amqp.Return), func(context.Context, amqp.Return) {})
			synctest.Wait()
			rcancel()
			wg.Wait()
		})
	})
}
