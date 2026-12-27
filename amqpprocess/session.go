package amqpprocess

import (
	"context"
	"errors"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
	"go.pact.im/x/process"
)

type channelPhase uint8

const (
	chanIdle channelPhase = iota
	chanRunning
	chanClosing
)

// channelConfig holds the callbacks and retry policy for a single
// channelCore.run invocation.
type channelConfig[C rawConn[Ch], Ch rawChannel] struct {
	conn     *connCore[C, Ch]
	exec     flaky.Executor
	build    func(context.Context, Ch) (process.Runner, error)
	onError  func(context.Context, error)
	onReturn func(context.Context, amqp.Return)
}

type channelEpoch[Ch rawChannel] struct {
	ch       Ch
	chClose  <-chan *amqp.Error
	proc     *process.Process
	returnWG sync.WaitGroup
}

// channelCore supervises per-epoch channels on top of a connCore. Each epoch
// opens a fresh Ch, runs build(ctx, ch) as a process.Runner, tears it down
// fully on channel/connection drop before opening the next epoch, and stops it
// gracefully using the uncanceled parent runCtx on shutdown.
type channelCore[C rawConn[Ch], Ch rawChannel] struct {
	mu    sync.Mutex
	phase channelPhase
}

func (c *channelCore[C, Ch]) beginClose() {
	c.mu.Lock()
	if c.phase == chanRunning {
		c.phase = chanClosing
	}
	c.mu.Unlock()
}

func (c *channelCore[C, Ch]) run(
	ctx context.Context,
	callback process.Callback,
	cfg channelConfig[C, Ch],
) error {
	if cfg.exec == nil {
		cfg.exec = flaky.Once()
	}

	c.mu.Lock()
	if c.phase != chanIdle {
		c.mu.Unlock()
		return errAlreadyRunning
	}
	c.phase = chanRunning
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.phase = chanIdle
		c.mu.Unlock()
	}()

	// waitCtx is canceled as soon as graceful shutdown begins so pending
	// waitEpoch or backoff sleeps abort immediately, while parent ctx stays
	// uncanceled so an active epoch's process.Stop(ctx) can drain gracefully.
	waitCtx, cancelWait := context.WithCancel(ctx)
	defer cancelWait()

	cbCtx, cancelCB := context.WithCancel(ctx)
	defer cancelCB()

	gracefulStop := make(chan struct{})

	var (
		wg     sync.WaitGroup
		mgrErr error
	)
	wg.Go(func() {
		defer cancelCB()
		if err := c.runLoop(ctx, waitCtx, gracefulStop, cfg); err != nil {
			mgrErr = err
			c.beginClose()
		}
	})

	cbErr := callback(cbCtx)

	c.beginClose()
	close(gracefulStop)
	cancelWait()
	wg.Wait()

	return pickRunError(ctx, cbErr, mgrErr)
}

func (c *channelCore[C, Ch]) runLoop(
	runCtx, waitCtx context.Context,
	gracefulStop <-chan struct{},
	cfg channelConfig[C, Ch],
) error {
	var (
		ep       *connEpoch[C, Ch]
		afterGen uint64
	)

	for waitCtx.Err() == nil {
		if ep == nil || ep.conn.IsClosed() {
			next, err := cfg.conn.waitEpoch(waitCtx, afterGen)
			if err != nil {
				return nonCanceledErr(waitCtx, err)
			}
			ep = next
			afterGen = ep.gen
		}

		opened, connDie, err := c.openEpoch(runCtx, waitCtx, ep, cfg)
		if err != nil {
			return nonCanceledErr(waitCtx, err)
		}
		if connDie {
			ep = nil
			continue
		}
		if opened == nil {
			return nil
		}

		stop, err := c.monitorEpoch(runCtx, waitCtx, gracefulStop, opened, cfg.onError)
		if stop {
			return err
		}
		if ep.conn.IsClosed() {
			ep = nil
		}
	}
	return nil
}

func (c *channelCore[C, Ch]) openEpoch(
	runCtx, waitCtx context.Context,
	ep *connEpoch[C, Ch],
	cfg channelConfig[C, Ch],
) (*channelEpoch[Ch], bool, error) {
	var (
		opened  *channelEpoch[Ch]
		connDie bool
	)
	err := cfg.exec.Execute(waitCtx, func(attemptCtx context.Context) error {
		if ep.conn.IsClosed() {
			connDie = true
			return nil
		}
		ce, err := openAttempt(runCtx, attemptCtx, ep.conn, cfg)
		if err != nil {
			if ep.conn.IsClosed() {
				connDie = true
				return nil
			}
			return err
		}
		opened = ce
		return nil
	})
	return opened, connDie, err
}

func openAttempt[C rawConn[Ch], Ch rawChannel](
	runCtx, attemptCtx context.Context,
	conn C,
	cfg channelConfig[C, Ch],
) (*channelEpoch[Ch], error) {
	ch, err := conn.Channel()
	if err != nil {
		return nil, err
	}

	ce := &channelEpoch[Ch]{
		ch:      ch,
		chClose: ch.NotifyClose(make(chan *amqp.Error, 1)),
	}
	if cfg.onReturn != nil {
		startReturnDrain(runCtx, &ce.returnWG, ch.NotifyReturn(make(chan amqp.Return, 1)), cfg.onReturn)
	}

	runner, err := cfg.build(attemptCtx, ch)
	if err != nil {
		_ = ch.Close()
		ce.returnWG.Wait()
		return nil, err
	}

	p := process.New(runCtx, runner)
	if err := p.Start(attemptCtx); err != nil {
		_ = ch.Close()
		ce.returnWG.Wait()
		return nil, err
	}

	ce.proc = p
	return ce, nil
}

func (c *channelCore[C, Ch]) monitorEpoch(
	runCtx, waitCtx context.Context,
	gracefulStop <-chan struct{},
	ce *channelEpoch[Ch],
	onError func(context.Context, error),
) (bool, error) {
	select {
	case e := <-ce.chClose:
		// Wait for the previous epoch's runner to unwind completely before
		// opening a new epoch so old and new workers never overlap.
		_ = ce.proc.Stop(waitCtx)
		ce.returnWG.Wait()
		if onError != nil {
			if e == nil {
				e = amqp.ErrClosed
			}
			onError(waitCtx, e)
		}
		return false, nil
	case <-ce.proc.Done():
		err := ce.proc.Err()
		_ = ce.ch.Close()
		ce.returnWG.Wait()
		if err != nil && onError != nil {
			onError(waitCtx, err)
		}
		return false, nil
	case <-gracefulStop:
		// Stop the epoch runner with the uncanceled parent runCtx while ch and
		// the connection are still open so it can cancel consumers and drain
		// in-flight acks or publishes before closing the channel.
		stopErr := ce.proc.Stop(runCtx)
		closeErr := ce.ch.Close()
		ce.returnWG.Wait()
		if closeErr != nil && !errors.Is(closeErr, amqp.ErrClosed) && onError != nil {
			onError(runCtx, closeErr)
		}
		return true, stopErr
	}
}

func startReturnDrain(
	ctx context.Context,
	wg *sync.WaitGroup,
	returns <-chan amqp.Return,
	onReturn func(context.Context, amqp.Return),
) {
	wg.Go(func() {
		for {
			select {
			case r, ok := <-returns:
				if !ok {
					return
				}
				onReturn(ctx, r)
			case <-ctx.Done():
				return
			}
		}
	})
}

// Session supervises an exclusive [process.Runner] on AMQP channel epochs over
// a [Connection]. Each reconnect opens a fresh [*amqp.Channel], passes it to
// Build, and runs the returned runner until the channel drops or Session stops.
//
// Unlike [Channel], Session does not expose Acquire, ensuring exclusive channel
// ownership for consumers and other long-lived channel protocols.
//
// Fields must not be modified while [Session.Run] is active.
type Session struct {
	// Connection provides the underlying AMQP connection epochs. It must be
	// non-nil when [Session.Run] is called.
	Connection *Connection

	// Executor controls retry and backoff behavior for opening a channel,
	// running Build, and starting the returned runner. If nil, [flaky.Once] is
	// used.
	Executor flaky.Executor

	// Build configures a newly opened [*amqp.Channel] (for example Qos or queue
	// declarations) and constructs the [process.Runner] for that channel epoch.
	// If Build returns an error, the channel is closed and retried via
	// Executor. Build must be non-nil when [Session.Run] is called.
	Build func(ctx context.Context, ch *amqp.Channel) (process.Runner, error)

	// OnError is called outside internal locks when a channel closes
	// unexpectedly, an epoch runner exits with an error, or graceful channel
	// close returns an error.
	OnError func(ctx context.Context, err error)

	core channelCore[*amqp.Connection, *amqp.Channel]
}

// Run implements [process.Runner]. It starts the background channel loop and
// invokes callback immediately.
func (s *Session) Run(ctx context.Context, callback process.Callback) error {
	if s.Connection == nil {
		panic("amqpprocess: nil Session.Connection")
	}
	if s.Build == nil {
		panic("amqpprocess: nil Session.Build")
	}
	return s.core.run(ctx, callback, channelConfig[*amqp.Connection, *amqp.Channel]{
		conn:    &s.Connection.core,
		exec:    s.Executor,
		build:   s.Build,
		onError: s.OnError,
	})
}
