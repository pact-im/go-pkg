package process_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

// Byte-stream encoding for FuzzProcess:
//
//	bits 0..2: opcode (fuzzProc*)
//	bit  3:    non-nil error flag for early runner exit
//	bit  4:    non-nil error flag for runner finish
const (
	fuzzProcOpMask       byte = 0x07
	fuzzProcEarlyErrBit  byte = 1 << 3
	fuzzProcFinishErrBit byte = 1 << 4
)

const (
	fuzzProcStart byte = iota
	fuzzProcEnterCB
	fuzzProcExitEarly
	fuzzProcCancelStart
	fuzzProcStop
	fuzzProcFinish
	fuzzProcParentCancel
	fuzzProcStartCanceled
)

// FuzzProcess drives a single [process.Process] with arbitrary operation
// sequences under [testing/synctest], verifying state monotonicity and
// Done/State consistency after every step.
func FuzzProcess(f *testing.F) {
	f.Add([]byte{
		fuzzProcStart, fuzzProcEnterCB, fuzzProcExitEarly,
		fuzzProcCancelStart, fuzzProcStop, fuzzProcFinish, fuzzProcParentCancel,
	})
	f.Add([]byte{fuzzProcStop, fuzzProcStart, fuzzProcFinish})
	f.Add([]byte{fuzzProcStart, fuzzProcCancelStart, fuzzProcExitEarly, fuzzProcFinish})
	f.Add([]byte{fuzzProcStart, fuzzProcFinish, fuzzProcEnterCB, fuzzProcParentCancel})
	f.Add([]byte{fuzzProcStartCanceled, fuzzProcStart, fuzzProcStop})

	f.Fuzz(func(t *testing.T, ops []byte) {
		synctest.Test(t, func(t *testing.T) {
			parentCtx, parentCancel := context.WithCancel(t.Context())
			defer parentCancel()

			enterCB := make(chan struct{})
			exitEarly := make(chan error, 1)
			finishCh := make(chan error, 1)
			errRun := errors.New("fuzz run error")

			entered := false
			finished := false

			p := process.New(parentCtx, process.RunnerFunc(func(ctx context.Context, callback process.Callback) error {
				select {
				case <-enterCB:
				case err := <-exitEarly:
					return err
				}
				_ = callback(ctx)
				return <-finishCh
			}))

			prevState := p.State()
			var startCancel context.CancelFunc
			var startDone chan struct{}
			var stopDone chan struct{}

			checkMonotonic := func() {
				cur := p.State()
				if cur < prevState {
					t.Fatalf("state regressed from %v to %v", prevState, cur)
				}
				prevState = cur
				select {
				case <-p.Done():
					if cur != process.StateStopped {
						t.Fatalf("Done() closed while State() = %v", cur)
					}
				default:
					if cur == process.StateStopped {
						t.Fatalf("Done() still open in StateStopped")
					}
				}
			}

			for _, op := range ops {
				switch op & fuzzProcOpMask {
				case fuzzProcStart:
					if startDone == nil {
						ctx, cancel := context.WithCancel(t.Context())
						startCancel = cancel
						startDone = make(chan struct{})
						go func() {
							_ = p.Start(ctx)
							close(startDone)
						}()
						synctest.Wait()
					} else {
						if err := p.Start(t.Context()); !errors.Is(err, process.ErrInvalidState) {
							t.Fatalf("second Start() = %v, want ErrInvalidState", err)
						}
					}
				case fuzzProcEnterCB:
					if !entered && startDone != nil {
						entered = true
						close(enterCB)
						synctest.Wait()
					}
				case fuzzProcExitEarly:
					if !entered && startDone != nil {
						entered = true
						if op&fuzzProcEarlyErrBit != 0 {
							exitEarly <- errRun
						} else {
							exitEarly <- nil
						}
						synctest.Wait()
					}
				case fuzzProcCancelStart:
					if startCancel != nil {
						startCancel()
						synctest.Wait()
					}
				case fuzzProcStop:
					if stopDone == nil {
						stopDone = make(chan struct{})
						go func() {
							_ = p.Stop(t.Context())
							close(stopDone)
						}()
						synctest.Wait()
					}
				case fuzzProcFinish:
					if entered && !finished {
						finished = true
						if op&fuzzProcFinishErrBit != 0 {
							finishCh <- errRun
						} else {
							finishCh <- nil
						}
						synctest.Wait()
					}
				case fuzzProcParentCancel:
					parentCancel()
					synctest.Wait()
				case fuzzProcStartCanceled:
					if startDone == nil {
						cctx, ccancel := context.WithCancel(t.Context())
						ccancel()
						err := p.Start(cctx)
						if p.State() != process.StateStopped {
							t.Fatalf("Start(canceled) left state %v, want StateStopped", p.State())
						}
						if err == nil {
							t.Fatal("Start(canceled) = nil, want error")
						}
						startDone = make(chan struct{})
						close(startDone)
					}
				}
				checkMonotonic()
			}

			// Tear down cleanly.
			if !entered {
				select {
				case exitEarly <- errRun:
				default:
				}
			}
			if !finished {
				select {
				case finishCh <- nil:
				default:
				}
			}
			if startCancel != nil {
				startCancel()
			}
			parentCancel()
			_ = p.Stop(t.Context())
			synctest.Wait()
			if startDone != nil {
				<-startDone
			}
			if stopDone != nil {
				<-stopDone
			}
			checkMonotonic()
			if p.State() != process.StateStopped {
				t.Fatalf("final State() = %v, want StateStopped", p.State())
			}
		})
	})
}

// Byte-stream encoding for FuzzGroup:
//
//	bits 0..2: opcode (fuzzGroup*)
//	bit  3:    non-nil error flag for exitEarly / finish / callback release
//	bits 4..7: target dependency index modulo fuzzGroupDeps
const (
	fuzzGroupDeps     = 3
	fuzzGroupOpMask   = byte(0x07)
	fuzzGroupErrBit   = byte(1 << 3)
	fuzzGroupDepShift = 4
)

const (
	fuzzGroupEnterCB0 byte = iota
	fuzzGroupEnterCB1
	fuzzGroupExitEarly
	fuzzGroupCrashRunning
	fuzzGroupFinishDep
	fuzzGroupReleaseCB
	fuzzGroupParentCancel
)

// FuzzGroup drives [process.Parallel] and [process.Sequential] over
// fuzzGroupDeps controlled dependencies, asserting callback-before-unwind
// ordering, full teardown on return, and strict LIFO stop order in Sequential
// mode.
func FuzzGroup(f *testing.F) {
	f.Add(true, []byte{
		fuzzGroupEnterCB0, fuzzGroupEnterCB1, fuzzGroupExitEarly,
		fuzzGroupCrashRunning, fuzzGroupFinishDep, fuzzGroupReleaseCB,
	})
	f.Add(false, []byte{
		fuzzGroupEnterCB0, fuzzGroupEnterCB1, fuzzGroupExitEarly,
		fuzzGroupCrashRunning, fuzzGroupFinishDep, fuzzGroupReleaseCB,
	})
	f.Add(true, []byte{
		fuzzGroupEnterCB0, fuzzGroupFinishDep, fuzzGroupEnterCB1,
		fuzzGroupReleaseCB, fuzzGroupExitEarly,
	})
	f.Add(false, []byte{
		fuzzGroupEnterCB0, fuzzGroupFinishDep, fuzzGroupEnterCB1,
		fuzzGroupReleaseCB, fuzzGroupExitEarly,
	})

	f.Fuzz(func(t *testing.T, parallel bool, ops []byte) {
		synctest.Test(t, func(t *testing.T) {
			errDep := errors.New("fuzz dep err")
			errCB := errors.New("fuzz cb err")

			type depCtl struct {
				mu       sync.Mutex
				started  bool
				entered  bool
				exited   bool
				enterCh  chan struct{}
				earlyCh  chan error
				crashCh  chan struct{}
				finishCh chan error
			}

			ctls := make([]*depCtl, fuzzGroupDeps)
			deps := make([]process.Runner, fuzzGroupDeps)
			var mu sync.Mutex
			var stopOrder []int
			var cbActive bool
			var cbInvoked bool

			for i := range fuzzGroupDeps {
				c := &depCtl{
					enterCh:  make(chan struct{}),
					earlyCh:  make(chan error, 1),
					crashCh:  make(chan struct{}),
					finishCh: make(chan error, 1),
				}
				ctls[i] = c
				deps[i] = process.RunnerFunc(func(ctx context.Context, callback process.Callback) error {
					c.mu.Lock()
					c.started = true
					c.mu.Unlock()

					select {
					case <-c.enterCh:
					case err := <-c.earlyCh:
						c.mu.Lock()
						c.exited = true
						c.mu.Unlock()
						return err
					case <-ctx.Done():
						c.mu.Lock()
						c.exited = true
						c.mu.Unlock()
						return ctx.Err()
					}

					cbctx, cbcancel := context.WithCancel(ctx)
					defer cbcancel()
					done := make(chan struct{})
					defer close(done)
					go func() {
						select {
						case <-c.crashCh:
							cbcancel()
						case <-done:
						}
					}()

					c.mu.Lock()
					c.entered = true
					c.mu.Unlock()
					_ = callback(cbctx)

					mu.Lock()
					if cbActive {
						t.Errorf("dep %d unwound while main callback was active", i)
					}
					mu.Unlock()

					var err error
					select {
					case err = <-c.finishCh:
					case <-ctx.Done():
						err = ctx.Err()
					}

					mu.Lock()
					stopOrder = append(stopOrder, i)
					mu.Unlock()

					c.mu.Lock()
					c.exited = true
					c.mu.Unlock()
					return err
				})
			}

			var r process.Runner
			if parallel {
				r = process.Parallel(deps...)
			} else {
				r = process.Sequential(deps...)
			}

			parentCtx, parentCancel := context.WithCancel(t.Context())
			defer parentCancel()

			cbRelease := make(chan error, 1)
			runDone := make(chan error, 1)
			go func() {
				runDone <- r.Run(parentCtx, func(ctx context.Context) error {
					mu.Lock()
					cbInvoked = true
					cbActive = true
					mu.Unlock()
					defer func() {
						mu.Lock()
						cbActive = false
						mu.Unlock()
					}()
					select {
					case err := <-cbRelease:
						return err
					case <-ctx.Done():
						return nil
					}
				})
			}()
			synctest.Wait()

			closeOnce := func(ch chan struct{}) {
				select {
				case <-ch:
				default:
					close(ch)
				}
			}
			sendErrOnce := func(ch chan error, err error) {
				select {
				case ch <- err:
				default:
				}
			}

			for _, op := range ops {
				idx := int(op>>fuzzGroupDepShift) % fuzzGroupDeps
				c := ctls[idx]
				switch op & fuzzGroupOpMask {
				case fuzzGroupEnterCB0, fuzzGroupEnterCB1:
					closeOnce(c.enterCh)
				case fuzzGroupExitEarly:
					if op&fuzzGroupErrBit != 0 {
						sendErrOnce(c.earlyCh, errDep)
					} else {
						sendErrOnce(c.earlyCh, nil)
					}
				case fuzzGroupCrashRunning:
					closeOnce(c.crashCh)
				case fuzzGroupFinishDep:
					if op&fuzzGroupErrBit != 0 {
						sendErrOnce(c.finishCh, errDep)
					} else {
						sendErrOnce(c.finishCh, nil)
					}
				case fuzzGroupReleaseCB:
					if op&fuzzGroupErrBit != 0 {
						sendErrOnce(cbRelease, errCB)
					} else {
						sendErrOnce(cbRelease, nil)
					}
				case fuzzGroupParentCancel:
					parentCancel()
				}
				synctest.Wait()
			}

			// Release remaining gates in a deterministic order so Run terminates cleanly.
			sendErrOnce(cbRelease, nil)
			synctest.Wait()
			for _, c := range ctls {
				c.mu.Lock()
				entered := c.entered
				c.mu.Unlock()
				if !entered {
					sendErrOnce(c.earlyCh, errDep)
					synctest.Wait()
				}
			}
			for _, c := range ctls {
				sendErrOnce(c.finishCh, nil)
				synctest.Wait()
			}
			synctest.Wait()

			err := <-runDone
			_ = err
			for i, c := range ctls {
				c.mu.Lock()
				if c.started && !c.exited {
					t.Fatalf("dep %d still running after Group.Run returned", i)
				}
				c.mu.Unlock()
			}
			if !parallel && cbInvoked {
				mu.Lock()
				want := []int{2, 1, 0}
				if !slices.Equal(stopOrder, want) {
					t.Fatalf("Sequential stopOrder = %v, want %v", stopOrder, want)
				}
				mu.Unlock()
			}
		})
	})
}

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
