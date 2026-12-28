package amqpprocess

import (
	"context"
	"errors"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
	"go.pact.im/x/process"
)

// pastDeadline is a non-zero timestamp in the past passed to
// [*amqp.Connection.CloseDeadline] on forced shutdown so net.Conn.SetDeadline
// aborts the socket immediately (a zero time.Time clears the deadline).
var pastDeadline = time.Unix(1, 0)

func closeConn[C rawConn[Ch], Ch rawChannel](ctx context.Context, conn C) error {
	if ctx.Err() != nil {
		return conn.CloseDeadline(pastDeadline)
	}
	if d, ok := ctx.Deadline(); ok {
		return conn.CloseDeadline(d)
	}
	return conn.Close()
}

type connPhase uint8

const (
	connIdle connPhase = iota
	connRunning
	connClosing
)

// connConfig holds the callbacks and retry policy for a single connCore.run
// invocation.
type connConfig[C rawConn[Ch], Ch rawChannel] struct {
	connect   func(context.Context) (C, error)
	exec      flaky.Executor
	onError   func(context.Context, error)
	onBlocked func(context.Context, amqp.Blocking)
}

// connEpoch represents a single established connection generation.
type connEpoch[C rawConn[Ch], Ch rawChannel] struct {
	gen  uint64
	conn C
	done chan struct{}
}

// connCore implements the connection lifecycle and epoch broadcast state
// machine over generic rawConn/rawChannel interfaces so the core logic can be
// verified deterministically without a live AMQP broker.
type connCore[C rawConn[Ch], Ch rawChannel] struct {
	mu      sync.Mutex
	phase   connPhase
	epoch   *connEpoch[C, Ch]
	nextGen uint64
	changed chan struct{}
}

func (c *connCore[C, Ch]) broadcastLocked() {
	if c.changed != nil {
		close(c.changed)
	}
	if c.phase == connRunning {
		c.changed = make(chan struct{})
	} else {
		c.changed = nil
	}
}

func (c *connCore[C, Ch]) beginClose() {
	c.mu.Lock()
	if c.phase == connRunning {
		c.phase = connClosing
		c.broadcastLocked()
	}
	c.mu.Unlock()
}

func (c *connCore[C, Ch]) clearEpoch(ep *connEpoch[C, Ch]) {
	c.mu.Lock()
	if c.epoch == ep {
		c.epoch = nil
		close(ep.done)
		c.broadcastLocked()
	}
	c.mu.Unlock()
}

func (c *connCore[C, Ch]) run(
	ctx context.Context,
	callback process.Callback,
	cfg connConfig[C, Ch],
) error {
	if cfg.exec == nil {
		cfg.exec = flaky.Once()
	}

	c.mu.Lock()
	if c.phase != connIdle {
		c.mu.Unlock()
		return errAlreadyRunning
	}
	c.phase = connRunning
	c.changed = make(chan struct{})
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.phase = connIdle
		c.epoch = nil
		c.changed = nil
		c.mu.Unlock()
	}()

	loopCtx, cancelLoop := context.WithCancel(ctx)
	defer cancelLoop()

	cbCtx, cancelCB := context.WithCancel(ctx)
	defer cancelCB()

	var (
		wg     sync.WaitGroup
		mgrErr error
	)
	wg.Go(func() {
		defer cancelCB()
		if err := c.runLoop(ctx, loopCtx, cfg); err != nil {
			mgrErr = err
			c.beginClose()
		}
	})

	cbErr := callback(cbCtx)

	c.beginClose()
	cancelLoop()
	wg.Wait()

	return pickRunError(ctx, cbErr, mgrErr)
}

func (c *connCore[C, Ch]) runLoop(runCtx, loopCtx context.Context, cfg connConfig[C, Ch]) error {
	for loopCtx.Err() == nil {
		conn, connected, err := c.dialEpoch(loopCtx, cfg)
		if err != nil {
			return nonCanceledErr(loopCtx, err)
		}
		if !connected {
			return nil
		}

		closeCh := conn.NotifyClose(make(chan *amqp.Error, 1))
		var blockedCh chan amqp.Blocking
		if cfg.onBlocked != nil {
			blockedCh = conn.NotifyBlocked(make(chan amqp.Blocking, 1))
		}

		ep := c.publishEpoch(conn)
		if ep == nil {
			_ = closeConn(runCtx, conn)
			return nil
		}

		if !c.monitorEpoch(runCtx, loopCtx, ep, closeCh, blockedCh, cfg) {
			return nil
		}
	}
	return nil
}

func (c *connCore[C, Ch]) dialEpoch(ctx context.Context, cfg connConfig[C, Ch]) (C, bool, error) {
	var (
		conn      C
		connected bool
	)
	err := cfg.exec.Execute(ctx, func(attemptCtx context.Context) error {
		nc, err := cfg.connect(attemptCtx)
		if err != nil {
			return err
		}
		conn = nc
		connected = true
		return nil
	})
	return conn, connected, err
}

func (c *connCore[C, Ch]) publishEpoch(conn C) *connEpoch[C, Ch] {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.phase != connRunning {
		return nil
	}
	c.nextGen++
	ep := &connEpoch[C, Ch]{
		gen:  c.nextGen,
		conn: conn,
		done: make(chan struct{}),
	}
	c.epoch = ep
	c.broadcastLocked()
	return ep
}

// monitorEpoch watches ep until it closes or loopCtx is canceled. It returns
// true when runLoop should attempt to reconnect, and false on shutdown.
func (c *connCore[C, Ch]) monitorEpoch(
	runCtx, loopCtx context.Context,
	ep *connEpoch[C, Ch],
	closeCh <-chan *amqp.Error,
	blockedCh <-chan amqp.Blocking,
	cfg connConfig[C, Ch],
) bool {
	for {
		select {
		case e := <-closeCh:
			c.clearEpoch(ep)
			if cfg.onError != nil {
				if e == nil {
					e = amqp.ErrClosed
				}
				cfg.onError(loopCtx, e)
			}
			return loopCtx.Err() == nil
		case b, ok := <-blockedCh:
			if !ok {
				blockedCh = nil
				continue
			}
			cfg.onBlocked(loopCtx, b)
		case <-loopCtx.Done():
			c.clearEpoch(ep)
			if err := closeConn(runCtx, ep.conn); nonCanceledErr(runCtx, err) != nil &&
				!errors.Is(err, amqp.ErrClosed) && cfg.onError != nil {
				cfg.onError(runCtx, err)
			}
			return false
		}
	}
}

// waitEpoch blocks until the connection has an open epoch with gen > afterGen,
// the connection closes (ErrClosed), or ctx is canceled.
func (c *connCore[C, Ch]) waitEpoch(ctx context.Context, afterGen uint64) (*connEpoch[C, Ch], error) {
	return c.acquireEpoch(ctx, afterGen, false)
}

func (c *connCore[C, Ch]) acquireEpoch(
	ctx context.Context,
	afterGen uint64,
	failFast bool,
) (*connEpoch[C, Ch], error) {
	for {
		c.mu.Lock()
		if c.phase != connRunning {
			c.mu.Unlock()
			return nil, ErrClosed
		}
		if err := ctx.Err(); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		if ep := c.epoch; ep != nil && ep.gen > afterGen && !ep.conn.IsClosed() {
			c.mu.Unlock()
			return ep, nil
		}
		if failFast {
			c.mu.Unlock()
			return nil, ErrNotConnected
		}
		ch := c.changed
		c.mu.Unlock()

		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (c *connCore[C, Ch]) channel(ctx context.Context, failFast bool) (Ch, error) {
	var zero Ch
	ep, err := c.acquireEpoch(ctx, 0, failFast)
	if err != nil {
		return zero, err
	}
	return ep.conn.Channel()
}

// Connection manages a long-lived AMQP connection with automatic reconnection.
// It implements [process.Runner] and may be run again after [Connection.Run]
// returns.
//
// Fields must not be modified while [Connection.Run] is active.
type Connection struct {
	// Connector establishes each underlying [*amqp.Connection]. It must be
	// non-nil when [Connection.Run] is called.
	Connector Connector

	// Executor controls retry and backoff behavior for establishing and
	// re-establishing connections. If nil, [flaky.Once] is used.
	Executor flaky.Executor

	// OnError is called outside internal locks when a connection closes
	// unexpectedly or when graceful shutdown close returns an error.
	OnError func(ctx context.Context, err error)

	// OnBlocked is called outside internal locks when the broker sends a
	// connection.blocked or connection.unblocked notification. It should return
	// promptly so the connection reader is not stalled.
	OnBlocked func(ctx context.Context, b amqp.Blocking)

	core connCore[*amqp.Connection, *amqp.Channel]
}

// Run implements [process.Runner]. It starts the background connection loop
// and invokes callback immediately without blocking on the initial dial.
func (c *Connection) Run(ctx context.Context, callback process.Callback) error {
	if c.Connector == nil {
		panic("amqpprocess: nil Connection.Connector")
	}
	return c.core.run(ctx, callback, connConfig[*amqp.Connection, *amqp.Channel]{
		connect:   c.Connector.Connect,
		exec:      c.Executor,
		onError:   c.OnError,
		onBlocked: c.OnBlocked,
	})
}

// Channel waits until a live connection epoch is available (or ctx is canceled)
// and opens an ephemeral [*amqp.Channel]. The caller is responsible for closing
// the returned channel. It returns [ErrClosed] if Connection is not running or
// shuts down while waiting.
func (c *Connection) Channel(ctx context.Context) (*amqp.Channel, error) {
	return ConnHandle{conn: c}.Channel(ctx)
}

// FailFast returns a zero-allocation [ConnHandle] whose [ConnHandle.Channel]
// returns [ErrNotConnected] immediately when no live connection is established.
func (c *Connection) FailFast() ConnHandle {
	return ConnHandle{conn: c, failFast: true}
}

// ConnHandle is a lightweight view over [Connection] with a specific acquire
// policy, obtained via [Connection.FailFast].
type ConnHandle struct {
	conn     *Connection
	failFast bool
}

// Channel opens an ephemeral [*amqp.Channel] on the connection according to
// the handle's acquire policy. The caller is responsible for closing the
// returned channel.
func (h ConnHandle) Channel(ctx context.Context) (*amqp.Channel, error) {
	return h.conn.core.channel(ctx, h.failFast)
}
