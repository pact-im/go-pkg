package batchtraces_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/batchtraces"
)

func TestBatcher_FlushAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var batches [][]traces.Record
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			mu.Lock()
			batches = append(batches, slices.Clone(batch))
			mu.Unlock()
			return len(batch), nil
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
				if i%2 == 1 {
					// Wait for each dispatched batch export to complete before
					// acquiring the next buffer so freelist reuse is deterministic.
					synctest.Wait()
				}
			}
			synctest.Wait()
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
	})
}

func TestBatcher_DropWhenExportsSaturated(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			close(started)
			<-release
			return len(batch), nil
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
			// Wait for the released export to complete before shutdown
			// transitions b.state out of stateRunning.
			synctest.Wait()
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
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			flushed <- len(batch)
			return len(batch), nil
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
	synctest.Test(t, func(t *testing.T) {
		wantErr := errors.New("collector down")
		var gotErr error
		exp := batchtraces.ExporterFunc(func(context.Context, []traces.Record) (int, error) {
			return 0, wantErr
		})

		b := batchtraces.NewBatcher(exp, batchtraces.Options{
			FlushInterval: time.Hour,
			OnError:       func(_ context.Context, err error) { gotErr = err },
		})
		_ = b.Run(t.Context(), func(ctx context.Context) error {
			_ = b.Handle(ctx, traces.Record{Name: "op"})
			synctest.Wait()
			return nil
		})

		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("gotErr = %v, want %v", gotErr, wantErr)
		}
		if s := b.Stats(); s.Failed != 1 || s.Exported != 0 {
			t.Fatalf("stats = %+v", s)
		}
	})
}

func TestBatcher_PartialSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		partialErr := errors.New("partial: 2 rejected")
		var gotErr error
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			return len(batch) - 2, partialErr
		})

		b := batchtraces.NewBatcher(exp, batchtraces.Options{
			FlushInterval: time.Hour,
			OnError:       func(_ context.Context, err error) { gotErr = err },
		})
		_ = b.Run(t.Context(), func(ctx context.Context) error {
			for range 5 {
				_ = b.Handle(ctx, traces.Record{Name: "op"})
			}
			synctest.Wait()
			return nil
		})

		if !errors.Is(gotErr, partialErr) {
			t.Fatalf("gotErr = %v, want %v", gotErr, partialErr)
		}
		if s := b.Stats(); s.Exported != 3 || s.Failed != 2 || s.Dropped != 0 {
			t.Fatalf("stats = %+v, want Exported=3 Failed=2 Dropped=0", s)
		}
	})
}

func TestPassthrough(t *testing.T) {
	var got []traces.Record
	exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
		got = append(got, batch...)
		return len(batch), nil
	})
	h := batchtraces.Passthrough(exp)
	if err := h.Handle(t.Context(), traces.Record{Name: "sync"}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "sync" {
		t.Fatalf("got = %+v", got)
	}
}

func TestNilExporterPanics(t *testing.T) {
	t.Run("NewBatcher", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil Exporter")
			}
		}()
		batchtraces.NewBatcher(nil, batchtraces.Options{})
	})

	t.Run("Passthrough", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil Exporter")
			}
		}()
		batchtraces.Passthrough(nil)
	})
}

func TestBatcher_DrainInvariantsAndConsecutiveRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var active atomic.Int32
		var maxActive atomic.Int32
		var call atomic.Int32
		export1Started := make(chan struct{})
		release1 := make(chan struct{})

		var b *batchtraces.Batcher
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer active.Add(-1)

			if call.Add(1) == 1 {
				close(export1Started)
				<-release1
			}
			// Re-entrant Stats call from inside Exporter must not deadlock.
			_ = b.Stats()
			return len(batch), nil
		})

		b = batchtraces.NewBatcher(exp, batchtraces.Options{
			MaxBatch:      2,
			MaxExports:    1,
			FlushInterval: time.Hour,
		})

		runDone := make(chan error, 1)
		go func() {
			runDone <- b.Run(t.Context(), func(ctx context.Context) error {
				// Saturate the single export slot with [a, b].
				_ = b.Handle(ctx, traces.Record{Name: "a"})
				_ = b.Handle(ctx, traces.Record{Name: "b"})
				<-export1Started

				// Buffer tail [c], then return from callback to enter stateDraining.
				_ = b.Handle(ctx, traces.Record{Name: "c"})
				return nil
			})
		}()

		// Wait until Run is durably blocked on s.sem waiting to export tail [c].
		synctest.Wait()

		// Concurrent Run during stateDraining must be rejected.
		if err := b.Run(t.Context(), func(context.Context) error { return nil }); err == nil {
			t.Fatal("expected error from Run during stateDraining")
		}
		// Handle during stateDraining must drop immediately without blocking.
		_ = b.Handle(t.Context(), traces.Record{Name: "during-drain"})

		close(release1)
		if err := <-runDone; err != nil {
			t.Fatalf("first Run failed: %v", err)
		}
		if got := maxActive.Load(); got != 1 {
			t.Fatalf("max concurrent exports = %d, want 1", got)
		}

		// Consecutive Run after stateStopped must succeed.
		if err := b.Run(t.Context(), func(ctx context.Context) error {
			_ = b.Handle(ctx, traces.Record{Name: "second-run"})
			return nil
		}); err != nil {
			t.Fatalf("second Run failed: %v", err)
		}

		s := b.Stats()
		if s.Exported != 4 || s.Dropped != 1 || s.Failed != 0 {
			t.Fatalf("stats = %+v, want Exported=4 Dropped=1 Failed=0", s)
		}
	})
}

func TestBatcher_BufferLifecycle(t *testing.T) {
	type batchMeta struct {
		ptr *traces.Record
		len int
		cap int
	}

	t.Run("steady reuse, remainder no-thrashing, shrink after spike, and complete idle eviction", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var mu sync.Mutex
			var seen []batchMeta
			exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
				mu.Lock()
				seen = append(seen, batchMeta{
					ptr: unsafe.SliceData(batch),
					len: len(batch),
					cap: cap(batch),
				})
				mu.Unlock()
				return len(batch), nil
			})

			b := batchtraces.NewBatcher(exp, batchtraces.Options{
				MaxBatch:      128,
				MaxExports:    4,
				FlushInterval: 5 * time.Second,
			})

			err := b.Run(t.Context(), func(ctx context.Context) error {
				// 1. Full batch (128) grows 32 -> 64 -> 128 and returns cap-128 buffer.
				for range 128 {
					_ = b.Handle(ctx, traces.Record{Name: "full"})
				}
				synctest.Wait()

				// 2. Remainder flush (5 spans on timer) within same interval must NOT
				// drop the cap-128 buffer because curPeak == 128 -> prevPeak == 128.
				for range 5 {
					_ = b.Handle(ctx, traces.Record{Name: "rem"})
				}
				time.Sleep(5 * time.Second)
				synctest.Wait()

				// 3. Next full batch reuses the exact same cap-128 backing array (0 allocs).
				for range 128 {
					_ = b.Handle(ctx, traces.Record{Name: "full2"})
				}
				synctest.Wait()

				// 4. Traffic drops to quiet (3 spans/interval):
				// First quiet tick rotates prevPeak from 128 -> 3 and dispatches cap-128
				// buffer, which sees peak=3 <= 128/4 and is dropped on return.
				time.Sleep(5 * time.Second) // rotate prevPeak -> 128 from full2, curPeak -> 0
				synctest.Wait()
				for range 3 {
					_ = b.Handle(ctx, traces.Record{Name: "quiet1"})
				}
				time.Sleep(5 * time.Second) // dispatches 3 spans in cap-128 buffer -> dropped
				synctest.Wait()

				// Next quiet batch allocates a small cap-32 buffer and reuses it.
				for range 3 {
					_ = b.Handle(ctx, traces.Record{Name: "quiet2"})
				}
				time.Sleep(5 * time.Second)
				synctest.Wait()

				for range 3 {
					_ = b.Handle(ctx, traces.Record{Name: "quiet3"})
				}
				time.Sleep(5 * time.Second)
				synctest.Wait()

				// 5. Complete idle for 2 full intervals evicts all cached buffers.
				time.Sleep(10 * time.Second)
				synctest.Wait()

				for range 3 {
					_ = b.Handle(ctx, traces.Record{Name: "after-idle"})
				}
				time.Sleep(5 * time.Second)
				synctest.Wait()
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			if len(seen) != 7 {
				t.Fatalf("seen %d batches, want 7: %+v", len(seen), seen)
			}
			// Batch 0 (full 128), Batch 1 (rem 5), Batch 2 (full2 128) share one cap-128 buffer.
			if seen[0].cap != 128 || seen[1].cap != 128 || seen[2].cap != 128 {
				t.Fatalf("expected cap=128 without thrashing: %+v", seen[:3])
			}
			if seen[0].ptr != seen[1].ptr || seen[1].ptr != seen[2].ptr {
				t.Fatalf("expected buffer reuse across full+rem+full2: %+v", seen[:3])
			}
			// Batch 3 (quiet1) still used cap-128 and dropped it on return; Batch 4 (quiet2)
			// shrank to minBatchCap=32 and Batch 5 (quiet3) reused that exact cap-32 buffer.
			if seen[3].cap != 128 {
				t.Fatalf("quiet1 cap = %d, want 128", seen[3].cap)
			}
			if seen[4].cap != 32 || seen[5].cap != 32 || seen[4].ptr != seen[5].ptr {
				t.Fatalf("expected shrink to cap=32 and steady reuse: quiet2=%+v quiet3=%+v", seen[4], seen[5])
			}
			// Batch 6 (after-idle) got a freshly allocated cap-32 buffer after idle eviction.
			if seen[6].cap != 32 || seen[6].ptr == seen[5].ptr {
				t.Fatalf("expected fresh buffer after complete idle eviction: quiet3=%+v afterIdle=%+v", seen[5], seen[6])
			}
		})
	})

	t.Run("concurrent burst buffers evicted on idle without LIFO starvation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			started := make(chan struct{}, 2)
			release := make(chan struct{})
			var block atomic.Bool
			block.Store(true)

			var mu sync.Mutex
			var seen []batchMeta
			exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
				mu.Lock()
				seen = append(seen, batchMeta{
					ptr: unsafe.SliceData(batch),
					len: len(batch),
					cap: cap(batch),
				})
				mu.Unlock()
				if block.Load() {
					started <- struct{}{}
					<-release
				}
				return len(batch), nil
			})

			b := batchtraces.NewBatcher(exp, batchtraces.Options{
				MaxBatch:      64,
				MaxExports:    2,
				FlushInterval: 5 * time.Second,
			})

			err := b.Run(t.Context(), func(ctx context.Context) error {
				// Launch 2 concurrent full exports -> 2 cap-64 buffers allocated.
				for range 128 {
					_ = b.Handle(ctx, traces.Record{Name: "burst"})
				}
				<-started
				<-started
				block.Store(false)
				close(release)
				synctest.Wait()

				// Tick 1 sets minFree=2; then only 1 buffer is used per interval so
				// minFree drops to 1 and Tick 2 evicts the unused bottom buffer.
				time.Sleep(5 * time.Second)
				synctest.Wait()

				for range 64 {
					_ = b.Handle(ctx, traces.Record{Name: "single1"})
				}
				synctest.Wait()
				time.Sleep(5 * time.Second)
				synctest.Wait()

				// After eviction of the cold bottom buffer, a new 2-concurrent burst
				// allocates a fresh second buffer rather than reusing the evicted one.
				block.Store(true)
				release = make(chan struct{})
				for range 128 {
					_ = b.Handle(ctx, traces.Record{Name: "burst2"})
				}
				<-started
				<-started
				block.Store(false)
				close(release)
				synctest.Wait()
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			if len(seen) != 5 {
				t.Fatalf("seen %d batches, want 5: %+v", len(seen), seen)
			}
			// burst2 reused the 1 hot buffer (seen[2].ptr) and allocated 1 fresh buffer
			// distinct from the evicted cold buffer.
			evicted := seen[0].ptr
			if evicted == seen[2].ptr {
				evicted = seen[1].ptr
			}
			if seen[3].ptr == evicted || seen[4].ptr == evicted {
				t.Fatalf("expected cold bottom buffer %p to be evicted, got burst2=%+v", evicted, seen[3:5])
			}
		})
	})

	t.Run("saturation drop buffer released on idle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			var block atomic.Bool
			block.Store(true)

			var mu sync.Mutex
			var seen []batchMeta
			exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
				mu.Lock()
				seen = append(seen, batchMeta{
					ptr: unsafe.SliceData(batch),
					len: len(batch),
					cap: cap(batch),
				})
				mu.Unlock()
				if block.Swap(false) {
					started <- struct{}{}
					<-release
				}
				return len(batch), nil
			})

			b := batchtraces.NewBatcher(exp, batchtraces.Options{
				MaxBatch:      128,
				MaxExports:    1,
				FlushInterval: 5 * time.Second,
			})

			err := b.Run(t.Context(), func(ctx context.Context) error {
				for range 128 {
					_ = b.Handle(ctx, traces.Record{Name: "active"})
				}
				<-started
				// Saturate single slot: drops 128 spans and retains cap-128 b.batch in place.
				for range 128 {
					_ = b.Handle(ctx, traces.Record{Name: "dropped"})
				}
				close(release)
				synctest.Wait()

				// Two idle intervals release both b.batch and s.free.
				time.Sleep(10 * time.Second)
				synctest.Wait()

				_ = b.Handle(ctx, traces.Record{Name: "after-idle"})
				time.Sleep(5 * time.Second)
				synctest.Wait()
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(seen) != 2 || seen[1].cap != 32 {
				t.Fatalf("expected fresh cap=32 after saturation drop + idle, got %+v", seen)
			}
			if s := b.Stats(); s.Exported != 129 || s.Dropped != 128 {
				t.Fatalf("stats = %+v, want Exported=129 Dropped=128", s)
			}
		})
	})

	t.Run("tail export panic still joins in-flight exports and resets state", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			started1 := make(chan struct{})
			release1 := make(chan struct{})
			tailStarted := make(chan struct{})
			var asyncDone atomic.Bool

			exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
				if batch[0].Name == "tail" {
					close(tailStarted)
					panic("tail boom")
				}
				close(started1)
				<-release1
				asyncDone.Store(true)
				return len(batch), nil
			})

			b := batchtraces.NewBatcher(exp, batchtraces.Options{
				MaxBatch:      2,
				MaxExports:    2,
				FlushInterval: time.Hour,
			})

			go func() {
				<-tailStarted
				synctest.Wait()
				close(release1)
			}()

			var panicVal any
			func() {
				defer func() { panicVal = recover() }()
				_ = b.Run(t.Context(), func(ctx context.Context) error {
					_ = b.Handle(ctx, traces.Record{Name: "a"})
					_ = b.Handle(ctx, traces.Record{Name: "b"})
					<-started1
					_ = b.Handle(ctx, traces.Record{Name: "tail"})
					return nil
				})
			}()

			if panicVal != "tail boom" {
				t.Fatalf("panicVal = %v, want tail boom", panicVal)
			}
			if !asyncDone.Load() {
				t.Fatal("in-flight async export did not finish before Run unwound")
			}
			if s := b.Stats(); s.Exported != 2 || s.Failed != 1 || s.Dropped != 0 {
				t.Fatalf("stats after tail panic = %+v, want Exported=2 Failed=1 Dropped=0", s)
			}

			// State must be reset to stateStopped so a subsequent Run succeeds.
			if err := b.Run(t.Context(), func(context.Context) error { return nil }); err != nil {
				t.Fatalf("subsequent Run after tail panic failed: %v", err)
			}
		})
	})
}

func TestBatcher_DefaultsCallbackErrorAndClamp(t *testing.T) {
	t.Run("zero Options uses default 5s FlushInterval", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var exported atomic.Int64
			exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
				exported.Add(int64(len(batch)))
				return len(batch), nil
			})
			b := batchtraces.NewBatcher(exp, batchtraces.Options{})
			err := b.Run(t.Context(), func(ctx context.Context) error {
				_ = b.Handle(ctx, traces.Record{Name: "a"})
				time.Sleep(5 * time.Second)
				synctest.Wait()
				if exported.Load() != 1 {
					t.Fatalf("exported after default 5s interval = %d, want 1", exported.Load())
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	})

	t.Run("callback error drains tail and propagates error", func(t *testing.T) {
		wantErr := errors.New("callback boom")
		var drained int
		exp := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			drained += len(batch)
			return len(batch), nil
		})
		b := batchtraces.NewBatcher(exp, batchtraces.Options{
			MaxBatch:      16,
			FlushInterval: time.Hour,
		})
		err := b.Run(t.Context(), func(ctx context.Context) error {
			_ = b.Handle(ctx, traces.Record{Name: "tail"})
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("Run err = %v, want %v", err, wantErr)
		}
		if drained != 1 || b.Stats().Exported != 1 {
			t.Fatalf("drained=%d stats=%+v", drained, b.Stats())
		}
	})

	t.Run("out-of-range Export counts clamped and nil OnError safe", func(t *testing.T) {
		expLow := batchtraces.ExporterFunc(func(_ context.Context, _ []traces.Record) (int, error) {
			return -5, errors.New("fail")
		})
		bLow := batchtraces.NewBatcher(expLow, batchtraces.Options{FlushInterval: time.Hour})
		_ = bLow.Run(t.Context(), func(ctx context.Context) error {
			_ = bLow.Handle(ctx, traces.Record{Name: "a"})
			_ = bLow.Handle(ctx, traces.Record{Name: "b"})
			return nil
		})
		if got := bLow.Stats(); got.Exported != 0 || got.Failed != 2 {
			t.Fatalf("low clamp stats = %+v, want exported=0 failed=2", got)
		}

		expHigh := batchtraces.ExporterFunc(func(_ context.Context, batch []traces.Record) (int, error) {
			return len(batch) + 100, nil
		})
		bHigh := batchtraces.NewBatcher(expHigh, batchtraces.Options{FlushInterval: time.Hour})
		_ = bHigh.Run(t.Context(), func(ctx context.Context) error {
			_ = bHigh.Handle(ctx, traces.Record{Name: "a"})
			return nil
		})
		if got := bHigh.Stats(); got.Exported != 1 || got.Failed != 0 {
			t.Fatalf("high clamp stats = %+v, want exported=1 failed=0", got)
		}

		wantErr := errors.New("passthrough fail")
		p := batchtraces.Passthrough(batchtraces.ExporterFunc(func(context.Context, []traces.Record) (int, error) {
			return 0, wantErr
		}))
		if err := p.Handle(t.Context(), traces.Record{Name: "p"}); !errors.Is(err, wantErr) {
			t.Fatalf("Passthrough err = %v, want %v", err, wantErr)
		}
	})
}
