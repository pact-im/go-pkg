package startup

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
)

func TestDialSubstitutesInitContextAndDisarms(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		initCtx, cancelInit := context.WithCancel(t.Context())
		defer cancelInit()

		var (
			seenCtx context.Context
			peers   []net.Conn
		)
		base := func(ctx context.Context, _ string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
			seenCtx = ctx
			c1, c2 := net.Pipe()
			peers = append(peers, c2)
			t.Cleanup(func() {
				_ = c1.Close()
				_ = c2.Close()
			})
			return c1, nil
		}

		wrapped, disarm := Dial(initCtx, base, nil)

		conn1, err := wrapped(context.Background(), "addr", &net.Dialer{}, nil)
		if err != nil {
			t.Fatalf("startup dial failed: %v", err)
		}
		if seenCtx != initCtx {
			t.Fatal("expected initCtx during startup dial")
		}

		disarm()
		cancelInit()
		synctest.Wait()

		// conn1 must remain open after disarm even though initCtx was canceled.
		assertPipeOpen(t, conn1, peers[0])

		// Subsequent reconnects must pass through their own context, not initCtx.
		type ctxKey struct{}
		opCtx := context.WithValue(t.Context(), ctxKey{}, "op")
		conn2, err := wrapped(opCtx, "addr", &net.Dialer{}, nil)
		if err != nil {
			t.Fatalf("post-disarm dial failed: %v", err)
		}
		if seenCtx != opCtx {
			t.Fatal("expected caller context after disarm")
		}
		assertPipeOpen(t, conn2, peers[1])
	})
}

func TestDialClosesConnOnInitCancelBeforeDisarm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		initCtx, cancelInit := context.WithCancel(t.Context())
		defer cancelInit()

		base := func(_ context.Context, _ string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
			c1, c2 := net.Pipe()
			t.Cleanup(func() {
				_ = c1.Close()
				_ = c2.Close()
			})
			return c1, nil
		}

		wrapped, disarm := Dial(initCtx, base, nil)
		defer disarm()

		conn, err := wrapped(context.Background(), "addr", &net.Dialer{}, nil)
		if err != nil {
			t.Fatalf("startup dial failed: %v", err)
		}

		readErrCh := make(chan error, 1)
		go func() {
			var buf [1]byte
			_, rErr := conn.Read(buf[:])
			readErrCh <- rErr
		}()
		synctest.Wait()

		cancelInit()
		synctest.Wait()

		if err := <-readErrCh; !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("Read error after initCtx cancel = %v, want io.ErrClosedPipe", err)
		}
	})
}

func TestDialDisarmWhileInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		initCtx, cancelInit := context.WithCancel(t.Context())
		defer cancelInit()

		inDial := make(chan struct{})
		release := make(chan struct{})
		var peer net.Conn

		base := func(_ context.Context, _ string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
			close(inDial)
			<-release
			c1, c2 := net.Pipe()
			peer = c2
			t.Cleanup(func() {
				_ = c1.Close()
				_ = c2.Close()
			})
			return c1, nil
		}

		wrapped, disarm := Dial(initCtx, base, nil)

		type dialResult struct {
			conn net.Conn
			err  error
		}
		resCh := make(chan dialResult, 1)
		go func() {
			c, err := wrapped(context.Background(), "addr", &net.Dialer{}, nil)
			resCh <- dialResult{conn: c, err: err}
		}()

		<-inDial
		disarm()
		close(release)

		res := <-resCh
		if res.err != nil {
			t.Fatalf("in-flight dial failed: %v", res.err)
		}

		cancelInit()
		synctest.Wait()

		assertPipeOpen(t, res.conn, peer)
	})
}

func TestDialFallbackAndErrors(t *testing.T) {
	t.Run("Uses deprecated DialFn when DialCtxFn is nil", func(t *testing.T) {
		var called bool
		baseDial := func(dst string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
			called = true
			if dst != "example:6379" {
				t.Errorf("dst = %q, want example:6379", dst)
			}
			c1, c2 := net.Pipe()
			t.Cleanup(func() {
				_ = c1.Close()
				_ = c2.Close()
			})
			return c1, nil
		}

		wrapped, disarm := Dial(t.Context(), nil, baseDial)
		defer disarm()

		conn, err := wrapped(context.Background(), "example:6379", &net.Dialer{}, nil)
		if err != nil {
			t.Fatalf("dial failed: %v", err)
		}
		if !called || conn == nil {
			t.Fatal("expected baseDial to be called and return non-nil conn")
		}
	})

	t.Run("Propagates base dial error", func(t *testing.T) {
		wantErr := errors.New("dial boom")
		base := func(_ context.Context, _ string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
			return nil, wantErr
		}

		wrapped, disarm := Dial(t.Context(), base, nil)
		defer disarm()

		if _, err := wrapped(context.Background(), "addr", &net.Dialer{}, nil); !errors.Is(err, wantErr) {
			t.Fatalf("error = %v, want %v", err, wantErr)
		}
	})
}

func assertPipeOpen(t *testing.T, a, b net.Conn) {
	t.Helper()
	errCh := make(chan error, 1)
	go func() {
		_, err := a.Write([]byte("x"))
		errCh <- err
	}()
	var buf [1]byte
	if _, err := io.ReadFull(b, buf[:]); err != nil {
		t.Fatalf("expected pipe to remain open, read failed: %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("expected pipe to remain open, write failed: %v", err)
	}
}
