package process

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
)

// Parallel returns a [Runner] instance that starts and stops processes in
// parallel. If no processes are given, it returns [Nop] instance.
//
// The resulting [Runner] calls callback after all process dependencies are
// successfully started. If any dependency fails to start, exits before startup
// completes, or ctx is canceled during startup, processes that have already
// started are gracefully stopped and callback is not invoked. If any dependency
// exits before the main callback returns, the context passed to callback is
// canceled and all processes are gracefully stopped once callback returns
// (unless the parent context has expired).
//
// The callbacks of dependencies return after the callback of the resulting
// dependent process. Run returns callback’s error if it is not nil, otherwise
// it returns combined errors from dependencies.
func Parallel(deps ...Runner) Runner {
	switch len(deps) {
	case 0:
		return Nop()
	case 1:
		return deps[0]
	}
	return parallelRunner(slices.Clone(deps))
}

// Sequential returns a [Runner] instance with the same guarantees as [Parallel],
// except dependencies are started in order and stopped in reverse order.
func Sequential(deps ...Runner) Runner {
	switch len(deps) {
	case 0:
		return Nop()
	case 1:
		return deps[0]
	}
	return sequentialRunner(slices.Clone(deps))
}

type parallelRunner []Runner

func (deps parallelRunner) Run(ctx context.Context, callback Callback) error {
	var g groupRun
	fgctx := g.init(ctx)
	defer g.cleanup()

	started := g.startParallel(deps)
	aborted, startErr := g.finishStart(started == len(deps))

	var cbErr error
	if !aborted {
		cbErr = callback(fgctx)
	}
	stopErr := stopParallel(g.members[:started])
	return cmp.Or(cbErr, stopErr, startErr)
}

type sequentialRunner []Runner

func (deps sequentialRunner) Run(ctx context.Context, callback Callback) error {
	var g groupRun
	fgctx := g.init(ctx)
	defer g.cleanup()

	started := g.startSequential(deps)
	aborted, startErr := g.finishStart(started == len(deps))

	var cbErr error
	if !aborted {
		cbErr = callback(fgctx)
	}
	stopErr := stopSequential(g.members[:started])
	return cmp.Or(cbErr, stopErr, startErr)
}

type groupMember struct {
	ready   chan struct{}
	stop    chan struct{}
	done    chan struct{}
	cancel  context.CancelFunc
	entered atomic.Bool
	err     error
}

func (m *groupMember) stopAndWait() {
	if m.entered.Load() {
		close(m.stop)
	} else {
		m.cancel()
	}
	<-m.done
}

type groupRun struct {
	ctx         context.Context
	startCtx    context.Context
	cancelStart context.CancelFunc
	cancelFG    context.CancelFunc

	// mu linearizes startup completion against late member entries and early
	// exits. Once startAborted is true, no member may transition entered from
	// false to true; once startDone is true, startup cannot be aborted.
	mu           sync.Mutex
	startDone    bool
	startAborted bool

	members []groupMember
}

func (g *groupRun) init(ctx context.Context) context.Context {
	fgctx, cancelFG := context.WithCancel(ctx)
	startCtx, cancelStart := context.WithCancel(ctx)
	g.ctx = ctx
	g.startCtx = startCtx
	g.cancelStart = cancelStart
	g.cancelFG = cancelFG
	return fgctx
}

func (g *groupRun) cleanup() {
	g.cancelStart()
	g.cancelFG()
}

func (g *groupRun) abortStart() {
	g.mu.Lock()
	if !g.startDone {
		g.startAborted = true
		g.cancelStart()
	}
	g.mu.Unlock()
}

func (g *groupRun) spawn(m *groupMember, dep Runner) {
	bgctx, bgcancel := context.WithCancel(g.ctx)
	*m = groupMember{
		ready:  make(chan struct{}),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		cancel: bgcancel,
	}
	go func() {
		var invoked bool
		var readyClosed bool
		defer func() {
			bgcancel()
			if !readyClosed {
				close(m.ready)
			}
			close(m.done)
		}()

		err := dep.Run(bgctx, func(cbctx context.Context) error {
			invoked = true

			g.mu.Lock()
			if g.startAborted {
				g.mu.Unlock()
				return nil
			}
			m.entered.Store(true)
			readyClosed = true
			close(m.ready)
			g.mu.Unlock()

			select {
			case <-cbctx.Done():
				// Abort startup if still starting; otherwise cancel the main
				// callback and wait for shutdown to release this member (after
				// callback unwinds and, in Sequential mode, after higher-index
				// dependencies finish).
				g.abortStart()
				g.cancelFG()
				<-m.stop
			case <-m.stop:
			}
			return nil
		})

		if !invoked && err == nil {
			err = ErrEarlyExit
		}
		if !m.entered.Load() {
			g.abortStart()
		}
		m.err = err
	}()
}

func (g *groupRun) startParallel(deps []Runner) int {
	if g.startCtx.Err() != nil {
		return 0
	}
	g.members = make([]groupMember, len(deps))
	for i, dep := range deps {
		g.spawn(&g.members[i], dep)
	}
	for i := range g.members {
		select {
		case <-g.members[i].ready:
		case <-g.startCtx.Done():
		}
		if g.startCtx.Err() != nil {
			break
		}
	}
	return len(deps)
}

func (g *groupRun) startSequential(deps []Runner) int {
	if g.startCtx.Err() != nil {
		return 0
	}
	g.members = make([]groupMember, len(deps))
	var started int
	for _, dep := range deps {
		m := &g.members[started]
		g.spawn(m, dep)
		started++
		select {
		case <-m.ready:
		case <-g.startCtx.Done():
		}
		if g.startCtx.Err() != nil || !m.entered.Load() {
			break
		}
	}
	return started
}

func (g *groupRun) finishStart(allStarted bool) (aborted bool, startErr error) {
	g.mu.Lock()
	g.startDone = true
	if g.startAborted || !allStarted || g.startCtx.Err() != nil {
		g.startAborted = true
		if err := g.ctx.Err(); err != nil {
			startErr = err
		} else {
			startErr = ErrEarlyExit
		}
	}
	aborted = g.startAborted
	g.mu.Unlock()
	return aborted, startErr
}

func stopParallel(members []groupMember) error {
	if len(members) == 0 {
		return nil
	}
	var wg sync.WaitGroup
	for i := range members {
		wg.Go(members[i].stopAndWait)
	}
	wg.Wait()
	return collectGroupErrors(members)
}

func stopSequential(members []groupMember) error {
	if len(members) == 0 {
		return nil
	}
	for i := len(members) - 1; i >= 0; i-- {
		members[i].stopAndWait()
	}
	return collectGroupErrors(members)
}

func collectGroupErrors(members []groupMember) error {
	var errs []error
	for i := range members {
		if members[i].err != nil {
			errs = append(errs, members[i].err)
		}
	}
	return errors.Join(errs...)
}
