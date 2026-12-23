package main

import (
	"context"
	"errors"
	"iter"
	"maps"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

func startManager(t *testing.T, store Store) (*Manager, func()) {
	t.Helper()

	mgr := NewManager(store)
	opened := make(chan struct{})
	release := make(chan struct{})
	runDone := make(chan error, 1)

	go func() {
		runDone <- mgr.Run(t.Context(), func(_ context.Context) error {
			close(opened)
			<-release
			return nil
		})
	}()
	<-opened
	synctest.Wait()

	stop := func() {
		close(release)
		synctest.Wait()
		if err := <-runDone; err != nil {
			t.Errorf("Manager.Run() = %v, want nil", err)
		}
	}
	return mgr, stop
}

type faultStore struct {
	Store

	listFn    func(ctx context.Context) iter.Seq2[WorkerRecord, error]
	createFn  func(ctx context.Context, id string, cfg WorkerConfig) error
	suspendFn func(ctx context.Context, id string) error
	resumeFn  func(ctx context.Context, id string) (WorkerConfig, error)
	deleteFn  func(ctx context.Context, id string) error
}

func (f *faultStore) List(ctx context.Context) iter.Seq2[WorkerRecord, error] {
	if f.listFn != nil {
		return f.listFn(ctx)
	}
	return f.Store.List(ctx)
}

func (f *faultStore) Create(ctx context.Context, id string, cfg WorkerConfig) error {
	if f.createFn != nil {
		return f.createFn(ctx, id, cfg)
	}
	return f.Store.Create(ctx, id, cfg)
}

func (f *faultStore) Suspend(ctx context.Context, id string) error {
	if f.suspendFn != nil {
		return f.suspendFn(ctx, id)
	}
	return f.Store.Suspend(ctx, id)
}

func (f *faultStore) Resume(ctx context.Context, id string) (WorkerConfig, error) {
	if f.resumeFn != nil {
		return f.resumeFn(ctx, id)
	}
	return f.Store.Resume(ctx, id)
}

func (f *faultStore) Delete(ctx context.Context, id string) error {
	if f.deleteFn != nil {
		return f.deleteFn(ctx, id)
	}
	return f.Store.Delete(ctx, id)
}

func TestManagerRestartHydratesStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := new(MemoryStore)

		mgr1, stop1 := startManager(t, store)
		if _, err := mgr1.Create(t.Context(), "active", WorkerConfig{Prefix: "a"}); err != nil {
			t.Fatalf("Create(active): %v", err)
		}
		if _, err := mgr1.Create(t.Context(), "paused", WorkerConfig{Prefix: "p"}); err != nil {
			t.Fatalf("Create(paused): %v", err)
		}
		if err := mgr1.Suspend(t.Context(), "paused"); err != nil {
			t.Fatalf("Suspend(paused): %v", err)
		}
		stop1()

		mgr2, stop2 := startManager(t, store)
		defer stop2()

		wantSnap := map[string]string{
			"active": "running",
			"paused": "stopped",
		}
		if got := mgr2.Snapshot(); !maps.Equal(got, wantSnap) {
			t.Fatalf("Snapshot after restart = %v, want %v", got, wantSnap)
		}

		res, err := mgr2.Submit(t.Context(), "active", "hello")
		if err != nil || res.Result != "a:hello" || res.Handled != 1 {
			t.Fatalf("Submit(active) = (%+v, %v), want ({Result:a:hello Handled:1}, nil)", res, err)
		}

		if err := mgr2.Resume(t.Context(), "paused"); err != nil {
			t.Fatalf("Resume(paused): %v", err)
		}
		res, err = mgr2.Submit(t.Context(), "paused", "world")
		if err != nil || res.Result != "p:world" || res.Handled != 1 {
			t.Fatalf("Submit(paused) = (%+v, %v), want ({Result:p:world Handled:1}, nil)", res, err)
		}
	})
}

func TestManagerResumeAfterTransientExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := new(MemoryStore)
		mgr, stop := startManager(t, store)
		defer stop()

		if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "ok"}); err != nil {
			t.Fatalf("Create: %v", err)
		}
		if err := mgr.Fail("w1", errors.New("transient")); err != nil {
			t.Fatalf("Fail: %v", err)
		}
		synctest.Wait()

		if got := mgr.Snapshot(); !maps.Equal(got, map[string]string{"w1": "stopped"}) {
			t.Fatalf("Snapshot after transient exit = %v, want w1=stopped", got)
		}
		if err := mgr.Resume(t.Context(), "w1"); err != nil {
			t.Fatalf("Resume after transient exit: %v", err)
		}
		res, err := mgr.Submit(t.Context(), "w1", "again")
		if err != nil || res.Result != "ok:again" || res.Handled != 1 {
			t.Fatalf("Submit after resume = (%+v, %v), want ({Result:ok:again Handled:1}, nil)", res, err)
		}
	})
}

func TestManagerStoreErrorsAndRollback(t *testing.T) {
	errStore := errors.New("store unavailable")

	t.Run("LoadListError", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fs := &faultStore{
				Store: new(MemoryStore),
				listFn: func(context.Context) iter.Seq2[WorkerRecord, error] {
					return func(yield func(WorkerRecord, error) bool) {
						yield(WorkerRecord{}, errStore)
					}
				},
			}
			mgr := NewManager(fs)
			err := mgr.Run(t.Context(), func(context.Context) error {
				t.Fatal("callback should not be called on load error")
				return nil
			})
			if !errors.Is(err, errStore) {
				t.Fatalf("Run() = %v, want %v", err, errStore)
			}
		})
	})

	t.Run("LoadDuplicateEntryFailsRun", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fs := &faultStore{
				Store: new(MemoryStore),
				listFn: func(context.Context) iter.Seq2[WorkerRecord, error] {
					return func(yield func(WorkerRecord, error) bool) {
						if !yield(WorkerRecord{ID: "dup", Config: WorkerConfig{Prefix: "a"}}, nil) {
							return
						}
						yield(WorkerRecord{ID: "dup", Config: WorkerConfig{Prefix: "b"}}, nil)
					}
				},
			}
			mgr := NewManager(fs)
			err := mgr.Run(t.Context(), func(context.Context) error {
				t.Fatal("callback should not be called on duplicate start error")
				return nil
			})
			if !errors.Is(err, process.ErrInvalidState) {
				t.Fatalf("Run() = %v, want ErrInvalidState", err)
			}
		})
	})

	t.Run("CreateStoreErrorLeavesAbsent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fs := &faultStore{
				Store: new(MemoryStore),
				createFn: func(context.Context, string, WorkerConfig) error {
					return errStore
				},
			}
			mgr, stop := startManager(t, fs)
			defer stop()

			if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "p"}); !errors.Is(err, errStore) {
				t.Fatalf("Create() = %v, want %v", err, errStore)
			}
			if got := mgr.Snapshot(); len(got) != 0 {
				t.Fatalf("Snapshot() = %v, want empty", got)
			}
		})
	})

	t.Run("CreateStartFailureRollsBackStore", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := new(MemoryStore)
			ctx, cancel := context.WithCancel(t.Context())
			fs := &faultStore{
				Store: base,
				createFn: func(c context.Context, id string, cfg WorkerConfig) error {
					if err := base.Create(c, id, cfg); err != nil {
						return err
					}
					cancel()
					return nil
				},
			}
			mgr, stop := startManager(t, fs)
			defer stop()

			if _, err := mgr.Create(ctx, "w1", WorkerConfig{Prefix: "p"}); !errors.Is(err, context.Canceled) {
				t.Fatalf("Create() = %v, want context.Canceled", err)
			}
			if got := mgr.Snapshot(); len(got) != 0 {
				t.Fatalf("Snapshot() = %v, want empty", got)
			}
			if _, err := base.Resume(t.Context(), "w1"); !errors.Is(err, process.ErrNotFound) {
				t.Fatalf("store still contains rolled-back record: Resume() = %v, want ErrNotFound", err)
			}
		})
	})

	t.Run("SuspendStoreErrorIsRetryable", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := new(MemoryStore)
			failOnce := true
			fs := &faultStore{
				Store: base,
				suspendFn: func(ctx context.Context, id string) error {
					if failOnce {
						failOnce = false
						return errStore
					}
					return base.Suspend(ctx, id)
				},
			}
			mgr, stop := startManager(t, fs)
			defer stop()

			if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "p"}); err != nil {
				t.Fatalf("Create: %v", err)
			}
			if err := mgr.Suspend(t.Context(), "w1"); !errors.Is(err, errStore) {
				t.Fatalf("first Suspend() = %v, want %v", err, errStore)
			}
			if err := mgr.Suspend(t.Context(), "w1"); err != nil {
				t.Fatalf("retry Suspend() = %v, want nil", err)
			}
		})
	})

	t.Run("ResumeStoreErrorLeavesStopped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := new(MemoryStore)
			fs := &faultStore{
				Store: base,
				resumeFn: func(context.Context, string) (WorkerConfig, error) {
					return WorkerConfig{}, errStore
				},
			}
			mgr, stop := startManager(t, fs)
			defer stop()

			if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "p"}); err != nil {
				t.Fatalf("Create: %v", err)
			}
			if err := mgr.Suspend(t.Context(), "w1"); err != nil {
				t.Fatalf("Suspend: %v", err)
			}
			if err := mgr.Resume(t.Context(), "w1"); !errors.Is(err, errStore) {
				t.Fatalf("Resume() = %v, want %v", err, errStore)
			}
			if got := mgr.Snapshot(); !maps.Equal(got, map[string]string{"w1": "stopped"}) {
				t.Fatalf("Snapshot() = %v, want w1=stopped", got)
			}
		})
	})

	t.Run("DeleteStoreErrorKeepsEntryUntilRetry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := new(MemoryStore)
			failOnce := true
			fs := &faultStore{
				Store: base,
				deleteFn: func(ctx context.Context, id string) error {
					if failOnce {
						failOnce = false
						return errStore
					}
					return base.Delete(ctx, id)
				},
			}
			mgr, stop := startManager(t, fs)
			defer stop()

			if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "p"}); err != nil {
				t.Fatalf("Create: %v", err)
			}
			if err := mgr.Delete(t.Context(), "w1"); !errors.Is(err, errStore) {
				t.Fatalf("first Delete() = %v, want %v", err, errStore)
			}
			if got := mgr.Snapshot(); !maps.Equal(got, map[string]string{"w1": "stopped"}) {
				t.Fatalf("Snapshot() = %v, want w1=stopped", got)
			}
			if err := mgr.Delete(t.Context(), "w1"); err != nil {
				t.Fatalf("retry Delete() = %v, want nil", err)
			}
			if got := mgr.Snapshot(); len(got) != 0 {
				t.Fatalf("Snapshot() = %v, want empty", got)
			}
		})
	})

	t.Run("DeleteStopErrorAbortsBeforeStoreDelete", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			base := new(MemoryStore)
			mgr, stop := startManager(t, base)
			defer stop()

			if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "p"}); err != nil {
				t.Fatalf("Create: %v", err)
			}
			w, release, err := mgr.table.Acquire("w1")
			if err != nil {
				t.Fatalf("Acquire: %v", err)
			}

			delErrCh := make(chan error, 1)
			go func() {
				delErrCh <- mgr.Delete(t.Context(), "w1")
			}()
			synctest.Wait()

			stopErr := errors.New("worker stop failed")
			w.Fail(stopErr)
			synctest.Wait()
			release()

			if err := <-delErrCh; !errors.Is(err, stopErr) {
				t.Fatalf("Delete() = %v, want %v", err, stopErr)
			}
			if got := mgr.Snapshot(); !maps.Equal(got, map[string]string{"w1": "stopped"}) {
				t.Fatalf("Snapshot() = %v, want w1=stopped", got)
			}
			if err := mgr.Delete(t.Context(), "w1"); err != nil {
				t.Fatalf("retry Delete() = %v, want nil", err)
			}
		})
	})

	t.Run("FatalOnExitStoreDeleteErrorLeavesStopped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fs := &faultStore{
				Store: new(MemoryStore),
				deleteFn: func(context.Context, string) error {
					return errStore
				},
			}
			mgr, stop := startManager(t, fs)
			defer stop()

			if _, err := mgr.Create(t.Context(), "w1", WorkerConfig{Prefix: "p"}); err != nil {
				t.Fatalf("Create: %v", err)
			}
			if err := mgr.Fail("w1", ErrFatalExit); err != nil {
				t.Fatalf("Fail: %v", err)
			}
			synctest.Wait()

			if got := mgr.Snapshot(); !maps.Equal(got, map[string]string{"w1": "stopped"}) {
				t.Fatalf("Snapshot() = %v, want w1=stopped", got)
			}
		})
	})
}

func TestMemoryStore(t *testing.T) {
	store := new(MemoryStore)

	if err := store.Create(t.Context(), "b", WorkerConfig{Prefix: "2"}); err != nil {
		t.Fatalf("Create(b): %v", err)
	}
	if err := store.Create(t.Context(), "a", WorkerConfig{Prefix: "1"}); err != nil {
		t.Fatalf("Create(a): %v", err)
	}
	if err := store.Create(t.Context(), "a", WorkerConfig{Prefix: "dup"}); !errors.Is(err, process.ErrInvalidState) {
		t.Fatalf("duplicate Create() = %v, want ErrInvalidState", err)
	}
	if err := store.Suspend(t.Context(), "missing"); !errors.Is(err, process.ErrNotFound) {
		t.Fatalf("Suspend(missing) = %v, want ErrNotFound", err)
	}
	if _, err := store.Resume(t.Context(), "missing"); !errors.Is(err, process.ErrNotFound) {
		t.Fatalf("Resume(missing) = %v, want ErrNotFound", err)
	}

	var first string
	for rec, err := range store.List(t.Context()) {
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		first = rec.ID
		break
	}
	if first != "a" {
		t.Fatalf("first listed ID = %q, want a", first)
	}
}
