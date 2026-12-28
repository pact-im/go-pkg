package amqpprocess

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
)

func TestConnectionReconnectBlockedAndReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var core connCore[*fakeConn, *fakeChannel]

		var (
			dialCount atomic.Int32
			conns     = make(chan *fakeConn, 4)
			errCount  atomic.Int32
			blkCount  atomic.Int32
		)
		cfg := connConfig[*fakeConn, *fakeChannel]{
			connect: func(_ context.Context) (*fakeConn, error) {
				dialCount.Add(1)
				fc := newFakeConn()
				conns <- fc
				return fc, nil
			},
			exec:      flaky.Retry(flaky.Limit(4, flaky.Constant(0))),
			onError:   func(_ context.Context, _ error) { errCount.Add(1) },
			onBlocked: func(_ context.Context, _ amqp.Blocking) { blkCount.Add(1) },
		}

		runOnce := func(wantBlocked int32) {
			err := core.run(
				t.Context(),
				func(ctx context.Context) error {
					synctest.Wait()
					ch1, err := core.channel(ctx, false)
					if err != nil {
						t.Fatalf("channel(1): %v", err)
					}
					_ = ch1.Close()
					c1 := <-conns

					// Verify OnBlocked fires cleanly without blocking monitor loop.
					c1.sendBlocked(amqp.Blocking{Active: true, Reason: "memory"})
					synctest.Wait()
					if blkCount.Load() != wantBlocked {
						t.Fatalf("OnBlocked count = %d, want %d", blkCount.Load(), wantBlocked)
					}

					// Drop connection -> automatic reconnect to c2.
					c1.drop(&amqp.Error{Code: 320, Reason: "forced"}, false)
					c2 := <-conns
					synctest.Wait()
					ch2, err := core.channel(ctx, false)
					if err != nil {
						t.Fatalf("channel(2): %v", err)
					}
					_ = ch2.Close()
					if c2.IsClosed() {
						t.Fatal("c2 should be open")
					}
					return nil
				},
				cfg,
			)
			if err != nil {
				t.Fatalf("core.run() = %v, want nil", err)
			}
		}

		// Run twice sequentially to verify clean reusability.
		runOnce(1)
		runOnce(2)

		if got := dialCount.Load(); got != 4 {
			t.Fatalf("dialCount = %d, want 4", got)
		}
		if got := errCount.Load(); got != 2 {
			t.Fatalf("errCount = %d, want 2", got)
		}
	})
}

func TestConnectionFatalExecutorCancelsCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var core connCore[*fakeConn, *fakeChannel]
		wantErr := errors.New("bad credentials")

		err := core.run(
			t.Context(),
			func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(_ context.Context) (*fakeConn, error) {
					return nil, wantErr
				},
			},
		)
		if !errors.Is(err, wantErr) {
			t.Fatalf("core.run() = %v, want %v", err, wantErr)
		}
	})
}

func TestConnectionChannelWaitAndFailFast(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var core connCore[*fakeConn, *fakeChannel]

		// Idle state returns ErrClosed for both wait and fail-fast.
		if _, err := core.channel(t.Context(), false); !errors.Is(err, ErrClosed) {
			t.Fatalf("channel(idle, wait) = %v, want ErrClosed", err)
		}
		if _, err := core.channel(t.Context(), true); !errors.Is(err, ErrClosed) {
			t.Fatalf("channel(idle, failFast) = %v, want ErrClosed", err)
		}

		allowDial := make(chan struct{})
		fc := newFakeConn()

		err := core.run(
			t.Context(),
			func(ctx context.Context) error {
				// Concurrent Run fails with errAlreadyRunning.
				if err := core.run(ctx, func(context.Context) error { return nil }, connConfig[*fakeConn, *fakeChannel]{}); !errors.Is(err, errAlreadyRunning) {
					t.Fatalf("concurrent run() = %v, want errAlreadyRunning", err)
				}

				// Before first dial completes, fail-fast returns ErrNotConnected.
				if _, err := core.channel(ctx, true); !errors.Is(err, ErrNotConnected) {
					t.Fatalf("channel(connecting, failFast) = %v, want ErrNotConnected", err)
				}

				// Wait mode respects ctx cancellation while connecting.
				canceledCtx, cancel := context.WithCancel(ctx)
				cancel()
				if _, err := core.channel(canceledCtx, false); !errors.Is(err, context.Canceled) {
					t.Fatalf("channel(canceled) = %v, want context.Canceled", err)
				}

				// Wait mode blocks until dial completes (zero TOCTOU).
				waitDone := make(chan *fakeChannel, 1)
				go func() {
					ch, err := core.channel(ctx, false)
					if err != nil {
						t.Errorf("channel(wait) = %v, want nil", err)
						waitDone <- nil
						return
					}
					waitDone <- ch
				}()
				synctest.Wait()

				close(allowDial)
				ch := <-waitDone
				if ch == nil || ch.IsClosed() {
					t.Fatal("expected open channel from waiting Channel()")
				}
				_ = ch.Close()

				// Fail-fast also succeeds once connected.
				chFF, err := core.channel(ctx, true)
				if err != nil || chFF == nil {
					t.Fatalf("channel(open, failFast) = (%v, %v), want open channel", chFF, err)
				}
				_ = chFF.Close()
				return nil
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(ctx context.Context) (*fakeConn, error) {
					select {
					case <-allowDial:
						return fc, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
			},
		)
		if err != nil {
			t.Fatalf("core.run() = %v, want nil", err)
		}
		if !fc.IsClosed() {
			t.Fatal("connection should be closed after Run returns")
		}
	})
}

func TestConnectionCloseErrorReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var core connCore[*fakeConn, *fakeChannel]
		closeErr := errors.New("socket close failed")
		var gotErr error

		fc := newFakeConn()
		fc.closeErr = closeErr

		err := core.run(
			t.Context(),
			func(ctx context.Context) error {
				synctest.Wait()
				ch, err := core.channel(ctx, false)
				if err != nil {
					return err
				}
				return ch.Close()
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(_ context.Context) (*fakeConn, error) { return fc, nil },
				onError: func(_ context.Context, err error) { gotErr = err },
			},
		)
		if err != nil {
			t.Fatalf("core.run() = %v, want nil", err)
		}
		if !errors.Is(gotErr, closeErr) {
			t.Fatalf("OnError = %v, want %v", gotErr, closeErr)
		}
	})
}

func TestConnectionPanicsOnNilConnector(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on nil Connector")
		}
	}()
	var c Connection
	_ = c.Run(t.Context(), func(context.Context) error { return nil })
}

func TestConnectionPublicIdleAndOpenError(t *testing.T) {
	var c Connection
	if _, err := c.Channel(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Channel(idle) = %v, want ErrClosed", err)
	}
	if _, err := c.FailFast().Channel(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatalf("FailFast().Channel(idle) = %v, want ErrClosed", err)
	}

	synctest.Test(t, func(t *testing.T) {
		var core connCore[*fakeConn, *fakeChannel]
		wantChErr := errors.New("channel open failed")
		fc := newFakeConn()
		fc.channelErr = wantChErr

		err := core.run(
			t.Context(),
			func(ctx context.Context) error {
				synctest.Wait()
				if _, err := core.channel(ctx, false); !errors.Is(err, wantChErr) {
					t.Fatalf("channel(openErr) = %v, want %v", err, wantChErr)
				}
				return nil
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(_ context.Context) (*fakeConn, error) { return fc, nil },
			},
		)
		if err != nil {
			t.Fatalf("core.run() = %v, want nil", err)
		}
	})
}

func TestConnectionEdgeCases(t *testing.T) {
	t.Run("ExecutorDoesNotConnect", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var core connCore[*fakeConn, *fakeChannel]
			err := core.run(
				t.Context(),
				func(ctx context.Context) error { <-ctx.Done(); return nil },
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) { return newFakeConn(), nil },
					exec:    flaky.ExecutorFunc(func(context.Context, flaky.Op) error { return nil }),
				},
			)
			if err != nil {
				t.Fatalf("core.run() = %v, want nil", err)
			}
		})
	})

	t.Run("PublishEpochAfterBeginClose", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var core connCore[*fakeConn, *fakeChannel]
			fc := newFakeConn()
			err := core.run(
				t.Context(),
				func(ctx context.Context) error { <-ctx.Done(); return nil },
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) {
						core.beginClose()
						return fc, nil
					},
				},
			)
			if err != nil {
				t.Fatalf("core.run() = %v, want nil", err)
			}
			if !fc.IsClosed() {
				t.Fatal("connection should be closed when publishEpoch returns nil")
			}
		})
	})

	t.Run("CanceledBeforeRunLoop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var core connCore[*fakeConn, *fakeChannel]
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			err := core.run(
				ctx,
				func(context.Context) error { return nil },
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) { return newFakeConn(), nil },
				},
			)
			if err != nil {
				t.Fatalf("core.run(canceled) = %v, want nil", err)
			}
		})
	})

	t.Run("NilCloseErrorAndBlockedChannelClose", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var core connCore[*fakeConn, *fakeChannel]
			conns := make(chan *fakeConn, 2)
			var gotErr error

			err := core.run(
				t.Context(),
				func(_ context.Context) error {
					c1 := <-conns
					synctest.Wait()
					c1.closeBlocked()
					synctest.Wait()
					// Graceful Close closes closeCh with nil error -> amqp.ErrClosed.
					_ = c1.Close()
					<-conns
					synctest.Wait()
					return nil
				},
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) {
						fc := newFakeConn()
						conns <- fc
						return fc, nil
					},
					exec:      flaky.Retry(flaky.Limit(2, flaky.Constant(0))),
					onError:   func(_ context.Context, err error) { gotErr = err },
					onBlocked: func(context.Context, amqp.Blocking) {},
				},
			)
			if err != nil {
				t.Fatalf("core.run() = %v, want nil", err)
			}
			if !errors.Is(gotErr, amqp.ErrClosed) {
				t.Fatalf("OnError = %v, want amqp.ErrClosed", gotErr)
			}
		})
	})

	t.Run("ChannelWithCanceledContext", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			canceledCtx, cancel := context.WithCancel(t.Context())
			cancel()

			var core connCore[*fakeConn, *fakeChannel]
			// When idle, ErrClosed takes precedence over canceled ctx.
			if _, err := core.channel(canceledCtx, false); !errors.Is(err, ErrClosed) {
				t.Fatalf("channel(idle, canceled) = %v, want ErrClosed", err)
			}
			if _, err := core.channel(canceledCtx, true); !errors.Is(err, ErrClosed) {
				t.Fatalf("channel(idle, failFast, canceled) = %v, want ErrClosed", err)
			}

			var fc *fakeConn
			err := core.run(
				t.Context(),
				func(_ context.Context) error {
					synctest.Wait()
					if _, err := core.channel(canceledCtx, false); !errors.Is(err, context.Canceled) {
						t.Fatalf("channel(active, canceled) = %v, want context.Canceled", err)
					}
					if _, err := core.channel(canceledCtx, true); !errors.Is(err, context.Canceled) {
						t.Fatalf("channel(active, failFast, canceled) = %v, want context.Canceled", err)
					}
					return nil
				},
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) {
						fc = newFakeConn()
						return fc, nil
					},
				},
			)
			if err != nil {
				t.Fatalf("core.run() = %v, want nil", err)
			}
			fc.mu.Lock()
			got := len(fc.channels)
			fc.mu.Unlock()
			if got != 0 {
				t.Fatalf("Channel() opened %d channels on canceled ctx, want 0", got)
			}
		})
	})
}

func TestConnectionCloseDeadline(t *testing.T) {
	t.Run("GracefulWithDeadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			wantDL, _ := ctx.Deadline()

			var (
				core connCore[*fakeConn, *fakeChannel]
				fc   *fakeConn
			)
			err := core.run(
				ctx,
				func(context.Context) error {
					synctest.Wait()
					return nil
				},
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) {
						fc = newFakeConn()
						return fc, nil
					},
				},
			)
			if err != nil {
				t.Fatalf("core.run() = %v, want nil", err)
			}
			fc.mu.Lock()
			gotCalls, gotDL := fc.closeDeadlineCalls, fc.closeDeadline
			fc.mu.Unlock()
			if gotCalls != 1 || !gotDL.Equal(wantDL) {
				t.Fatalf("CloseDeadline = (%d calls, %v), want (1, %v)", gotCalls, gotDL, wantDL)
			}
		})
	})

	t.Run("ForcedCancelUsesPastDeadlineAndSuppressesOnError", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			var (
				core   connCore[*fakeConn, *fakeChannel]
				fc     *fakeConn
				gotErr error
			)
			err := core.run(
				ctx,
				func(cbCtx context.Context) error {
					synctest.Wait()
					cancel()
					<-cbCtx.Done()
					return cbCtx.Err()
				},
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(context.Context) (*fakeConn, error) {
						fc = newFakeConn()
						fc.closeErr = os.ErrDeadlineExceeded
						return fc, nil
					},
					onError: func(_ context.Context, err error) {
						gotErr = err
					},
				},
			)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("core.run() = %v, want context.Canceled", err)
			}
			fc.mu.Lock()
			gotCalls, gotDL := fc.closeDeadlineCalls, fc.closeDeadline
			fc.mu.Unlock()
			if gotCalls != 1 || !gotDL.Equal(pastDeadline) {
				t.Fatalf("CloseDeadline = (%d calls, %v), want (1, %v)", gotCalls, gotDL, pastDeadline)
			}
			if gotErr != nil {
				t.Fatalf("OnError = %v on forced shutdown, want nil", gotErr)
			}
		})
	})
}
