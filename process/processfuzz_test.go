package process_test

import (
	"context"
	"errors"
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
