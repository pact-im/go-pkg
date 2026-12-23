package process

import (
	"context"
	"errors"
	"maps"
	"testing"
	"testing/synctest"
)

type testWorker struct {
	id         int
	startErr   error
	stopErr    error
	exitErr    error
	allowStart chan struct{}
	allowStop  chan struct{}
	selfExit   chan struct{}
	started    chan struct{}
	inStop     chan struct{}
	stopped    chan struct{}
}

func newTestWorker(id int) *testWorker {
	return &testWorker{
		id:      id,
		started: make(chan struct{}),
		stopped: make(chan struct{}),
	}
}

func (w *testWorker) Run(ctx context.Context, callback Callback) error {
	defer close(w.stopped)

	if w.allowStart != nil {
		select {
		case <-w.allowStart:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if w.startErr != nil {
		return w.startErr
	}

	cbCtx, cbCancel := context.WithCancel(ctx)
	defer cbCancel()

	selfExited := false
	if w.selfExit != nil {
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-w.selfExit:
				selfExited = true
				cbCancel()
			case <-done:
			}
		}()
	}

	close(w.started)
	_ = callback(cbCtx)

	if w.inStop != nil {
		close(w.inStop)
	}
	if w.allowStop != nil {
		select {
		case <-w.allowStop:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if selfExited {
		return w.exitErr
	}
	return w.stopErr
}

func startTable[K comparable, T Runner](t *testing.T, tbl *Table[K, T]) (stop func() error) {
	t.Helper()
	ctx := t.Context()
	opened := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- tbl.Run(ctx, func(_ context.Context) error {
			close(opened)
			<-release
			return nil
		})
	}()

	<-opened
	synctest.Wait()

	return func() error {
		close(release)
		synctest.Wait()
		return <-done
	}
}

func TestTableIdleAndSequentialReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]

		if _, err := tbl.Get("a"); !errors.Is(err, ErrClosed) {
			t.Fatalf("Get(idle) = %v, want ErrClosed", err)
		}
		if _, _, err := tbl.Acquire("a"); !errors.Is(err, ErrClosed) {
			t.Fatalf("Acquire(idle) = %v, want ErrClosed", err)
		}
		if err := tbl.Use("a", func(_ *testWorker) error { return nil }); !errors.Is(err, ErrClosed) {
			t.Fatalf("Use(idle) = %v, want ErrClosed", err)
		}
		if _, err := tbl.UseResult("a", func(w *testWorker) (int, error) { return w.id, nil }); !errors.Is(err, ErrClosed) {
			t.Fatalf("UseResult(idle) = %v, want ErrClosed", err)
		}
		if err := tbl.Edit(t.Context(), "a", func(_ context.Context, _ *Entry[*testWorker]) error { return nil }); !errors.Is(err, ErrClosed) {
			t.Fatalf("Edit(idle) = %v, want ErrClosed", err)
		}
		if _, err := tbl.EditResult(t.Context(), "a", func(_ context.Context, _ *Entry[*testWorker]) (int, error) { return 1, nil }); !errors.Is(err, ErrClosed) {
			t.Fatalf("EditResult(idle) = %v, want ErrClosed", err)
		}
		if got := tbl.State("a"); got != EntryAbsent {
			t.Fatalf("State(idle) = %v, want EntryAbsent", got)
		}
		if got := tbl.Len(); got != 0 {
			t.Fatalf("Len(idle) = %d, want 0", got)
		}
		for range tbl.All() {
			t.Fatal("All(idle) yielded an entry")
		}

		// Two sequential Run cycles; concurrent Run is rejected.
		for cycle := range 2 {
			stop := startTable(t, &tbl)
			if err := tbl.Run(t.Context(), func(_ context.Context) error { return nil }); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("cycle %d: concurrent Run() = %v, want ErrInvalidState", cycle, err)
			}

			w := newTestWorker(cycle)
			if err := tbl.Start(t.Context(), "k", w); err != nil {
				t.Fatalf("cycle %d: Start() = %v", cycle, err)
			}
			if got := tbl.Len(); got != 1 {
				t.Fatalf("cycle %d: Len() = %d, want 1", cycle, got)
			}
			if err := stop(); err != nil {
				t.Fatalf("cycle %d: Run() = %v", cycle, err)
			}
			if got := tbl.Len(); got != 0 {
				t.Fatalf("cycle %d: Len() after Run = %d, want 0", cycle, got)
			}
			if got := tbl.State("k"); got != EntryAbsent {
				t.Fatalf("cycle %d: State() after Run = %v, want EntryAbsent", cycle, got)
			}
		}
	})
}

func TestTableOnExitRemoveAndRestart(t *testing.T) {
	t.Run("RemoveInsideOnExit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			errLogout := errors.New("logged out")
			exitSeen := make(chan struct{})
			var seenInst *testWorker
			var seenErr error

			tbl := Table[string, *testWorker]{
				OnExit: func(ctx context.Context, key string, e *Entry[*testWorker], inst *testWorker, err error) {
					if key != "s1" {
						t.Errorf("OnExit key = %q, want s1", key)
					}
					if e.State() != EntryStopped {
						t.Errorf("OnExit e.State() = %v, want EntryStopped", e.State())
					}
					if v, ok := e.Value(); ok || v != nil {
						t.Errorf("OnExit e.Value() = (%v, %v), want (nil, false)", v, ok)
					}
					seenInst = inst
					seenErr = err
					if remErr := e.Remove(ctx); remErr != nil {
						t.Errorf("OnExit e.Remove() = %v", remErr)
					}
					close(exitSeen)
				},
			}

			stop := startTable(t, &tbl)
			defer func() { _ = stop() }()

			w := newTestWorker(7)
			w.selfExit = make(chan struct{})
			w.exitErr = errLogout
			if err := tbl.Start(t.Context(), "s1", w); err != nil {
				t.Fatalf("Start() = %v", err)
			}

			// Hold a lease while worker exits; spontaneous exit does not wait
			// for active leases because the process has already terminated.
			_, release, err := tbl.Acquire("s1")
			if err != nil {
				t.Fatalf("Acquire() = %v", err)
			}
			close(w.selfExit)
			<-exitSeen
			synctest.Wait()

			if seenInst != w || !errors.Is(seenErr, errLogout) {
				t.Fatalf("OnExit got (%v, %v), want (%v, %v)", seenInst, seenErr, w, errLogout)
			}
			if got := tbl.State("s1"); got != EntryAbsent {
				t.Fatalf("State(after OnExit Remove) = %v, want EntryAbsent", got)
			}
			if got := tbl.Len(); got != 0 {
				t.Fatalf("Len(after OnExit Remove) = %d, want 0", got)
			}
			// Releasing the stale lease afterward is safe and idempotent.
			release()
			release()
		})
	})

	t.Run("RestartInsideOnExit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w2 := newTestWorker(2)
			restarted := make(chan struct{})

			tbl := Table[string, *testWorker]{
				OnExit: func(ctx context.Context, _ string, e *Entry[*testWorker], _ *testWorker, _ error) {
					if err := e.Start(ctx, w2); err != nil {
						t.Errorf("OnExit e.Start(w2) = %v", err)
					}
					close(restarted)
				},
			}

			stop := startTable(t, &tbl)
			defer func() { _ = stop() }()

			w1 := newTestWorker(1)
			w1.selfExit = make(chan struct{})
			if err := tbl.Start(t.Context(), "s1", w1); err != nil {
				t.Fatalf("Start(w1) = %v", err)
			}

			// Hold a stale lease from w1 across spontaneous exit and restart;
			// releasing it later must not affect w2.
			_, staleRelease, err := tbl.Acquire("s1")
			if err != nil {
				t.Fatalf("Acquire(w1) = %v", err)
			}

			close(w1.selfExit)
			<-restarted
			synctest.Wait()

			staleRelease()
			got, err := tbl.Get("s1")
			if err != nil || got != w2 {
				t.Fatalf("Get(after restart) = (%v, %v), want (%v, nil)", got, err, w2)
			}
		})
	})

	t.Run("NilOnExitResetsImmediatelyWithoutBlockingShutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var tbl Table[string, *testWorker]
			stop := startTable(t, &tbl)

			w := newTestWorker(1)
			w.selfExit = make(chan struct{})
			if err := tbl.Start(t.Context(), "s1", w); err != nil {
				t.Fatalf("Start() = %v", err)
			}

			// A lingering lease on a spontaneously exited process must not
			// delay resetting to EntryStopped or block graceful table shutdown.
			_, staleRelease, err := tbl.Acquire("s1")
			if err != nil {
				t.Fatalf("Acquire() = %v", err)
			}

			close(w.selfExit)
			synctest.Wait()

			if got := tbl.State("s1"); got != EntryStopped {
				t.Fatalf("State() = %v, want EntryStopped", got)
			}
			if _, err := tbl.Get("s1"); !errors.Is(err, ErrNotRunning) {
				t.Fatalf("Get() = %v, want ErrNotRunning", err)
			}
			if err := stop(); err != nil {
				t.Fatalf("Run() with lingering lease on exited entry = %v, want nil", err)
			}
			staleRelease()
		})
	})

	t.Run("SuppressedOnExplicitStopRemoveShutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			onExitCount := 0
			tbl := Table[string, *testWorker]{
				OnExit: func(_ context.Context, _ string, _ *Entry[*testWorker], _ *testWorker, _ error) {
					onExitCount++
				},
			}
			stop := startTable(t, &tbl)

			for _, k := range []string{"stop", "remove", "shutdown"} {
				if err := tbl.Start(t.Context(), k, newTestWorker(1)); err != nil {
					t.Fatalf("Start(%s) = %v", k, err)
				}
			}
			if err := tbl.Stop(t.Context(), "stop"); err != nil {
				t.Fatalf("Stop() = %v", err)
			}
			if err := tbl.Remove(t.Context(), "remove"); err != nil {
				t.Fatalf("Remove() = %v", err)
			}
			if err := stop(); err != nil {
				t.Fatalf("Run() = %v", err)
			}
			if onExitCount != 0 {
				t.Fatalf("OnExit called %d times, want 0", onExitCount)
			}
		})
	})

	t.Run("RaceSelfExitDuringExplicitStop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			onExitCount := 0
			tbl := Table[string, *testWorker]{
				OnExit: func(_ context.Context, _ string, _ *Entry[*testWorker], _ *testWorker, _ error) {
					onExitCount++
				},
			}
			stop := startTable(t, &tbl)
			defer func() { _ = stop() }()

			w := newTestWorker(1)
			w.selfExit = make(chan struct{})
			if err := tbl.Start(t.Context(), "k", w); err != nil {
				t.Fatalf("Start() = %v", err)
			}

			// Acquire per-key lock via Edit, let worker self-exit while lock is held
			// (so watcher enters waitLock), then explicitly Stop inside Edit.
			err := tbl.Edit(t.Context(), "k", func(ctx context.Context, e *Entry[*testWorker]) error {
				close(w.selfExit)
				synctest.Wait()
				return e.Stop(ctx)
			})
			if err != nil {
				t.Fatalf("Edit() = %v", err)
			}
			synctest.Wait()

			if onExitCount != 0 {
				t.Fatalf("OnExit called %d times after explicit Stop beat watcher, want 0", onExitCount)
			}
		})
	})

	t.Run("WatcherAbortedByShutdownWhileWaitingLock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			onExitCount := 0
			tbl := Table[string, *testWorker]{
				OnExit: func(_ context.Context, _ string, _ *Entry[*testWorker], _ *testWorker, _ error) {
					onExitCount++
				},
			}
			opened := make(chan struct{})
			releaseTable := make(chan struct{})
			runDone := make(chan error, 1)
			go func() {
				runDone <- tbl.Run(t.Context(), func(_ context.Context) error {
					close(opened)
					<-releaseTable
					return nil
				})
			}()
			<-opened
			synctest.Wait()

			w := newTestWorker(1)
			w.selfExit = make(chan struct{})
			if err := tbl.Start(t.Context(), "k", w); err != nil {
				t.Fatalf("Start() = %v", err)
			}

			// Hold key lock in Edit while worker self-exits (parking watchExit
			// on sl.lock), then start table shutdown and wait for watchExit to
			// abort via <-closing before letting Edit finish.
			inEdit := make(chan struct{})
			allowEditDone := make(chan struct{})
			editErr := make(chan error, 1)
			go func() {
				editErr <- tbl.Edit(t.Context(), "k", func(_ context.Context, e *Entry[*testWorker]) error {
					close(inEdit)
					<-e.Closing()
					<-allowEditDone
					return nil
				})
			}()
			<-inEdit
			synctest.Wait()

			close(w.selfExit)
			synctest.Wait()

			close(releaseTable)
			synctest.Wait()

			close(allowEditDone)
			if err := <-editErr; err != nil {
				t.Fatalf("Edit() = %v", err)
			}
			if err := <-runDone; err != nil {
				t.Fatalf("Run() = %v", err)
			}
			if onExitCount != 0 {
				t.Fatalf("OnExit called %d times after shutdown aborted watcher, want 0", onExitCount)
			}
		})
	})
}

func TestTableShutdownGateAndClosing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]
		stop := startTable(t, &tbl)

		inEdit := make(chan struct{})
		observedClosing := make(chan struct{})
		allowEdit1Finish := make(chan struct{})
		w := newTestWorker(1)

		edit1Err := make(chan error, 1)
		go func() {
			edit1Err <- tbl.Edit(t.Context(), "k", func(ctx context.Context, e *Entry[*testWorker]) error {
				close(inEdit)
				<-e.Closing()
				// Even during graceful table shutdown, runCtx is uncanceled and
				// in-flight Edit linearizes before shutdown.
				if e.Context().Err() != nil {
					t.Errorf("e.Context() canceled during graceful shutdown")
				}
				close(observedClosing)
				<-allowEdit1Finish
				return e.Start(ctx, w)
			})
		}()

		<-inEdit
		synctest.Wait()

		// Queue a second Edit waiter on the same key.
		edit2Err := make(chan error, 1)
		go func() {
			edit2Err <- tbl.Edit(t.Context(), "k", func(_ context.Context, _ *Entry[*testWorker]) error {
				t.Error("queued Edit callback executed during shutdown")
				return nil
			})
		}()
		synctest.Wait()

		// Begin shutdown: edit2 wakes immediately with ErrClosed, edit1 observes Closing().
		stopErr := make(chan error, 1)
		go func() { stopErr <- stop() }()

		<-observedClosing
		if err := <-edit2Err; !errors.Is(err, ErrClosed) {
			t.Fatalf("queued Edit() = %v, want ErrClosed", err)
		}
		close(allowEdit1Finish)
		if err := <-edit1Err; err != nil {
			t.Fatalf("in-flight Edit() = %v, want nil", err)
		}
		if err := <-stopErr; err != nil {
			t.Fatalf("Run() = %v, want nil", err)
		}

		// Worker started by edit1 was stopped during Table.Run shutdown.
		select {
		case <-w.stopped:
		default:
			t.Fatal("worker started by in-flight Edit was not stopped by shutdown")
		}
	})
}

func TestTableAllSnapshotAndMutation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]
		stop := startTable(t, &tbl)
		defer func() { _ = stop() }()

		if err := tbl.Start(t.Context(), "run", newTestWorker(1)); err != nil {
			t.Fatalf("Start: %v", err)
		}
		if err := tbl.Edit(t.Context(), "stop", func(_ context.Context, e *Entry[*testWorker]) error {
			return e.PutStopped()
		}); err != nil {
			t.Fatalf("PutStopped: %v", err)
		}

		got := maps.Collect(tbl.All())
		want := map[string]EntryState{
			"run":  EntryRunning,
			"stop": EntryStopped,
		}
		if !maps.Equal(got, want) {
			t.Fatalf("All() = %v, want %v", got, want)
		}

		// Early break works cleanly.
		seen := 0
		for range tbl.All() {
			seen++
			break
		}
		if seen != 1 {
			t.Fatalf("early break yielded %d items, want 1", seen)
		}

		// Mutating the table inside All() loop does not deadlock.
		for k := range tbl.All() {
			if err := tbl.Remove(t.Context(), k); err != nil {
				t.Fatalf("Remove(%q) inside All(): %v", k, err)
			}
		}
		if tbl.Len() != 0 {
			t.Fatalf("Len() = %d, want 0", tbl.Len())
		}
	})
}

func TestTableRunErrorPrecedence(t *testing.T) {
	errStop := errors.New("stop err")
	errCB := errors.New("cb err")

	t.Run("StopErrorReturnedWhenCallbackNil", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var tbl Table[string, *testWorker]
			err := tbl.Run(t.Context(), func(ctx context.Context) error {
				w := newTestWorker(1)
				w.stopErr = errStop
				return tbl.Start(ctx, "k", w)
			})
			if !errors.Is(err, errStop) {
				t.Fatalf("Run() = %v, want %v", err, errStop)
			}
		})
	})

	t.Run("CallbackErrorTakesPrecedence", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var tbl Table[string, *testWorker]
			err := tbl.Run(t.Context(), func(ctx context.Context) error {
				w := newTestWorker(1)
				w.stopErr = errStop
				if err := tbl.Start(ctx, "k", w); err != nil {
					return err
				}
				return errCB
			})
			if !errors.Is(err, errCB) {
				t.Fatalf("Run() = %v, want %v", err, errCB)
			}
		})
	})

	t.Run("ShutdownDrainTimeoutReturnedWhenStopNil", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var tbl Table[string, *testWorker]
			runCtx, runCancel := context.WithCancel(t.Context())
			defer runCancel()

			opened := make(chan struct{})
			release := make(chan struct{})
			runDone := make(chan error, 1)
			go func() {
				runDone <- tbl.Run(runCtx, func(_ context.Context) error {
					close(opened)
					<-release
					return nil
				})
			}()
			<-opened
			synctest.Wait()

			w := newTestWorker(1)
			w.selfExit = make(chan struct{})
			if err := tbl.Start(t.Context(), "k", w); err != nil {
				t.Fatalf("Start() = %v", err)
			}
			_, releaseLease, err := tbl.Acquire("k")
			if err != nil {
				t.Fatalf("Acquire() = %v", err)
			}
			defer releaseLease()

			close(release)
			synctest.Wait()

			// Let the worker finish cleanly with nil while Table.Run is still
			// blocked in run.drain(runCtx), then cancel runCtx so proc.Stop
			// returns nil and Run must surface drainErr via cmp.Or.
			close(w.selfExit)
			synctest.Wait()

			runCancel()
			synctest.Wait()
			if err := <-runDone; !errors.Is(err, context.Canceled) {
				t.Fatalf("Run() = %v, want context.Canceled", err)
			}
		})
	})
}
