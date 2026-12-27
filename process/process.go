package process

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
)

// State represents the current state of a [*Process].
type State uint8

const (
	// StateInitial is the initial state of the process. Calling [Process.Stop]
	// or [Process.Start] with an already-canceled context in this state
	// transitions directly to [StateStopped] without executing the runner;
	// otherwise [Process.Start] transitions to [StateStarting].
	StateInitial State = iota
	// StateStarting is the state entered when [Process.Start] launches the
	// runner. It transitions to [StateRunning] once the runner invokes its
	// callback, or to [StateStopping] / [StateStopped] on failure or shutdown.
	StateStarting
	// StateRunning is the state entered after a successful startup. It
	// transitions to [StateStopping] when shutdown begins or the runner exits.
	StateRunning
	// StateStopping is the state entered while shutdown is in progress and the
	// runner is winding down.
	StateStopping
	// StateStopped is the terminal state of the process. There are no
	// transitions from this state.
	StateStopped
)

// String returns a human-readable representation of s.
func (s State) String() string {
	switch s {
	case StateInitial:
		return "initial"
	case StateStarting:
		return "starting"
	case StateRunning:
		return "running"
	case StateStopping:
		return "stopping"
	case StateStopped:
		return "stopped"
	default:
		return "process.State(" + strconv.Itoa(int(s)) + ")"
	}
}

type atomicState atomic.Uint32

func (a *atomicState) Load() State {
	return State((*atomic.Uint32)(a).Load())
}

func (a *atomicState) Store(s State) {
	(*atomic.Uint32)(a).Store(uint32(s))
}

// Process represents a stateful process that is running in the background. It
// exposes [Process.Start] and [Process.Stop] over a monotonic lifecycle and is
// safe for concurrent use.
//
// Unlike some implementations of the underlying [Runner] interface that allow
// multiple consecutive Run invocations on the same instance, a Process may not
// be reset and started after being stopped.
type Process struct {
	mu     sync.Mutex
	state  atomicState // monotonic State; mutated only under mu
	runner Runner
	parent context.Context
	cancel context.CancelFunc

	stop chan struct{}
	done chan struct{}
	err  atomic.Pointer[error]
}

// New returns a new stateful [*Process] instance for the given [Runner] that
// runs under ctx when [Process.Start] is called.
func New(ctx context.Context, runner Runner) *Process {
	return &Process{
		runner: runner,
		parent: ctx,
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
	}
}

// Done returns a channel that is closed when the process terminates.
func (p *Process) Done() <-chan struct{} {
	return p.done
}

// Err returns the error from running the process.
func (p *Process) Err() error {
	if ep := p.err.Load(); ep != nil {
		return *ep
	}
	return nil
}

// State returns the current process state.
func (p *Process) State() State {
	return p.state.Load()
}

// Start starts the process and waits until the runner invokes its callback,
// exits, or ctx is canceled.
//
// The ctx parameter bounds only startup; values attached to ctx are not passed
// to the runner. If ctx is already canceled in [StateInitial], Start
// transitions directly to [StateStopped] without executing the runner, records
// ctx.Err(), closes [Process.Done], and returns ctx.Err(). If ctx is canceled
// while starting, Start aborts startup and waits for the runner to exit before
// returning ctx.Err().
//
// Start returns [ErrInvalidState] if the process is not in [StateInitial], and
// [ErrEarlyExit] if the runner returns nil without invoking its callback.
func (p *Process) Start(ctx context.Context) error {
	p.mu.Lock()
	if p.state.Load() != StateInitial {
		p.mu.Unlock()
		return ErrInvalidState
	}
	if err := ctx.Err(); err != nil {
		p.abortInitialLocked(err)
		p.mu.Unlock()
		return err
	}
	bgctx, cancel := context.WithCancel(p.parent)
	runner := p.runner
	p.parent = nil
	p.runner = nil
	p.cancel = cancel
	p.state.Store(StateStarting)
	p.mu.Unlock()

	// started is cap-1 and sent at most once: true when callback enters
	// StateRunning, or false on exit if startup never succeeded. This ensures
	// startup success wins deterministically if the runner enters callback
	// and exits before Start receives from started.
	started := make(chan bool, 1)
	go func() {
		var enteredCB, signaled bool
		err := runner.Run(bgctx, func(cbctx context.Context) error {
			enteredCB = true

			p.mu.Lock()
			if p.state.Load() != StateStarting {
				// Stop or startup cancellation already transitioned to
				// StateStopping; unwind without signaling startup success.
				p.mu.Unlock()
				return nil
			}
			p.state.Store(StateRunning)
			signaled = true
			started <- true
			p.mu.Unlock()

			select {
			case <-cbctx.Done():
			case <-p.stop:
			}

			p.mu.Lock()
			if p.state.Load() == StateRunning {
				p.state.Store(StateStopping)
			}
			p.mu.Unlock()
			return nil
		})

		if !enteredCB && err == nil {
			err = ErrEarlyExit
		}

		cancel()
		if err != nil {
			p.err.Store(new(err))
		}

		p.mu.Lock()
		p.state.Store(StateStopped)
		p.cancel = nil
		close(p.done)
		p.mu.Unlock()
		if !signaled {
			started <- false
		}
	}()

	select {
	case ok := <-started:
		if ok {
			return nil
		}
		return p.Err()
	case <-ctx.Done():
		p.mu.Lock()
		p.beginStopLocked()
		p.mu.Unlock()

		cancel()
		<-p.done
		return ctx.Err()
	}
}

// Stop gracefully stops the process and waits until it reaches [StateStopped]
// and [Process.Done] is closed.
//
// Stop is idempotent and safe to call concurrently in any state. Calling Stop
// in [StateInitial] transitions directly to [StateStopped] without executing
// the runner; in [StateStarting] it aborts startup; in [StateRunning] it
// signals graceful shutdown; in [StateStopping] it joins the in-progress
// shutdown; and in [StateStopped] it returns [Process.Err] immediately.
//
// If ctx is canceled before the runner exits, Stop cancels the process context
// to force shutdown, waits for the runner to exit, and returns ctx.Err().
// Otherwise it returns [Process.Err].
func (p *Process) Stop(ctx context.Context) error {
	p.mu.Lock()
	cancel := p.cancel
	switch p.state.Load() {
	case StateInitial:
		p.abortInitialLocked(nil)
		p.mu.Unlock()
		return nil
	case StateStarting, StateRunning:
		prev := p.beginStopLocked()
		p.mu.Unlock()
		if prev == StateStarting {
			cancel()
		}
	case StateStopping:
		p.mu.Unlock()
	case StateStopped:
		p.mu.Unlock()
		return p.Err()
	}

	if err := ctx.Err(); err != nil {
		cancel()
		<-p.done
		return err
	}

	select {
	case <-p.done:
		return p.Err()
	case <-ctx.Done():
		cancel()
		<-p.done
		return ctx.Err()
	}
}

func (p *Process) abortInitialLocked(err error) {
	p.parent = nil
	p.runner = nil
	if err != nil {
		p.err.Store(new(err))
	}
	p.state.Store(StateStopped)
	close(p.done)
}

func (p *Process) beginStopLocked() State {
	prev := p.state.Load()
	switch prev {
	case StateStarting:
		p.state.Store(StateStopping)
	case StateRunning:
		p.state.Store(StateStopping)
		close(p.stop)
	}
	return prev
}
