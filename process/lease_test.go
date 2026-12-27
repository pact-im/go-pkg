package process

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestLeaseDrainingAndABAIsolation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]
		stop := startTable(t, &tbl)
		defer func() { _ = stop() }()

		// Normal lease draining blocks Stop until idempotent release runs.
		w1 := newTestWorker(1)
		if err := tbl.Start(t.Context(), "k", w1); err != nil {
			t.Fatalf("Start(w1) = %v", err)
		}
		got, release1, err := tbl.Acquire("k")
		if err != nil || got != w1 {
			t.Fatalf("Acquire(w1) = (%v, %v)", got, err)
		}

		stopDone := make(chan error, 1)
		go func() { stopDone <- tbl.Stop(t.Context(), "k") }()
		synctest.Wait()

		if st := tbl.State("k"); st != EntryStopping {
			t.Fatalf("State(draining) = %v, want EntryStopping", st)
		}
		if _, err := tbl.Get("k"); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("Get(draining) = %v, want ErrNotRunning", err)
		}
		if _, _, err := tbl.Acquire("k"); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("Acquire(draining) = %v, want ErrNotRunning", err)
		}
		select {
		case err := <-stopDone:
			t.Fatalf("Stop returned %v while lease was still held", err)
		default:
		}

		release1()
		release1() // idempotent
		synctest.Wait()
		if err := <-stopDone; err != nil {
			t.Fatalf("Stop(w1) = %v", err)
		}

		// ABA isolation: stale lease from timed-out Stop must not corrupt new run.
		w2 := newTestWorker(2)
		if err := tbl.Start(t.Context(), "k", w2); err != nil {
			t.Fatalf("Start(w2) = %v", err)
		}
		_, staleRelease, err := tbl.Acquire("k")
		if err != nil {
			t.Fatalf("Acquire(w2) = %v", err)
		}

		shortCtx, shortCancel := context.WithCancel(t.Context())
		stop2Done := make(chan error, 1)
		go func() { stop2Done <- tbl.Stop(shortCtx, "k") }()
		synctest.Wait()
		shortCancel()
		synctest.Wait()

		if err := <-stop2Done; !errors.Is(err, context.Canceled) {
			t.Fatalf("Stop(timed out drain) = %v, want context.Canceled", err)
		}

		// Start generation 3 and acquire a fresh lease.
		w3 := newTestWorker(3)
		if err := tbl.Start(t.Context(), "k", w3); err != nil {
			t.Fatalf("Start(w3) = %v", err)
		}
		_, freshRelease, err := tbl.Acquire("k")
		if err != nil {
			t.Fatalf("Acquire(w3) = %v", err)
		}

		stop3Done := make(chan error, 1)
		go func() { stop3Done <- tbl.Stop(t.Context(), "k") }()
		synctest.Wait()

		// Releasing stale lease from gen 2 must not unblock gen 3’s Stop.
		staleRelease()
		synctest.Wait()
		select {
		case err := <-stop3Done:
			t.Fatalf("stale release from gen 2 unblocked gen 3 Stop (%v)", err)
		default:
		}

		freshRelease()
		synctest.Wait()
		if err := <-stop3Done; err != nil {
			t.Fatalf("Stop(w3) = %v", err)
		}
	})
}

func TestLeaseConcurrentUseAndZeroAllocs(t *testing.T) {
	t.Run("ConcurrentUseUnderReadLock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var tbl Table[string, *testWorker]
			stop := startTable(t, &tbl)
			defer func() { _ = stop() }()

			if err := tbl.Start(t.Context(), "k", newTestWorker(1)); err != nil {
				t.Fatalf("Start() = %v", err)
			}

			in1 := make(chan struct{})
			in2 := make(chan struct{})
			release := make(chan struct{})
			err1 := make(chan error, 1)
			err2 := make(chan error, 1)

			go func() {
				err1 <- tbl.Use("k", func(_ *testWorker) error {
					close(in1)
					<-release
					return nil
				})
			}()
			go func() {
				_, err := tbl.UseResult("k", func(w *testWorker) (int, error) {
					close(in2)
					<-release
					return w.id, nil
				})
				err2 <- err
			}()

			// Both callers enter Use concurrently without blocking each other.
			<-in1
			<-in2
			synctest.Wait()

			stopDone := make(chan error, 1)
			go func() { stopDone <- tbl.Stop(t.Context(), "k") }()
			synctest.Wait()

			select {
			case err := <-stopDone:
				t.Fatalf("Stop returned %v while concurrent Use leases were held", err)
			default:
			}

			close(release)
			synctest.Wait()
			if err := <-err1; err != nil {
				t.Fatalf("Use() = %v", err)
			}
			if err := <-err2; err != nil {
				t.Fatalf("UseResult() = %v", err)
			}
			if err := <-stopDone; err != nil {
				t.Fatalf("Stop() = %v", err)
			}
		})
	})

	t.Run("ZeroAllocs", func(t *testing.T) {
		const runs = 50

		var tbl Table[string, Runner]
		opened := make(chan struct{})
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- tbl.Run(t.Context(), func(_ context.Context) error {
				close(opened)
				<-release
				return nil
			})
		}()
		<-opened

		if err := tbl.Start(t.Context(), "k", Nop()); err != nil {
			t.Fatalf("Start() = %v", err)
		}

		useFn := func(_ Runner) error { return nil }
		useResFn := func(_ Runner) (int, error) { return 7, nil }

		if allocs := testing.AllocsPerRun(runs, func() {
			if err := tbl.Use("k", useFn); err != nil {
				t.Fatalf("Use() = %v", err)
			}
		}); allocs != 0 {
			t.Fatalf("Use allocs/op = %v, want 0", allocs)
		}
		if allocs := testing.AllocsPerRun(runs, func() {
			if v, err := tbl.UseResult("k", useResFn); err != nil || v != 7 {
				t.Fatalf("UseResult() = (%d, %v), want (7, nil)", v, err)
			}
		}); allocs != 0 {
			t.Fatalf("UseResult allocs/op = %v, want 0", allocs)
		}

		close(release)
		if err := <-done; err != nil {
			t.Fatalf("Run() = %v", err)
		}
	})

	t.Run("ActiveRunDrainClosesOnFinalRelease", func(t *testing.T) {
		run := &activeRun[Runner]{proc: New(t.Context(), Nop()), inst: Nop()}
		_ = run.rundown.Acquire()
		run.rundown.Close()
		done := run.rundown.Done()
		select {
		case <-done:
			t.Fatal("drained closed while lease still held")
		default:
		}
		run.rundown.Release()
		select {
		case <-done:
		default:
			t.Fatal("drained not closed after final release")
		}
	})
}
