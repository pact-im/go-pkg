package process_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

// Byte-stream encoding for FuzzTable:
//
//	bits 0..2: opcode (fuzzTable*)
//	bits 4..7: target key modulo fuzzTableKeys
const (
	fuzzTableKeys     = 3
	fuzzTableOpMask   = byte(0x07)
	fuzzTableKeyShift = 4
)

const (
	fuzzTablePutStopped byte = iota
	fuzzTableStartOK
	fuzzTableStartFail
	fuzzTableStop
	fuzzTableRemove
	fuzzTableAcquireUse
	fuzzTableReleaseLease
	fuzzTableSelfExit
)

// FuzzTable exercises [process.Table] operations across fuzzTableKeys keys,
// checking State/Get/Len consistency and OnExit exactness after every step.
func FuzzTable(f *testing.F) {
	f.Add([]byte{
		fuzzTablePutStopped, fuzzTableStartOK, fuzzTableStartFail,
		fuzzTableStop, fuzzTableRemove, fuzzTableAcquireUse,
		fuzzTableReleaseLease, fuzzTableSelfExit,
	})
	f.Add([]byte{
		fuzzTableStartOK, fuzzTableRemove, fuzzTableAcquireUse,
		fuzzTableStartFail, fuzzTableStop, fuzzTableReleaseLease,
		fuzzTablePutStopped,
	})
	f.Add([]byte{
		fuzzTablePutStopped, fuzzTableStartOK, fuzzTableAcquireUse,
		fuzzTableStop, fuzzTableStartOK, fuzzTableRemove, fuzzTableSelfExit,
	})

	f.Fuzz(func(t *testing.T, ops []byte) {
		synctest.Test(t, func(t *testing.T) {
			var tbl process.Table[int, *fuzzWorker]
			onExitCalled := make(map[*fuzzWorker]int)
			explicitStopped := make(map[*fuzzWorker]bool)
			tbl.OnExit = func(_ context.Context, _ int, e *process.Entry[*fuzzWorker], inst *fuzzWorker, _ error) {
				onExitCalled[inst]++
				if onExitCalled[inst] > 1 {
					t.Errorf("OnExit fired %d times for same instance", onExitCalled[inst])
				}
				if explicitStopped[inst] {
					t.Errorf("OnExit fired after explicit stop")
				}
				if e.State() != process.EntryStopped {
					t.Errorf("OnExit state = %v, want EntryStopped", e.State())
				}
				if v, ok := e.Value(); ok || v != nil {
					t.Errorf("OnExit value = (%v, %v), want (nil, false)", v, ok)
				}
			}

			opened := make(chan struct{})
			release := make(chan struct{})
			runDone := make(chan error, 1)
			go func() {
				runDone <- tbl.Run(t.Context(), func(_ context.Context) error {
					close(opened)
					<-release
					return nil
				})
			}()
			<-opened
			synctest.Wait()

			var leases []func()
			workers := make(map[int]*fuzzWorker)

			checkInvariants := func() {
				count := 0
				for k := range fuzzTableKeys {
					st := tbl.State(k)
					if st != process.EntryAbsent {
						count++
					}
					v, err := tbl.Get(k)
					switch st {
					case process.EntryAbsent:
						if !errors.Is(err, process.ErrNotFound) || v != nil {
							t.Fatalf("Get(%d) on absent = (%v, %v)", k, v, err)
						}
					case process.EntryRunning:
						if err != nil || v == nil {
							t.Fatalf("Get(%d) on running = (%v, %v)", k, v, err)
						}
					default:
						if !errors.Is(err, process.ErrNotRunning) || v != nil {
							t.Fatalf("Get(%d) on %v = (%v, %v)", k, st, v, err)
						}
					}
				}
				if got := tbl.Len(); got != count {
					t.Fatalf("Len() = %d, want %d", got, count)
				}
			}

			for _, op := range ops {
				k := int(op>>fuzzTableKeyShift) % fuzzTableKeys
				switch op & fuzzTableOpMask {
				case fuzzTablePutStopped:
					_, _ = tbl.EditResult(t.Context(), k, func(_ context.Context, e *process.Entry[*fuzzWorker]) (process.EntryState, error) {
						return e.State(), e.PutStopped()
					})
				case fuzzTableStartOK:
					w := newFuzzWorker(false)
					if err := tbl.Start(t.Context(), k, w); err == nil {
						workers[k] = w
					}
				case fuzzTableStartFail:
					w := newFuzzWorker(true)
					_ = tbl.Start(t.Context(), k, w)
				case fuzzTableStop:
					_ = tbl.Edit(t.Context(), k, func(ctx context.Context, e *process.Entry[*fuzzWorker]) error {
						if w, ok := e.Value(); ok {
							explicitStopped[w] = true
						}
						for _, rel := range leases {
							rel()
						}
						leases = nil
						return e.Stop(ctx)
					})
				case fuzzTableRemove:
					_ = tbl.Edit(t.Context(), k, func(ctx context.Context, e *process.Entry[*fuzzWorker]) error {
						if w, ok := e.Value(); ok {
							explicitStopped[w] = true
						}
						for _, rel := range leases {
							rel()
						}
						leases = nil
						return e.Remove(ctx)
					})
				case fuzzTableAcquireUse:
					_ = tbl.Use(k, func(_ *fuzzWorker) error { return nil })
					_, _ = tbl.UseResult(k, func(w *fuzzWorker) (bool, error) { return w != nil, nil })
					if _, rel, err := tbl.Acquire(k); err == nil {
						leases = append(leases, rel)
					}
				case fuzzTableReleaseLease:
					if len(leases) > 0 {
						rel := leases[len(leases)-1]
						leases = leases[:len(leases)-1]
						rel()
						synctest.Wait()
					}
				case fuzzTableSelfExit:
					if w := workers[k]; w != nil {
						w.triggerExit()
						synctest.Wait()
					}
				}
				synctest.Wait()
				checkInvariants()
			}

			for _, rel := range leases {
				rel()
			}
			for _, w := range workers {
				explicitStopped[w] = true
			}
			close(release)
			synctest.Wait()
			if err := <-runDone; err != nil {
				t.Fatalf("Run() = %v", err)
			}
			if tbl.Len() != 0 {
				t.Fatalf("Len() after Run = %d, want 0", tbl.Len())
			}
		})
	})
}

type fuzzWorker struct {
	failStart bool
	selfExit  chan struct{}
}

func newFuzzWorker(failStart bool) *fuzzWorker {
	return &fuzzWorker{
		failStart: failStart,
		selfExit:  make(chan struct{}),
	}
}

func (w *fuzzWorker) triggerExit() {
	select {
	case <-w.selfExit:
	default:
		close(w.selfExit)
	}
}

func (w *fuzzWorker) Run(ctx context.Context, callback process.Callback) error {
	if w.failStart {
		return errors.New("start failed")
	}
	cbCtx, cbCancel := context.WithCancel(ctx)
	defer cbCancel()

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-w.selfExit:
			cbCancel()
		case <-done:
		}
	}()
	return callback(cbCtx)
}
