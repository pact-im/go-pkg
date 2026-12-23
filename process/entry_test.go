package process

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestEntryStateString(t *testing.T) {
	cases := []struct {
		state EntryState
		want  string
	}{
		{EntryAbsent, "absent"},
		{EntryStopped, "stopped"},
		{EntryStarting, "starting"},
		{EntryRunning, "running"},
		{EntryStopping, "stopping"},
		{EntryState(99), "process.EntryState(99)"},
	}
	for _, tc := range cases {
		if got := tc.state.String(); got != tc.want {
			t.Errorf("EntryState(%d).String() = %q, want %q", tc.state, got, tc.want)
		}
	}
}

func TestEntryLifecycleAndLookup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]
		stop := startTable(t, &tbl)
		defer func() {
			if err := stop(); err != nil {
				t.Errorf("Run() = %v", err)
			}
		}()

		// Absent key lookups.
		if _, err := tbl.Get("a"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get(absent) = %v, want ErrNotFound", err)
		}
		if _, _, err := tbl.Acquire("a"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Acquire(absent) = %v, want ErrNotFound", err)
		}
		if err := tbl.Stop(t.Context(), "a"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Stop(absent) = %v, want ErrNotFound", err)
		}
		// Remove on absent is idempotent.
		if err := tbl.Remove(t.Context(), "a"); err != nil {
			t.Fatalf("Remove(absent) = %v, want nil", err)
		}

		// PutStopped -> idempotent PutStopped -> lookup returns ErrNotRunning.
		if err := tbl.Edit(t.Context(), "a", func(_ context.Context, e *Entry[*testWorker]) error {
			if e.State() != EntryAbsent {
				t.Fatalf("State() = %v, want EntryAbsent", e.State())
			}
			if v, ok := e.Value(); ok || v != nil {
				t.Fatalf("Value(absent) = (%v, %v), want (nil, false)", v, ok)
			}
			if err := e.PutStopped(); err != nil {
				return err
			}
			if err := e.PutStopped(); err != nil {
				return err
			}
			if e.State() != EntryStopped {
				t.Fatalf("State() = %v, want EntryStopped", e.State())
			}
			return nil
		}); err != nil {
			t.Fatalf("Edit(PutStopped) = %v", err)
		}
		if got := tbl.Len(); got != 1 {
			t.Fatalf("Len() = %d, want 1", got)
		}
		if _, err := tbl.Get("a"); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("Get(stopped) = %v, want ErrNotRunning", err)
		}
		if _, _, err := tbl.Acquire("a"); !errors.Is(err, ErrNotRunning) {
			t.Fatalf("Acquire(stopped) = %v, want ErrNotRunning", err)
		}
		// Stop on stopped is idempotent.
		if err := tbl.Stop(t.Context(), "a"); err != nil {
			t.Fatalf("Stop(stopped) = %v, want nil", err)
		}

		// Start via EditResult[int] generic method.
		w1 := newTestWorker(42)
		gotID, err := tbl.EditResult(t.Context(), "a", func(ctx context.Context, e *Entry[*testWorker]) (int, error) {
			if err := e.Start(ctx, w1); err != nil {
				return 0, err
			}
			if err := e.PutStopped(); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("PutStopped(running) = %v, want ErrInvalidState", err)
			}
			if err := e.Start(ctx, newTestWorker(99)); !errors.Is(err, ErrInvalidState) {
				t.Fatalf("Start(running) = %v, want ErrInvalidState", err)
			}
			v, ok := e.Value()
			if !ok || v != w1 {
				t.Fatalf("Value(running) = (%v, %v), want (%v, true)", v, ok, w1)
			}
			if e.Context() == nil {
				t.Fatal("Context() is nil")
			}
			return v.id, nil
		})
		if err != nil || gotID != 42 {
			t.Fatalf("EditResult(Start) = (%d, %v), want (42, nil)", gotID, err)
		}

		// Get, Use, and UseResult[int] on running entry.
		gotW, err := tbl.Get("a")
		if err != nil || gotW != w1 {
			t.Fatalf("Get(running) = (%v, %v), want (%v, nil)", gotW, err, w1)
		}
		var visitedID int
		if err := tbl.Use("a", func(w *testWorker) error {
			visitedID = w.id
			return nil
		}); err != nil || visitedID != 42 {
			t.Fatalf("Use(running) = (id=%d, err=%v), want (42, nil)", visitedID, err)
		}
		usedID, err := tbl.UseResult("a", func(w *testWorker) (int, error) {
			return w.id + 1, nil
		})
		if err != nil || usedID != 43 {
			t.Fatalf("UseResult(running) = (%d, %v), want (43, nil)", usedID, err)
		}

		// Stop drops value and leaves EntryStopped.
		if err := tbl.Stop(t.Context(), "a"); err != nil {
			t.Fatalf("Stop(running) = %v", err)
		}
		if got := tbl.State("a"); got != EntryStopped {
			t.Fatalf("State(after Stop) = %v, want EntryStopped", got)
		}
		if err := tbl.Edit(t.Context(), "a", func(_ context.Context, e *Entry[*testWorker]) error {
			if v, ok := e.Value(); ok || v != nil {
				t.Fatalf("Value(after Stop) = (%v, %v), want (nil, false)", v, ok)
			}
			return nil
		}); err != nil {
			t.Fatalf("Edit(check stopped) = %v", err)
		}

		// Remove on stopped transitions to EntryAbsent and updates Len.
		if err := tbl.Remove(t.Context(), "a"); err != nil {
			t.Fatalf("Remove(stopped) = %v", err)
		}
		if got := tbl.State("a"); got != EntryAbsent {
			t.Fatalf("State(after Remove) = %v, want EntryAbsent", got)
		}
		if got := tbl.Len(); got != 0 {
			t.Fatalf("Len(after Remove) = %d, want 0", got)
		}
	})
}

func TestEntryStartFailureRollback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errFail := errors.New("boom")
		onExitCalls := 0
		tbl := Table[string, *testWorker]{
			OnExit: func(_ context.Context, _ string, _ *Entry[*testWorker], _ *testWorker, _ error) {
				onExitCalls++
			},
		}
		stop := startTable(t, &tbl)
		defer func() { _ = stop() }()

		// Failure from EntryAbsent restores EntryAbsent and Len == 0.
		w1 := newTestWorker(1)
		w1.startErr = errFail
		if err := tbl.Start(t.Context(), "a", w1); !errors.Is(err, errFail) {
			t.Fatalf("Start(from absent) = %v, want %v", err, errFail)
		}
		if got := tbl.State("a"); got != EntryAbsent {
			t.Fatalf("State(after absent fail) = %v, want EntryAbsent", got)
		}
		if got := tbl.Len(); got != 0 {
			t.Fatalf("Len(after absent fail) = %d, want 0", got)
		}

		// Failure from EntryStopped restores EntryStopped and keeps Len == 1.
		if err := tbl.Edit(t.Context(), "b", func(_ context.Context, e *Entry[*testWorker]) error {
			return e.PutStopped()
		}); err != nil {
			t.Fatalf("PutStopped: %v", err)
		}
		w2 := newTestWorker(2)
		w2.startErr = errFail
		if err := tbl.Start(t.Context(), "b", w2); !errors.Is(err, errFail) {
			t.Fatalf("Start(from stopped) = %v, want %v", err, errFail)
		}
		if got := tbl.State("b"); got != EntryStopped {
			t.Fatalf("State(after stopped fail) = %v, want EntryStopped", got)
		}
		if got := tbl.Len(); got != 1 {
			t.Fatalf("Len(after stopped fail) = %d, want 1", got)
		}
		if onExitCalls != 0 {
			t.Fatalf("OnExit called %d times on start failure, want 0", onExitCalls)
		}
	})
}

func TestEntryEditWaitCancelAndPanicCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]
		stop := startTable(t, &tbl)
		defer func() { _ = stop() }()

		// Waiter canceled by ctx cleans up ghost slot.
		inEdit := make(chan struct{})
		releaseEdit := make(chan struct{})
		edit1Done := make(chan error, 1)
		go func() {
			edit1Done <- tbl.Edit(t.Context(), "k", func(_ context.Context, _ *Entry[*testWorker]) error {
				close(inEdit)
				<-releaseEdit
				return nil
			})
		}()
		<-inEdit
		synctest.Wait()

		// Absent placeholder must not be counted in Len or All.
		if got := tbl.Len(); got != 0 {
			t.Fatalf("Len(placeholder) = %d, want 0", got)
		}
		for range tbl.All() {
			t.Fatal("All() yielded absent placeholder")
		}

		waitCtx, waitCancel := context.WithCancel(t.Context())
		edit2Done := make(chan error, 1)
		go func() {
			edit2Done <- tbl.Edit(waitCtx, "k", func(_ context.Context, _ *Entry[*testWorker]) error { return nil })
		}()
		synctest.Wait()

		waitCancel()
		synctest.Wait()
		if err := <-edit2Done; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Edit() = %v, want context.Canceled", err)
		}

		close(releaseEdit)
		synctest.Wait()
		if err := <-edit1Done; err != nil {
			t.Fatalf("edit1 = %v", err)
		}

		// Panic inside Edit releases lock and activeOps cleanly.
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Fatal("expected panic from Edit")
				}
			}()
			_ = tbl.Edit(t.Context(), "k", func(_ context.Context, _ *Entry[*testWorker]) error {
				panic("boom")
			})
		}()

		// Subsequent Edit on same key succeeds immediately (no deadlock).
		if err := tbl.Start(t.Context(), "k", newTestWorker(1)); err != nil {
			t.Fatalf("Start(after panic) = %v", err)
		}
	})
}

func TestEntryUseAfterReturnPanics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]
		stop := startTable(t, &tbl)
		defer func() { _ = stop() }()

		var leaked *Entry[*testWorker]
		if err := tbl.Edit(t.Context(), "k", func(_ context.Context, e *Entry[*testWorker]) error {
			leaked = e
			return nil
		}); err != nil {
			t.Fatalf("Edit() = %v", err)
		}

		calls := []struct {
			name string
			fn   func()
		}{
			{"State", func() { _ = leaked.State() }},
			{"Value", func() { _, _ = leaked.Value() }},
			{"Context", func() { _ = leaked.Context() }},
			{"Closing", func() { _ = leaked.Closing() }},
			{"PutStopped", func() { _ = leaked.PutStopped() }},
			{"Start", func() { _ = leaked.Start(t.Context(), newTestWorker(1)) }},
			{"Stop", func() { _ = leaked.Stop(t.Context()) }},
			{"Remove", func() { _ = leaked.Remove(t.Context()) }},
		}
		for _, tc := range calls {
			func() {
				defer func() {
					if r := recover(); r == nil {
						t.Fatalf("leaked Entry.%s did not panic", tc.name)
					}
				}()
				tc.fn()
			}()
		}
	})
}

func TestEntryStopWhileStartingReturnsInvalidState(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var tbl Table[string, *testWorker]
		stop := startTable(t, &tbl)
		defer func() { _ = stop() }()

		w := newTestWorker(1)
		w.allowStart = make(chan struct{})

		err := tbl.Edit(t.Context(), "k", func(ctx context.Context, e *Entry[*testWorker]) error {
			startDone := make(chan error, 1)
			go func() { startDone <- e.Start(ctx, w) }()
			synctest.Wait()

			if got := e.Stop(ctx); !errors.Is(got, ErrInvalidState) {
				t.Errorf("Stop(while starting) = %v, want ErrInvalidState", got)
			}
			if got := e.Remove(ctx); !errors.Is(got, ErrInvalidState) {
				t.Errorf("Remove(while starting) = %v, want ErrInvalidState", got)
			}

			close(w.allowStart)
			return <-startDone
		})
		if err != nil {
			t.Fatalf("Edit() = %v, want nil", err)
		}
	})
}
