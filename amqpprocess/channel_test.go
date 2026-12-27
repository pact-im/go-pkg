package amqpprocess

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
)

func TestChannelAcquireGracefulDrainAndOnReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			conn connCore[*fakeConn, *fakeChannel]
			ch   channelHandle[*fakeConn, *fakeChannel]
		)

		// Idle Channel returns ErrClosed for both wait and fail-fast.
		if _, err := ch.acquire(t.Context(), false); !errors.Is(err, ErrClosed) {
			t.Fatalf("acquire(idle, wait) = %v, want ErrClosed", err)
		}
		if _, err := ch.acquire(t.Context(), true); !errors.Is(err, ErrClosed) {
			t.Fatalf("acquire(idle, failFast) = %v, want ErrClosed", err)
		}

		fc := newFakeConn()
		releaseConn := make(chan struct{})
		connDone := make(chan error, 1)
		go func() {
			connDone <- conn.run(
				t.Context(),
				func(_ context.Context) error { <-releaseConn; return nil },
				connConfig[*fakeConn, *fakeChannel]{
					connect: func(_ context.Context) (*fakeConn, error) { return fc, nil },
				},
			)
		}()
		synctest.Wait()

		var returnCount atomic.Int32
		releaseCh := make(chan struct{})
		chDone := make(chan error, 1)

		go func() {
			chDone <- ch.run(
				t.Context(),
				func(_ context.Context) error { <-releaseCh; return nil },
				channelHandleConfig[*fakeConn, *fakeChannel]{
					conn: &conn,
					onReturn: func(_ context.Context, _ amqp.Return) {
						returnCount.Add(1)
					},
				},
			)
		}()
		synctest.Wait()

		// Acquire a lease (waits for active channel with zero TOCTOU).
		a, err := ch.acquire(t.Context(), false)
		if err != nil {
			t.Fatalf("acquire(wait) = %v, want nil", err)
		}
		openedCh := a.ch

		// Trigger OnReturn while active.
		openedCh.sendReturn(amqp.Return{ReplyCode: 312, ReplyText: "NO_ROUTE"})
		synctest.Wait()
		if got := returnCount.Load(); got != 1 {
			t.Fatalf("returnCount(active) = %d, want 1", got)
		}

		// Trigger graceful shutdown while lease is active.
		close(releaseCh)
		synctest.Wait()

		// Both wait and fail-fast Acquire must return ErrClosed immediately
		// once shutdown begins, and channel stays open until lease releases.
		if _, err := ch.acquire(t.Context(), false); !errors.Is(err, ErrClosed) {
			t.Fatalf("acquire(closing, wait) = %v, want ErrClosed", err)
		}
		if _, err := ch.acquire(t.Context(), true); !errors.Is(err, ErrClosed) {
			t.Fatalf("acquire(closing, failFast) = %v, want ErrClosed", err)
		}
		if openedCh.IsClosed() {
			t.Fatal("channel closed before lease was released")
		}

		// OnReturn still drains while in-flight leases are finishing.
		openedCh.sendReturn(amqp.Return{ReplyCode: 312, ReplyText: "NO_ROUTE"})
		synctest.Wait()
		if got := returnCount.Load(); got != 2 {
			t.Fatalf("returnCount(draining) = %d, want 2", got)
		}

		// Release lease -> drain finishes, channel closes, OnReturn goroutine exits.
		a.rundown.Release()
		if err := <-chDone; err != nil {
			t.Fatalf("ch.run() = %v, want nil", err)
		}
		if !openedCh.IsClosed() {
			t.Fatal("channel should be closed after graceful shutdown")
		}

		close(releaseConn)
		if err := <-connDone; err != nil {
			t.Fatalf("conn.run() = %v, want nil", err)
		}
	})
}

func TestChannelWaitAcquireDuringSetupAndDropReuseLiveConn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			conn connCore[*fakeConn, *fakeChannel]
			ch   channelHandle[*fakeConn, *fakeChannel]
		)

		var (
			dialCount  atomic.Int32
			setupCount atomic.Int32
			errCount   atomic.Int32
		)
		fc := newFakeConn()
		allowSetup := make(chan struct{})

		err := conn.run(
			t.Context(),
			func(ctx context.Context) error {
				synctest.Wait()
				return ch.run(
					ctx,
					func(ctx context.Context) error {
						synctest.Wait()

						// While Setup is blocked, fail-fast returns ErrNotConnected.
						if _, err := ch.acquire(ctx, true); !errors.Is(err, ErrNotConnected) {
							t.Fatalf("acquire(setup, failFast) = %v, want ErrNotConnected", err)
						}

						// Canceled ctx returns context.Canceled immediately.
						cctx, cancel := context.WithCancel(ctx)
						cancel()
						if _, err := ch.acquire(cctx, false); !errors.Is(err, context.Canceled) {
							t.Fatalf("acquire(canceled) = %v, want context.Canceled", err)
						}

						// Wait acquire blocks until Setup succeeds on attempt 2.
						gotCh1 := make(chan *activeChannel[*fakeChannel], 1)
						go func() {
							a, err := ch.acquire(ctx, false)
							if err != nil {
								t.Errorf("acquire(wait 1) = %v", err)
								gotCh1 <- nil
								return
							}
							gotCh1 <- a
						}()
						synctest.Wait()

						close(allowSetup)
						a1 := <-gotCh1
						if a1 == nil {
							t.Fatal("expected active channel")
						}
						ch1 := a1.ch
						a1.rundown.Release()

						if got := setupCount.Load(); got != 2 {
							t.Fatalf("setupCount = %d, want 2", got)
						}

						// Channel-only exception: conn stays alive, channel reopens on same conn.
						ch1.drop(&amqp.Error{Code: 404, Reason: "not found"})
						synctest.Wait()

						a2, err := ch.acquire(ctx, false)
						if err != nil {
							t.Fatalf("acquire(2): %v", err)
						}
						ch2 := a2.ch
						a2.rundown.Release()
						if ch2 == ch1 {
							t.Fatal("expected fresh channel after channel drop")
						}
						return nil
					},
					channelHandleConfig[*fakeConn, *fakeChannel]{
						conn: &conn,
						exec: flaky.Retry(flaky.Limit(4, flaky.Constant(0))),
						setup: func(_ context.Context, _ *fakeChannel) error {
							if setupCount.Add(1) == 1 {
								<-allowSetup
								return errors.New("transient setup error")
							}
							return nil
						},
						onError: func(_ context.Context, _ error) { errCount.Add(1) },
					},
				)
			},
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(_ context.Context) (*fakeConn, error) {
					dialCount.Add(1)
					return fc, nil
				},
			},
		)
		if err != nil {
			t.Fatalf("conn.run() = %v, want nil", err)
		}
		if dialCount.Load() != 1 {
			t.Fatalf("dialCount = %d, want 1 (connection must be reused)", dialCount.Load())
		}
		if errCount.Load() != 1 {
			t.Fatalf("errCount = %d, want 1", errCount.Load())
		}
	})
}

func TestChannelPanicsOnNilConnection(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on nil Connection")
		}
	}()
	var c Channel
	_ = c.Run(t.Context(), func(context.Context) error { return nil })
}

func TestChannelPublicIdleLeaseAndDrainTimeout(t *testing.T) {
	var c Channel
	if _, err := c.Acquire(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatalf("Acquire(idle) = %v, want ErrClosed", err)
	}
	if _, err := c.FailFast().Acquire(t.Context()); !errors.Is(err, ErrClosed) {
		t.Fatalf("FailFast().Acquire(idle) = %v, want ErrClosed", err)
	}

	// Lease.Release is idempotent and Lease.Channel exposes the underlying pointer.
	raw := &activeChannel[*amqp.Channel]{}
	_ = raw.rundown.Acquire()
	raw.rundown.Close()
	l := &Lease{a: raw}
	if l.Channel() != nil {
		t.Fatal("Lease.Channel() != nil")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := raw.rundown.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait(canceled) = %v, want context.Canceled", err)
	}
	l.Release()
	l.Release() // idempotent second release must not underflow
	if err := raw.rundown.Wait(t.Context()); err != nil {
		t.Fatalf("Wait(released) = %v, want nil", err)
	}
}

func TestChannelAlreadyRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			conn connCore[*fakeConn, *fakeChannel]
			ch   channelHandle[*fakeConn, *fakeChannel]
		)
		err := conn.run(
			t.Context(),
			func(ctx context.Context) error {
				synctest.Wait()
				return ch.run(
					ctx,
					func(ctx context.Context) error {
						if err := ch.run(ctx, func(context.Context) error { return nil }, channelHandleConfig[*fakeConn, *fakeChannel]{conn: &conn}); !errors.Is(err, errAlreadyRunning) {
							t.Fatalf("concurrent channelHandle.run() = %v, want errAlreadyRunning", err)
						}
						return nil
					},
					channelHandleConfig[*fakeConn, *fakeChannel]{conn: &conn},
				)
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

func TestChannelAcquireCanceledContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()

		var (
			conn connCore[*fakeConn, *fakeChannel]
			ch   channelHandle[*fakeConn, *fakeChannel]
		)
		// When closed/idle, ErrClosed takes precedence over canceled ctx.
		if _, err := ch.acquire(canceledCtx, false); !errors.Is(err, ErrClosed) {
			t.Fatalf("acquire(idle, canceled) = %v, want ErrClosed", err)
		}
		if _, err := ch.acquire(canceledCtx, true); !errors.Is(err, ErrClosed) {
			t.Fatalf("acquire(idle, failFast, canceled) = %v, want ErrClosed", err)
		}

		err := conn.run(
			t.Context(),
			func(ctx context.Context) error {
				synctest.Wait()
				return ch.run(
					ctx,
					func(_ context.Context) error {
						synctest.Wait()
						// When active, already-canceled ctx fails immediately without taking a lease.
						if _, err := ch.acquire(canceledCtx, false); !errors.Is(err, context.Canceled) {
							t.Fatalf("acquire(active, canceled) = %v, want context.Canceled", err)
						}
						if _, err := ch.acquire(canceledCtx, true); !errors.Is(err, context.Canceled) {
							t.Fatalf("acquire(active, failFast, canceled) = %v, want context.Canceled", err)
						}
						return nil
					},
					channelHandleConfig[*fakeConn, *fakeChannel]{conn: &conn},
				)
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
