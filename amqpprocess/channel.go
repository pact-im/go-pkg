package amqpprocess

import (
	"cmp"
	"context"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
	"go.pact.im/x/process"
)

// channelHandleConfig holds the callbacks and retry policy for a single
// channelHandle.run invocation.
type channelHandleConfig[C rawConn[Ch], Ch rawChannel] struct {
	conn     *connCore[C, Ch]
	exec     flaky.Executor
	setup    func(context.Context, Ch) error
	onError  func(context.Context, error)
	onReturn func(context.Context, amqp.Return)
}

// channelHandle builds a zero-TOCTOU draining-lease Acquire layer on top of
// channelCore.
type channelHandle[C rawConn[Ch], Ch rawChannel] struct {
	core channelCore[C, Ch]

	mu      sync.RWMutex
	running bool
	closing bool
	active  *activeChannel[Ch]
	changed chan struct{}
}

func (h *channelHandle[C, Ch]) broadcastLocked() {
	if h.changed != nil {
		close(h.changed)
	}
	if h.running && !h.closing {
		h.changed = make(chan struct{})
	} else {
		h.changed = nil
	}
}

func (h *channelHandle[C, Ch]) run(
	ctx context.Context,
	callback process.Callback,
	cfg channelHandleConfig[C, Ch],
) error {
	h.mu.Lock()
	if h.running {
		h.mu.Unlock()
		return errAlreadyRunning
	}
	h.running = true
	h.closing = false
	h.changed = make(chan struct{})
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		h.running = false
		h.closing = false
		h.active = nil
		h.broadcastLocked()
		h.mu.Unlock()
	}()

	wrappedCB := func(cbCtx context.Context) error {
		err := callback(cbCtx)
		h.mu.Lock()
		h.closing = true
		h.broadcastLocked()
		h.mu.Unlock()
		return err
	}

	build := func(attemptCtx context.Context, ch Ch) (process.Runner, error) {
		if cfg.setup != nil {
			if err := cfg.setup(attemptCtx, ch); err != nil {
				return nil, err
			}
		}
		return process.RunnerFunc(func(epochCtx context.Context, cb process.Callback) error {
			return h.runEpoch(epochCtx, cb, ch)
		}), nil
	}

	return h.core.run(ctx, wrappedCB, channelConfig[C, Ch]{
		conn:     cfg.conn,
		exec:     cfg.exec,
		build:    build,
		onError:  cfg.onError,
		onReturn: cfg.onReturn,
	})
}

func (h *channelHandle[C, Ch]) runEpoch(ctx context.Context, cb process.Callback, ch Ch) error {
	a := &activeChannel[Ch]{ch: ch}
	h.mu.Lock()
	h.active = a
	h.broadcastLocked()
	h.mu.Unlock()

	cbErr := cb(ctx)

	h.mu.Lock()
	if h.active == a {
		h.active = nil
		h.broadcastLocked()
	}
	a.rundown.Close()
	h.mu.Unlock()

	return cmp.Or(cbErr, a.rundown.Wait(ctx))
}

func (h *channelHandle[C, Ch]) acquire(ctx context.Context, failFast bool) (*activeChannel[Ch], error) {
	for {
		h.mu.RLock()
		if !h.running || h.closing {
			h.mu.RUnlock()
			return nil, ErrClosed
		}
		if err := ctx.Err(); err != nil {
			h.mu.RUnlock()
			return nil, err
		}
		if a := h.active; a != nil && !a.ch.IsClosed() {
			// Holding h.mu.RLock while h.active == a excludes rundown.Close
			// (which runs under h.mu.Lock when clearing h.active), so Acquire
			// always succeeds.
			_ = a.rundown.Acquire()
			h.mu.RUnlock()
			return a, nil
		}
		if failFast {
			h.mu.RUnlock()
			return nil, ErrNotConnected
		}
		changed := h.changed
		h.mu.RUnlock()

		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Channel manages a single [*amqp.Channel] over a [Connection] for concurrent
// short-lived operations such as publishing. Callers obtain a draining [Lease]
// via [Channel.Acquire] (which waits for an active channel until ctx is
// canceled) or via [Channel.FailFast] (which returns [ErrNotConnected]
// immediately while reconnecting).
//
// Fields must not be modified while [Channel.Run] is active.
type Channel struct {
	// Connection provides the underlying AMQP connection epochs. It must be
	// non-nil when [Channel.Run] is called.
	Connection *Connection

	// Executor controls retry and backoff behavior for opening and setting up
	// the channel. If nil, [flaky.Once] is used.
	Executor flaky.Executor

	// Setup configures each newly opened channel before it becomes visible to
	// [Channel.Acquire] (for example [ConfirmMode] or exchange declarations).
	// If Setup returns an error, the channel is closed and retried via
	// Executor.
	Setup func(ctx context.Context, ch *amqp.Channel) error

	// OnError is called outside internal locks when the channel closes
	// unexpectedly or when graceful channel close returns an error.
	OnError func(ctx context.Context, err error)

	// OnReturn is called outside internal locks when the broker returns an
	// unroutable mandatory message (basic.return). It should return promptly so
	// the connection reader is not stalled.
	OnReturn func(ctx context.Context, r amqp.Return)

	handle channelHandle[*amqp.Connection, *amqp.Channel]
}

// Run implements [process.Runner]. It starts the background channel loop and
// invokes callback immediately.
func (c *Channel) Run(ctx context.Context, callback process.Callback) error {
	if c.Connection == nil {
		panic("amqpprocess: nil Channel.Connection")
	}
	return c.handle.run(ctx, callback, channelHandleConfig[*amqp.Connection, *amqp.Channel]{
		conn:     &c.Connection.core,
		exec:     c.Executor,
		setup:    c.Setup,
		onError:  c.OnError,
		onReturn: c.OnReturn,
	})
}

// Acquire waits until an active [*amqp.Channel] is available (or ctx is
// canceled) and atomically acquires a draining [Lease]. Callers must call
// [Lease.Release] when finished. It returns [ErrClosed] if Channel is not
// running or shuts down while waiting.
func (c *Channel) Acquire(ctx context.Context) (*Lease, error) {
	return ChannelHandle{ch: c}.Acquire(ctx)
}

// FailFast returns a zero-allocation [ChannelHandle] whose
// [ChannelHandle.Acquire] returns [ErrNotConnected] immediately when no active
// channel is established.
func (c *Channel) FailFast() ChannelHandle {
	return ChannelHandle{ch: c, failFast: true}
}

// ChannelHandle is a lightweight view over [Channel] with a specific acquire
// policy, obtained via [Channel.FailFast].
type ChannelHandle struct {
	ch       *Channel
	failFast bool
}

// Acquire acquires a draining [Lease] on the channel's active [*amqp.Channel]
// according to the handle's acquire policy. Callers must call [Lease.Release]
// when finished.
func (h ChannelHandle) Acquire(ctx context.Context) (*Lease, error) {
	a, err := h.ch.handle.acquire(ctx, h.failFast)
	if err != nil {
		return nil, err
	}
	return &Lease{a: a}, nil
}
