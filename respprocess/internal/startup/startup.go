// Package startup bounds eager, non-context-aware client constructors to a
// startup [context.Context] via a wrapped dial callback.
package startup

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
)

// DialCtxFunc matches the DialCtxFn signature used by valkey-go and rueidis.
type DialCtxFunc = func(context.Context, string, *net.Dialer, *tls.Config) (net.Conn, error)

// DialFunc matches the deprecated DialFn signature used by valkey-go and rueidis.
type DialFunc = func(string, *net.Dialer, *tls.Config) (net.Conn, error)

// Dial wraps baseDialCtx and baseDial so that connections established before
// disarm is called use initCtx for TCP/TLS dialing and are closed if initCtx
// is canceled before the client constructor returns.
//
// Eager client constructors such as valkey.NewClient and rueidis.NewClient do
// not accept a [context.Context] and internally dial and perform their initial
// HELLO/AUTH/CLUSTER SLOTS handshake on [context.Background]. Without wrapping
// DialCtxFn during startup, canceling initCtx would block until Dialer.Timeout
// or ConnWriteTimeout expires.
//
// Callers must invoke disarm (typically via defer) as soon as the constructor
// returns. After disarm runs, the returned [DialCtxFunc] acts as a plain
// pass-through so subsequent reconnects use their own operation-scoped context
// and live connections are never closed by startup hooks.
func Dial(
	initCtx context.Context,
	baseDialCtx DialCtxFunc,
	baseDial DialFunc,
) (wrapped DialCtxFunc, disarm func()) {
	var (
		mu        sync.Mutex
		done      bool
		stopFuncs []func() bool
		wg        sync.WaitGroup
	)

	disarm = func() {
		mu.Lock()
		done = true
		stops := stopFuncs
		stopFuncs = nil
		mu.Unlock()

		for _, stop := range stops {
			if stop() {
				wg.Done()
			}
		}
		wg.Wait()
	}

	wrapped = func(
		dialCtx context.Context,
		dst string,
		d *net.Dialer,
		tlsCfg *tls.Config,
	) (net.Conn, error) {
		mu.Lock()
		inInit := !done
		mu.Unlock()

		// During NewClient, valkey-go and rueidis pass context.Background;
		// substitute initCtx so TCP connect and TLS handshake abort on
		// cancellation.
		if inInit {
			dialCtx = initCtx
		}

		var (
			conn net.Conn
			err  error
		)
		switch {
		case baseDialCtx != nil:
			conn, err = baseDialCtx(dialCtx, dst, d, tlsCfg)
		case baseDial != nil:
			conn, err = baseDial(dst, d, tlsCfg)
		case tlsCfg != nil:
			tlsDialer := tls.Dialer{NetDialer: d, Config: tlsCfg}
			conn, err = tlsDialer.DialContext(dialCtx, "tcp", dst)
		default:
			conn, err = d.DialContext(dialCtx, "tcp", dst)
		}
		if err != nil || !inInit {
			return conn, err
		}

		// Once TCP/TLS succeeds, the constructor proceeds to read
		// HELLO/AUTH/CLUSTER SLOTS on context.Background. Close conn if
		// initCtx is canceled before disarm so that blocked read unblocks
		// immediately.
		wg.Add(1)
		stop := context.AfterFunc(initCtx, func() {
			defer wg.Done()
			_ = conn.Close()
		})
		mu.Lock()
		if done {
			// The constructor returned while this dial was in flight; disarm
			// right away so the hook cannot close a live connection later.
			mu.Unlock()
			if stop() {
				wg.Done()
			} else {
				wg.Wait()
			}
			return conn, nil
		}
		stopFuncs = append(stopFuncs, stop)
		mu.Unlock()

		return conn, nil
	}

	return wrapped, disarm
}
