package process_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

func TestRundownZeroValueAndCloseIdempotent(t *testing.T) {
	var r process.Rundown
	if r.Closed() {
		t.Fatal("Closed() = true on zero value, want false")
	}
	if got := r.Len(); got != 0 {
		t.Fatalf("Len() = %d, want 0", got)
	}
	if !r.Close() {
		t.Fatal("first Close() = false, want true")
	}
	if r.Close() {
		t.Fatal("second Close() = true, want false")
	}
	if !r.Closed() {
		t.Fatal("Closed() = false after Close, want true")
	}
	if r.Acquire() {
		t.Fatal("Acquire() = true after Close, want false")
	}
	if r.Go(func() { t.Error("Go callback ran after Close") }) {
		t.Fatal("Go() = true after Close, want false")
	}
	select {
	case <-r.Done():
	default:
		t.Fatal("Done() not closed after Close with 0 active refs")
	}
}

func TestRundownAcquireReleaseAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r process.Rundown
		if !r.Acquire() {
			t.Fatal("first Acquire() = false, want true")
		}
		if !r.Acquire() {
			t.Fatal("second Acquire() = false, want true")
		}
		if got := r.Len(); got != 2 {
			t.Fatalf("Len() = %d, want 2", got)
		}

		done := r.Done()
		select {
		case <-done:
			t.Fatal("Done() closed before Close")
		default:
		}

		if !r.Close() {
			t.Fatal("Close() = false, want true")
		}
		if r.Acquire() {
			t.Fatal("Acquire() = true after Close, want false")
		}
		select {
		case <-done:
			t.Fatal("Done() closed while 2 refs still active")
		default:
		}

		r.Release()
		if got := r.Len(); got != 1 {
			t.Fatalf("Len() = %d, want 1", got)
		}
		select {
		case <-done:
			t.Fatal("Done() closed while 1 ref still active")
		default:
		}

		r.Release()
		if got := r.Len(); got != 0 {
			t.Fatalf("Len() = %d, want 0", got)
		}
		select {
		case <-done:
		default:
			t.Fatal("Done() not closed after last Release")
		}
		// Calling Done() again after drain completes uses the fast path.
		select {
		case <-r.Done():
		default:
			t.Fatal("subsequent Done() not closed")
		}
	})
}

func TestRundownDoneBeforeCloseWithZeroRefs(t *testing.T) {
	var r process.Rundown
	done := r.Done()
	select {
	case <-done:
		t.Fatal("Done() closed before Close")
	default:
	}
	if !r.Close() {
		t.Fatal("Close() = false, want true")
	}
	select {
	case <-done:
	default:
		t.Fatal("Done() not closed after Close with 0 refs")
	}
}

func TestRundownGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r process.Rundown
		gate := make(chan struct{})
		ran := false
		if !r.Go(func() {
			<-gate
			ran = true
		}) {
			t.Fatal("Go() = false before Close, want true")
		}
		synctest.Wait()
		if got := r.Len(); got != 1 {
			t.Fatalf("Len() = %d, want 1", got)
		}
		r.Close()
		done := r.Done()
		select {
		case <-done:
			t.Fatal("Done() closed while Go goroutine still running")
		default:
		}
		close(gate)
		synctest.Wait()
		<-done
		if !ran {
			t.Fatal("Go callback did not run")
		}
	})
}

func TestRundownReleaseUnderflowPanics(t *testing.T) {
	t.Run("Open", func(t *testing.T) {
		var r process.Rundown
		defer func() {
			if recover() == nil {
				t.Fatal("Release() on 0 did not panic")
			}
		}()
		r.Release()
	})
	t.Run("Closed", func(t *testing.T) {
		var r process.Rundown
		r.Close()
		defer func() {
			if recover() == nil {
				t.Fatal("Release() on closed 0 did not panic")
			}
		}()
		r.Release()
	})
}

func TestRundownWait(t *testing.T) {
	t.Run("AlreadyDrainedBeatsCanceledContext", func(t *testing.T) {
		var r process.Rundown
		r.Close()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		if err := r.Wait(ctx); err != nil {
			t.Fatalf("Wait(canceled) on drained Rundown = %v, want nil", err)
		}
	})

	t.Run("BlocksUntilLastRelease", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var r process.Rundown
			if !r.Acquire() {
				t.Fatal("Acquire() = false, want true")
			}
			r.Close()

			done := make(chan error, 1)
			go func() {
				done <- r.Wait(t.Context())
			}()
			synctest.Wait()

			select {
			case err := <-done:
				t.Fatalf("Wait returned early with %v", err)
			default:
			}

			r.Release()
			synctest.Wait()

			if err := <-done; err != nil {
				t.Fatalf("Wait() = %v, want nil", err)
			}
		})
	})

	t.Run("CanceledWhileWaiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var r process.Rundown
			if !r.Acquire() {
				t.Fatal("Acquire() = false, want true")
			}
			defer r.Release()
			r.Close()

			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				done <- r.Wait(ctx)
			}()
			synctest.Wait()

			cancel()
			synctest.Wait()

			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("Wait(canceled) = %v, want context.Canceled", err)
			}
		})
	})
}
