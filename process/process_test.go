package process

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestStateString(t *testing.T) {
	cases := []struct {
		state State
		want  string
	}{
		{StateInitial, "initial"},
		{StateStarting, "starting"},
		{StateRunning, "running"},
		{StateStopping, "stopping"},
		{StateStopped, "stopped"},
		{State(99), "process.State(99)"},
	}
	for _, tc := range cases {
		if got := tc.state.String(); got != tc.want {
			t.Errorf("State(%d).String() = %q, want %q", tc.state, got, tc.want)
		}
	}
}

func TestProcessLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		allowInit := make(chan struct{})
		allowFinish := make(chan struct{})
		inInit := make(chan struct{})
		inUnwind := make(chan struct{})

		p := New(t.Context(), RunnerFunc(func(ctx context.Context, callback Callback) error {
			close(inInit)
			<-allowInit
			if err := callback(ctx); err != nil {
				return err
			}
			close(inUnwind)
			<-allowFinish
			return nil
		}))

		if got := p.State(); got != StateInitial {
			t.Fatalf("initial State() = %v, want StateInitial", got)
		}
		if err := p.Err(); err != nil {
			t.Fatalf("initial Err() = %v, want nil", err)
		}

		startErr := make(chan error, 1)
		go func() { startErr <- p.Start(t.Context()) }()
		<-inInit
		synctest.Wait()

		if got := p.State(); got != StateStarting {
			t.Fatalf("starting State() = %v, want StateStarting", got)
		}
		if err := p.Start(t.Context()); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("concurrent Start() = %v, want ErrInvalidState", err)
		}

		close(allowInit)
		synctest.Wait()
		if err := <-startErr; err != nil {
			t.Fatalf("Start() = %v, want nil", err)
		}
		if got := p.State(); got != StateRunning {
			t.Fatalf("running State() = %v, want StateRunning", got)
		}
		if err := p.Start(t.Context()); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("Start() while running = %v, want ErrInvalidState", err)
		}

		stopErr := make(chan error, 1)
		go func() { stopErr <- p.Stop(t.Context()) }()
		<-inUnwind
		synctest.Wait()

		if got := p.State(); got != StateStopping {
			t.Fatalf("stopping State() = %v, want StateStopping", got)
		}
		select {
		case <-p.Done():
			t.Fatal("Done() closed while still in StateStopping")
		default:
		}

		close(allowFinish)
		synctest.Wait()

		if err := <-stopErr; err != nil {
			t.Fatalf("Stop() = %v, want nil", err)
		}
		if got := p.State(); got != StateStopped {
			t.Fatalf("stopped State() = %v, want StateStopped", got)
		}
		select {
		case <-p.Done():
		default:
			t.Fatal("Done() not closed in StateStopped")
		}

		// Idempotent Stop after StateStopped and rejected Start.
		if err := p.Stop(t.Context()); err != nil {
			t.Fatalf("second Stop() = %v, want nil", err)
		}
		if err := p.Start(t.Context()); !errors.Is(err, ErrInvalidState) {
			t.Fatalf("Start() after Stop = %v, want ErrInvalidState", err)
		}
	})
}

func TestProcessStopInitial(t *testing.T) {
	ran := false
	p := New(t.Context(), RunnerFunc(func(ctx context.Context, callback Callback) error {
		ran = true
		return callback(ctx)
	}))

	if err := p.Stop(t.Context()); err != nil {
		t.Fatalf("Stop(Initial) = %v, want nil", err)
	}
	if got := p.State(); got != StateStopped {
		t.Fatalf("State() = %v, want StateStopped", got)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("Done() not closed after Stop(Initial)")
	}
	if err := p.Start(t.Context()); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("Start() after Stop(Initial) = %v, want ErrInvalidState", err)
	}
	if ran {
		t.Fatal("runner executed despite Stop in StateInitial")
	}
}

func TestProcessEarlyExitAndStartErrors(t *testing.T) {
	t.Run("EarlyExitNil", func(t *testing.T) {
		p := New(t.Context(), RunnerFunc(func(_ context.Context, _ Callback) error {
			return nil
		}))
		if err := p.Start(t.Context()); !errors.Is(err, ErrEarlyExit) {
			t.Fatalf("Start() = %v, want ErrEarlyExit", err)
		}
		if got := p.State(); got != StateStopped {
			t.Fatalf("State() = %v, want StateStopped", got)
		}
		if err := p.Err(); !errors.Is(err, ErrEarlyExit) {
			t.Fatalf("Err() = %v, want ErrEarlyExit", err)
		}
		if err := p.Stop(t.Context()); !errors.Is(err, ErrEarlyExit) {
			t.Fatalf("Stop() = %v, want ErrEarlyExit", err)
		}
	})

	t.Run("RunnerStartError", func(t *testing.T) {
		errBoom := errors.New("init boom")
		p := New(t.Context(), RunnerFunc(func(_ context.Context, _ Callback) error {
			return errBoom
		}))
		if err := p.Start(t.Context()); !errors.Is(err, errBoom) {
			t.Fatalf("Start() = %v, want %v", err, errBoom)
		}
		if err := p.Err(); !errors.Is(err, errBoom) {
			t.Fatalf("Err() = %v, want %v", err, errBoom)
		}
	})
}

func TestProcessStartCtxCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inInit := make(chan struct{})
		var bgCanceled bool

		p := New(t.Context(), RunnerFunc(func(ctx context.Context, _ Callback) error {
			close(inInit)
			<-ctx.Done()
			bgCanceled = true
			return ctx.Err()
		}))

		startCtx, startCancel := context.WithCancel(t.Context())
		startErr := make(chan error, 1)
		go func() { startErr <- p.Start(startCtx) }()

		<-inInit
		synctest.Wait()
		startCancel()
		synctest.Wait()

		if err := <-startErr; !errors.Is(err, context.Canceled) {
			t.Fatalf("Start() = %v, want context.Canceled", err)
		}
		if !bgCanceled {
			t.Fatal("background context was not canceled on startup cancellation")
		}
		if got := p.State(); got != StateStopped {
			t.Fatalf("State() = %v, want StateStopped", got)
		}
	})
}

func TestProcessStartCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var ran bool
	p := New(t.Context(), RunnerFunc(func(ctx context.Context, callback Callback) error {
		ran = true
		return callback(ctx)
	}))

	if err := p.Start(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Start(canceled) = %v, want context.Canceled", err)
	}
	if ran {
		t.Fatal("runner executed despite already-canceled Start context")
	}
	if got := p.State(); got != StateStopped {
		t.Fatalf("State() = %v, want StateStopped", got)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("Done() not closed after Start(canceled)")
	}
	if err := p.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err() = %v, want context.Canceled", err)
	}
	if err := p.Stop(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Stop() = %v, want context.Canceled", err)
	}
	if err := p.Start(t.Context()); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("second Start() = %v, want ErrInvalidState", err)
	}
}

func TestProcessStopDuringStartingAbortsCallback(t *testing.T) {
	// When Stop runs during StateStarting and the runner invokes callback
	// afterward, callback unwinds without signaling startup success, so Start
	// never returns nil.
	synctest.Test(t, func(t *testing.T) {
		inInit := make(chan struct{})
		allowCB := make(chan struct{})
		var cbReturned bool

		p := New(t.Context(), RunnerFunc(func(ctx context.Context, callback Callback) error {
			close(inInit)
			<-allowCB
			_ = callback(ctx)
			cbReturned = true
			return errors.New("aborted")
		}))

		startErr := make(chan error, 1)
		go func() { startErr <- p.Start(t.Context()) }()
		<-inInit
		synctest.Wait()

		stopErr := make(chan error, 1)
		go func() { stopErr <- p.Stop(t.Context()) }()
		synctest.Wait()

		if got := p.State(); got != StateStopping {
			t.Fatalf("State() = %v, want StateStopping", got)
		}

		close(allowCB)
		synctest.Wait()

		if !cbReturned {
			t.Fatal("callback did not return immediately on aborted start")
		}
		if err := <-startErr; err == nil {
			t.Fatal("Start() returned nil despite Stop during StateStarting")
		}
		if err := <-stopErr; err == nil {
			t.Fatal("Stop() returned nil, want aborted error")
		}
		if got := p.State(); got != StateStopped {
			t.Fatalf("State() = %v, want StateStopped", got)
		}
	})
}

func TestProcessStopJoinAndEscalation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inUnwind := make(chan struct{})
		errForced := errors.New("forced stop")

		p := New(t.Context(), RunnerFunc(func(ctx context.Context, callback Callback) error {
			_ = callback(ctx)
			close(inUnwind)
			<-ctx.Done()
			return errForced
		}))

		if err := p.Start(t.Context()); err != nil {
			t.Fatalf("Start() = %v", err)
		}

		// First Stop waits gracefully (does not cancel bgctx).
		stop1Err := make(chan error, 1)
		go func() { stop1Err <- p.Stop(t.Context()) }()
		<-inUnwind
		synctest.Wait()

		// Second Stop joins StateStopping with a cancelable ctx and escalates.
		ctx2, cancel2 := context.WithCancel(t.Context())
		stop2Err := make(chan error, 1)
		go func() { stop2Err <- p.Stop(ctx2) }()
		synctest.Wait()

		cancel2()
		synctest.Wait()

		if err := <-stop2Err; !errors.Is(err, context.Canceled) {
			t.Fatalf("escalating Stop() = %v, want context.Canceled", err)
		}
		if err := <-stop1Err; !errors.Is(err, errForced) {
			t.Fatalf("graceful Stop() = %v, want %v", err, errForced)
		}
		if got := p.State(); got != StateStopped {
			t.Fatalf("State() = %v, want StateStopped", got)
		}
		if err := p.Err(); !errors.Is(err, errForced) {
			t.Fatalf("Err() = %v, want %v", err, errForced)
		}
	})
}

func TestProcessParentCancelTransitionsToStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parentCtx, parentCancel := context.WithCancel(t.Context())
		inUnwind := make(chan struct{})
		allowFinish := make(chan struct{})

		p := New(parentCtx, RunnerFunc(func(ctx context.Context, callback Callback) error {
			_ = callback(ctx)
			close(inUnwind)
			<-allowFinish
			return ctx.Err()
		}))

		if err := p.Start(t.Context()); err != nil {
			t.Fatalf("Start() = %v", err)
		}

		parentCancel()
		<-inUnwind
		synctest.Wait()

		if got := p.State(); got != StateStopping {
			t.Fatalf("State() = %v, want StateStopping", got)
		}

		close(allowFinish)
		<-p.Done()

		if got := p.State(); got != StateStopped {
			t.Fatalf("State() = %v, want StateStopped", got)
		}
		if err := p.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("Err() = %v, want context.Canceled", err)
		}
	})
}

func TestProcessStopWithCanceledContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errForced := errors.New("forced stop")

		p := New(t.Context(), RunnerFunc(func(ctx context.Context, callback Callback) error {
			_ = callback(ctx)
			<-ctx.Done()
			return errForced
		}))

		if err := p.Start(t.Context()); err != nil {
			t.Fatalf("Start() = %v", err)
		}

		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()

		// An already-canceled ctx on a running process escalates immediately.
		if err := p.Stop(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Stop(canceledCtx) = %v, want context.Canceled", err)
		}
		if got := p.State(); got != StateStopped {
			t.Fatalf("State() = %v, want StateStopped", got)
		}
		// Once stopped, Stop(canceledCtx) returns the recorded process error.
		if err := p.Stop(canceledCtx); !errors.Is(err, errForced) {
			t.Fatalf("Stop(canceledCtx) after stop = %v, want %v", err, errForced)
		}
	})
}
