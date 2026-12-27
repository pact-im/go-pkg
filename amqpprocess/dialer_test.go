package amqpprocess

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

type errDeadlineConn struct {
	net.Conn
	deadlineErr error
	closed      atomic.Bool
}

func (c *errDeadlineConn) SetDeadline(time.Time) error {
	return c.deadlineErr
}

func (c *errDeadlineConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

func TestDialerContextCancelAbortsHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clientConn, serverConn := net.Pipe()
		defer func() { _ = serverConn.Close() }()

		dialed := make(chan struct{})
		d := &Dialer{
			Address: "amqp://guest:guest@[::1]:5672/",
			Timeout: -1,
			Dial: func(_ context.Context, _, _ string) (net.Conn, error) {
				close(dialed)
				return clientConn, nil
			},
		}

		ctx, cancel := context.WithCancel(t.Context())
		errCh := make(chan error, 1)
		go func() {
			_, err := d.Connect(ctx)
			errCh <- err
		}()

		<-dialed
		synctest.Wait()
		cancel()

		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("Dialer.Connect() = %v, want context.Canceled", err)
		}
	})
}

func TestDialerSetDeadlineErrorClosesConn(t *testing.T) {
	clientConn, serverConn := net.Pipe()
	defer func() { _ = serverConn.Close() }()

	wantErr := errors.New("deadline unsupported")
	wrapped := &errDeadlineConn{Conn: clientConn, deadlineErr: wantErr}

	d := &Dialer{
		Address: "amqp://guest:guest@[::1]:5672/",
		Now:     func() time.Time { return time.Unix(1000, 0) },
		Dial: func(_ context.Context, _, _ string) (net.Conn, error) {
			return wrapped, nil
		},
	}

	if _, err := d.Connect(t.Context()); !errors.Is(err, wantErr) {
		t.Fatalf("Dialer.Connect() = %v, want %v", err, wantErr)
	}
	if !wrapped.closed.Load() {
		t.Fatal("conn was not closed after SetDeadline error")
	}
}

func TestDialerErrorsAndConnectorFunc(t *testing.T) {
	wantErr := errors.New("dial refused")
	d := &Dialer{
		Address: "amqp://guest:guest@[::1]:5672/",
		Dial: func(_ context.Context, _, _ string) (net.Conn, error) {
			return nil, wantErr
		},
	}
	if _, err := d.Connect(t.Context()); !errors.Is(err, wantErr) {
		t.Fatalf("Dialer.Connect() = %v, want %v", err, wantErr)
	}

	fnErr := errors.New("custom connector error")
	var c Connector = ConnectorFunc(func(_ context.Context) (*amqp.Connection, error) {
		return nil, fnErr
	})
	if _, err := c.Connect(t.Context()); !errors.Is(err, fnErr) {
		t.Fatalf("ConnectorFunc.Connect() = %v, want %v", err, fnErr)
	}

	// Default net.Dialer path with already-canceled ctx returns context.Canceled
	// without opening any network socket.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	defaultDialer := &Dialer{Address: "amqp://guest:guest@[::1]:5672/"}
	if _, err := defaultDialer.Connect(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Dialer.Connect(default dial, canceled) = %v, want context.Canceled", err)
	}
}
