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
