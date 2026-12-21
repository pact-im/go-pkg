// Package testsuite provides a shared contract test suite for respprocess
// client wrappers.
package testsuite

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"testing/synctest"

	"go.pact.im/x/netchan"
	"go.pact.im/x/process"

	"go.pact.im/x/respprocess/internal/server"
)

// Runner is the client wrapper contract exercised by [RunSuite].
type Runner[C comparable] interface {
	process.Runner
	Handle() C
}

// Options configures [RunSuite] for a specific respprocess client wrapper.
type Options[C comparable] struct {
	// New constructs a [Runner] that establishes connections via dial.
	New func(dial func(context.Context) (net.Conn, error)) Runner[C]

	// Ping executes PING against h and returns the response string.
	Ping func(ctx context.Context, h C) (string, error)

	// EagerStartup reports whether the client dials during startup and should
	// be exercised by startup cancellation tests.
	EagerStartup bool
}

// testSuite is the shared test suite for respprocess client wrappers.
type testSuite[C comparable] struct {
	opts Options[C]
}

// RunSuite runs the shared contract tests against a respprocess client wrapper.
func RunSuite[C comparable](t *testing.T, opts Options[C]) {
	t.Helper()
	ts := &testSuite[C]{opts: opts}
	t.Run("Lifecycle", ts.TestLifecycle)
	t.Run("Reuse", ts.TestReuse)
	if opts.EagerStartup {
		t.Run("CancelStartup", ts.TestCancelStartup)
	}
}

func (ts *testSuite[C]) TestLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var zero C
		ctx := t.Context()
		lis := netchan.NewListener()

		c := ts.opts.New(lis.Dial)
		if c.Handle() != zero {
			t.Fatal("expected zero Handle before Run")
		}

		err := process.Chain(server.New(lis), c).Run(ctx, func(runCtx context.Context) error {
			h := c.Handle()
			if h == zero {
				t.Fatal("expected non-zero Handle inside Run callback")
			}
			got, pingErr := ts.opts.Ping(runCtx, h)
			if pingErr != nil {
				return pingErr
			}
			if got != "PONG" {
				t.Errorf("PING = %q, want PONG", got)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}

		if c.Handle() != zero {
			t.Fatal("expected zero Handle after Run")
		}
	})
}

func (ts *testSuite[C]) TestReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var zero C
		ctx := t.Context()
		lis := netchan.NewListener()

		c := ts.opts.New(lis.Dial)
		err := server.New(lis).Run(ctx, func(srvCtx context.Context) error {
			for i := range 2 {
				runErr := c.Run(srvCtx, func(runCtx context.Context) error {
					got, pingErr := ts.opts.Ping(runCtx, c.Handle())
					if pingErr != nil {
						return pingErr
					}
					if got != "PONG" {
						t.Errorf("iter %d: PING = %q, want PONG", i, got)
					}
					return nil
				})
				if runErr != nil {
					t.Fatalf("iter %d: Run failed: %v", i, runErr)
				}
				if c.Handle() != zero {
					t.Fatalf("iter %d: expected zero Handle after Run", i)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("server Run failed: %v", err)
		}
	})
}

func (ts *testSuite[C]) TestCancelStartup(t *testing.T) {
	testCases := []struct {
		name    string
		dial    func(t *testing.T, cancel context.CancelFunc) func(context.Context) (net.Conn, error)
		wantErr error
	}{
		{
			name: "Canceled during dial",
			dial: func(_ *testing.T, cancel context.CancelFunc) func(context.Context) (net.Conn, error) {
				return func(dialCtx context.Context) (net.Conn, error) {
					cancel()
					<-dialCtx.Done()
					return nil, dialCtx.Err()
				}
			},
			wantErr: context.Canceled,
		},
		{
			name: "Canceled during hung handshake",
			dial: func(t *testing.T, cancel context.CancelFunc) func(context.Context) (net.Conn, error) {
				t.Helper()
				var wg sync.WaitGroup
				t.Cleanup(wg.Wait)
				return func(_ context.Context) (net.Conn, error) {
					clientConn, serverConn := net.Pipe()
					t.Cleanup(func() { _ = serverConn.Close() })
					// Wait for initial handshake bytes (HELLO) before canceling
					// so startup must unblock a hung read via startup.Dial.
					wg.Go(func() {
						var buf [1]byte
						_, _ = serverConn.Read(buf[:])
						cancel()
					})
					return clientConn, nil
				}
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var zero C
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)

				c := ts.opts.New(tc.dial(t, cancel))
				err := c.Run(ctx, func(_ context.Context) error {
					t.Fatal("callback must not be called when startup fails")
					return nil
				})
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
					t.Fatalf("Run error = %v, want %v", err, tc.wantErr)
				}
				if c.Handle() != zero {
					t.Fatal("expected zero Handle after failed Run")
				}
			})
		})
	}
}
