package amqpprocess

import (
	"context"
	"net"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const defaultDialTimeout = 30 * time.Second

// Connector establishes an AMQP connection.
type Connector interface {
	Connect(ctx context.Context) (*amqp.Connection, error)
}

// ConnectorFunc adapts an ordinary function to [Connector].
type ConnectorFunc func(ctx context.Context) (*amqp.Connection, error)

// Connect calls f(ctx).
func (f ConnectorFunc) Connect(ctx context.Context) (*amqp.Connection, error) {
	return f(ctx)
}

// Dialer is a [Connector] that establishes AMQP connections using
// [amqp.DialConfig] with context cancellation and handshake deadline support.
type Dialer struct {
	// Address is the AMQP URI to connect to.
	Address string

	// Config is the base AMQP client configuration. Config.Dial is ignored;
	// set Dialer.Dial instead. Config.Recovery should be left nil when used
	// with [Connection].
	Config amqp.Config

	// Dial establishes the underlying network connection. If nil, the zero
	// value of [net.Dialer] is used via DialContext.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)

	// Timeout bounds the TLS and AMQP handshake before heartbeats start.
	// Zero defaults to 30 seconds; negative values disable the deadline.
	Timeout time.Duration

	// Now returns the current time for computing the handshake deadline.
	// If nil, [time.Now] is used.
	Now func() time.Time
}

// Connect implements [Connector].
func (d *Dialer) Connect(ctx context.Context) (*amqp.Connection, error) {
	cfg := d.Config
	if cfg.TLSClientConfig != nil {
		// Clone so amqp.DialConfig does not mutate the caller's ServerName in place.
		cfg.TLSClientConfig = cfg.TLSClientConfig.Clone()
	}

	var disarm func() bool
	cfg.Dial, disarm = d.dialWithCancel(ctx)

	amqpConn, err := amqp.DialConfig(d.Address, cfg)
	if !disarm() {
		if amqpConn != nil {
			_ = amqpConn.Close()
		}
		return nil, ctx.Err()
	}
	return amqpConn, err
}

// dialWithCancel returns an amqp.Config.Dial callback that dials with ctx,
// applies the handshake deadline, and aborts an in-flight TLS/AMQP handshake if
// ctx is canceled after TCP connect succeeds.
//
// amqp.DialConfig invokes dial synchronously at most once on the caller's
// goroutine before returning, so stop needs no mutex. disarm cancels the abort
// hook and reports whether the connection was not aborted; if it returns false,
// it has already waited for the abort hook to finish closing the net.Conn.
func (d *Dialer) dialWithCancel(ctx context.Context) (
	dial func(network, address string) (net.Conn, error),
	disarm func() bool,
) {
	var (
		stop func() bool
		wg   sync.WaitGroup
	)
	dial = func(network, address string) (net.Conn, error) {
		conn, err := d.dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if t := d.timeout(); t > 0 {
			// Heartbeats have not started yet; bound TLS and AMQP handshakes
			// so a stalled broker cannot hang DialConfig when ctx has no
			// deadline. amqp091-go clears the deadline in openComplete.
			if err := conn.SetDeadline(d.now().Add(t)); err != nil {
				_ = conn.Close()
				return nil, err
			}
		}
		wg.Add(1)
		stop = context.AfterFunc(ctx, func() {
			defer wg.Done()
			_ = conn.Close()
		})
		return conn, nil
	}
	disarm = func() bool {
		if stop == nil || stop() {
			return true
		}
		wg.Wait()
		return false
	}
	return dial, disarm
}

func (d *Dialer) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if d.Dial != nil {
		return d.Dial(ctx, network, address)
	}
	var dd net.Dialer
	return dd.DialContext(ctx, network, address)
}

func (d *Dialer) timeout() time.Duration {
	if d.Timeout != 0 {
		return d.Timeout
	}
	return defaultDialTimeout
}

func (d *Dialer) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}
