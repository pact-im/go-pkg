package batchtraces_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/batchtraces"
)

func TestBatcher_FlushAndDrain(t *testing.T) {
	var mu sync.Mutex
	var batches [][]traces.Record
	exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) error {
		mu.Lock()
		batches = append(batches, batch)
		mu.Unlock()
		return nil
	})

	b := batchtraces.NewBatcher(exp, batchtraces.Options{
		MaxBatch:      2,
		MaxExports:    4,
		FlushInterval: time.Hour,
	})

	// Records sent before Run starts are dropped without blocking.
	_ = b.Handle(t.Context(), traces.Record{Name: "early"})

	err := b.Run(t.Context(), func(ctx context.Context) error {
		// Concurrent Run is rejected.
		if err := b.Run(ctx, func(context.Context) error { return nil }); err == nil {
			t.Error("expected error from concurrent Run")
		}
		// Records with a canceled context are still accepted.
		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		for i := range 5 {
			_ = b.Handle(canceledCtx, traces.Record{Name: string(rune('a' + i))})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Records sent after Run stops are dropped without blocking.
	_ = b.Handle(t.Context(), traces.Record{Name: "late"})

	s := b.Stats()
	if s.Exported != 5 || s.Dropped != 2 || s.Failed != 0 {
		t.Fatalf("stats = %+v, want Exported=5 Dropped=2 Failed=0", s)
	}
	if len(batches) != 3 {
		t.Fatalf("batches = %d, want 3", len(batches))
	}
}

func TestBatcher_DropWhenExportsSaturated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		exp := batchtraces.ExporterFunc(func(_ context.Context, _ []traces.Record) error {
			close(started)
			<-release
			return nil
		})

		b := batchtraces.NewBatcher(exp, batchtraces.Options{
			MaxBatch:      2,
			MaxExports:    1,
			FlushInterval: time.Hour,
		})

		err := b.Run(t.Context(), func(ctx context.Context) error {
			// First batch occupies the single export slot.
			_ = b.Handle(ctx, traces.Record{Name: "a"})
			_ = b.Handle(ctx, traces.Record{Name: "b"})
			<-started

			// Second batch triggers flush while the slot is busy and is dropped.
			_ = b.Handle(ctx, traces.Record{Name: "c"})
			_ = b.Handle(ctx, traces.Record{Name: "d"})
			synctest.Wait()

			close(release)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		s := b.Stats()
		if s.Exported != 2 || s.Dropped != 2 || s.Failed != 0 {
			t.Fatalf("stats = %+v, want Exported=2 Dropped=2 Failed=0", s)
		}
	})
}

func TestBatcher_PeriodicFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		flushed := make(chan int, 1)
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) error {
			flushed <- len(batch)
			return nil
		})

		b := batchtraces.NewBatcher(exp, batchtraces.Options{
			MaxBatch:      10,
			FlushInterval: 5 * time.Second,
		})

		err := b.Run(t.Context(), func(ctx context.Context) error {
			_ = b.Handle(ctx, traces.Record{Name: "a"})
			_ = b.Handle(ctx, traces.Record{Name: "b"})
			time.Sleep(5 * time.Second)
			synctest.Wait()
			select {
			case n := <-flushed:
				if n != 2 {
					t.Errorf("flushed = %d, want 2", n)
				}
			default:
				t.Error("expected periodic flush after interval")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func TestBatcher_OnError(t *testing.T) {
	wantErr := errors.New("collector down")
	var gotErr error
	exp := batchtraces.ExporterFunc(func(context.Context, []traces.Record) error {
		return wantErr
	})

	b := batchtraces.NewBatcher(exp, batchtraces.Options{
		FlushInterval: time.Hour,
		OnError:       func(_ context.Context, err error) { gotErr = err },
	})
	_ = b.Run(t.Context(), func(ctx context.Context) error {
		_ = b.Handle(ctx, traces.Record{Name: "op"})
		return nil
	})

	if !errors.Is(gotErr, wantErr) {
		t.Fatalf("gotErr = %v, want %v", gotErr, wantErr)
	}
	if s := b.Stats(); s.Failed != 1 || s.Exported != 0 {
		t.Fatalf("stats = %+v", s)
	}
}

func TestPassthrough(t *testing.T) {
	var got []traces.Record
	exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) error {
		got = append(got, batch...)
		return nil
	})
	h := batchtraces.Passthrough(exp)
	if err := h.Handle(t.Context(), traces.Record{Name: "sync"}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "sync" {
		t.Fatalf("got = %+v", got)
	}
}
