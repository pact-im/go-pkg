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

type itfGroupMember struct {
	Stage   itfTag `json:"stage"`
	Entered bool   `json:"entered"`
}

type itfGroupBody struct {
	Coord     itfTag                         `json:"coord"`
	NextStart itfInt                         `json:"nextStart"`
	CBInvoked bool                           `json:"cbInvoked"`
	FGCancel  bool                           `json:"fgCanceled"`
	ResultErr itfTag                         `json:"resultErr"`
	Members   itfMap[itfInt, itfGroupMember] `json:"members"`
	StopOrder []itfInt                       `json:"stopOrder"`
}

type itfGroupParallelState struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		I   itfOption[itfInt] `json:"i"`
		Err itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State itfGroupBody `json:"groupParallelSmall::group::s"`
}

type itfGroupSequentialState struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		I   itfOption[itfInt] `json:"i"`
		Err itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State itfGroupBody `json:"groupSequentialSmall::group::s"`
}

type groupStep struct {
	action string
	i      itfOption[itfInt]
	err    itfOption[itfTag]
	state  itfGroupBody
}

func TestQuintGroupReplay(t *testing.T) {
	t.Run("Parallel", func(t *testing.T) {
		traces := loadITFTraces[itfGroupParallelState](t, "groupparallel*.itf.json")

		t.Run("ActionCoverage", func(t *testing.T) {
			assertITFActionCoverage(t, traces, func(s itfGroupParallelState) string { return s.Action }, []string{
				"coordSpawnAll", "depEnterCBOk", "depEnterCBAborted", "depExitEarly", "depCrashRunning",
				"depObserveStop", "depResumeUnwind", "depFinish", "parentCancel",
				"coordStartOk", "coordStartAbort", "coordFinishCB", "coordForceStop", "coordFinish",
			})
		})

		for _, tr := range traces {
			steps := make([]groupStep, len(tr.states))
			for idx, st := range tr.states {
				steps[idx] = groupStep{action: st.Action, i: st.Picks.I, err: st.Picks.Err, state: st.State}
			}
			t.Run(tr.name, func(t *testing.T) {
				replayGroupTrace(t, true, steps)
			})
		}
	})

	t.Run("Sequential", func(t *testing.T) {
		traces := loadITFTraces[itfGroupSequentialState](t, "groupsequential*.itf.json")

		t.Run("ActionCoverage", func(t *testing.T) {
			assertITFActionCoverage(t, traces, func(s itfGroupSequentialState) string { return s.Action }, []string{
				"coordSpawnNext", "depEnterCBOk", "depEnterCBAborted", "depExitEarly", "depCrashRunning",
				"depObserveStop", "depResumeUnwind", "depFinish", "parentCancel",
				"coordStartOk", "coordStartAbort", "coordFinishCB",
				"coordSeqIssueStop", "coordSeqAdvanceStop", "coordForceStop", "coordFinish",
			})
		})

		for _, tr := range traces {
			steps := make([]groupStep, len(tr.states))
			for idx, st := range tr.states {
				steps[idx] = groupStep{action: st.Action, i: st.Picks.I, err: st.Picks.Err, state: st.State}
			}
			t.Run(tr.name, func(t *testing.T) {
				replayGroupTrace(t, false, steps)
			})
		}
	})
}

func replayGroupTrace(t *testing.T, parallel bool, steps []groupStep) {
	t.Helper()
	errFail := errors.New("replay group err")

	errForTag := func(tag string) error {
		switch tag {
		case "ErrNone":
			return nil
		case "ErrFail":
			return errFail
		default:
			t.Fatalf("unknown Group ErrKind tag %q", tag)
			return nil
		}
	}

	synctest.Test(t, func(t *testing.T) {
		const numDeps = 2

		parentCtx, parentCancel := context.WithCancel(t.Context())
		defer parentCancel()

		type depCtl struct {
			enterCh        chan struct{}
			earlyCh        chan error
			unspawnedAbort chan struct{}
			finishCh       chan error
			inUnwind       chan struct{}
			mu             sync.Mutex
			cbCancel       context.CancelFunc
		}

		ctls := make([]*depCtl, numDeps)
		deps := make([]process.Runner, numDeps)

		var mu sync.Mutex
		var stopOrder []int
		var cbInvoked bool
		var cbActive bool

		for idx := range numDeps {
			c := &depCtl{
				enterCh:        make(chan struct{}),
				earlyCh:        make(chan error, 1),
				unspawnedAbort: make(chan struct{}),
				finishCh:       make(chan error, 1),
				inUnwind:       make(chan struct{}),
			}
			ctls[idx] = c
			deps[idx] = process.RunnerFunc(func(_ context.Context, callback process.Callback) error {
				select {
				case <-c.enterCh:
				case <-c.unspawnedAbort:
					return nil
				case err := <-c.earlyCh:
					mu.Lock()
					stopOrder = append(stopOrder, idx)
					mu.Unlock()
					return err
				}

				cbCtx, cancel := context.WithCancel(t.Context())
				c.mu.Lock()
				c.cbCancel = cancel
				c.mu.Unlock()
				defer cancel()

				_ = callback(cbCtx)

				mu.Lock()
				if cbActive {
					t.Errorf("dep %d unwound while main callback was active", idx)
				}
				mu.Unlock()

				close(c.inUnwind)
				err := <-c.finishCh

				mu.Lock()
				stopOrder = append(stopOrder, idx)
				mu.Unlock()
				return err
			})
		}

		var runner process.Runner
		if parallel {
			runner = process.Parallel(deps...)
		} else {
			runner = process.Sequential(deps...)
		}

		cbEntered := make(chan struct{})
		cbRelease := make(chan error, 1)
		fgCtxCh := make(chan context.Context, 1)
		runDone := make(chan error, 1)
		var runStarted bool
		var runFinished bool

		startRun := func() {
			if runStarted {
				return
			}
			runStarted = true
			go func() {
				runDone <- runner.Run(parentCtx, func(ctx context.Context) error {
					mu.Lock()
					cbInvoked = true
					cbActive = true
					mu.Unlock()
					fgCtxCh <- ctx
					close(cbEntered)
					err := <-cbRelease
					mu.Lock()
					cbActive = false
					mu.Unlock()
					return err
				})
			}()
			synctest.Wait()
		}

		defer func() {
			select {
			case cbRelease <- nil:
			default:
			}
			for _, c := range ctls {
				select {
				case c.earlyCh <- errFail:
				default:
				}
				c.mu.Lock()
				cancel := c.cbCancel
				c.mu.Unlock()
				if cancel != nil {
					cancel()
				}
				select {
				case c.finishCh <- nil:
				default:
				}
			}
			parentCancel()
			if runStarted && !runFinished {
				err := <-runDone
				_ = err
			}
			synctest.Wait()
		}()

		var fgCtx context.Context
		var eagerCB bool

		for stepIdx, st := range steps {
			switch st.action {
			case "init":
			case "coordSpawnAll", "coordSpawnNext":
				startRun()
			case "depEnterCBOk", "depEnterCBAborted":
				idx := int(st.i.must(t))
				close(ctls[idx].enterCh)
				synctest.Wait()
			case "depExitEarly":
				idx := int(st.i.must(t))
				ctls[idx].earlyCh <- errFail
				synctest.Wait()
			case "depCrashRunning":
				idx := int(st.i.must(t))
				ctls[idx].mu.Lock()
				cancel := ctls[idx].cbCancel
				ctls[idx].mu.Unlock()
				if cancel == nil {
					t.Fatalf("step %d (depCrashRunning %d): cbCancel is nil", stepIdx, idx)
				}
				cancel()
				synctest.Wait()
			case "depObserveStop", "depResumeUnwind":
				idx := int(st.i.must(t))
				select {
				case <-ctls[idx].inUnwind:
				default:
					t.Fatalf("step %d (%s %d): dep not in unwind", stepIdx, st.action, idx)
				}
			case "depFinish":
				idx := int(st.i.must(t))
				ctls[idx].finishCh <- errForTag(st.err.must(t).Tag)
				synctest.Wait()
			case "parentCancel":
				parentCancel()
				synctest.Wait()
			case "coordStartOk":
				select {
				case <-cbEntered:
				default:
					t.Fatalf("step %d (coordStartOk): callback not invoked", stepIdx)
				}
				fgCtx = <-fgCtxCh
			case "coordStartAbort":
				startRun()
				for idx := int(st.state.NextStart); idx < numDeps; idx++ {
					select {
					case <-ctls[idx].unspawnedAbort:
					default:
						close(ctls[idx].unspawnedAbort)
					}
				}
				synctest.Wait()

				allEntered := int(st.state.NextStart) == numDeps
				for idx := range numDeps {
					if !st.state.Members[itfInt(idx)].Entered {
						allEntered = false
					}
				}
				if allEntered {
					// When every dependency entered before a crash, synctest.Wait
					// advances finishStart(true) into callback immediately; verify
					// the crash canceled fgCtx and unwind callback to continue
					// replaying the stop sequence.
					select {
					case <-cbEntered:
						if fgCtx == nil {
							fgCtx = <-fgCtxCh
						}
						if fgCtx.Err() == nil {
							t.Fatalf("step %d (coordStartAbort): fgCtx not canceled after crash", stepIdx)
						}
						eagerCB = true
						cbRelease <- fgCtx.Err()
						synctest.Wait()
					default:
					}
				} else {
					select {
					case <-cbEntered:
						t.Fatalf("step %d (coordStartAbort): callback invoked on aborted start", stepIdx)
					default:
					}
				}
			case "coordFinishCB":
				cbRelease <- errForTag(st.err.must(t).Tag)
				synctest.Wait()
			case "coordSeqIssueStop", "coordSeqAdvanceStop", "coordForceStop":
				synctest.Wait()
			case "coordFinish":
				gotErr := <-runDone
				runFinished = true
				wantErr := st.state.ResultErr.Tag != "ErrNone"
				if (gotErr != nil) != wantErr {
					t.Fatalf("step %d (coordFinish): Run() = %v, wantErr=%v", stepIdx, gotErr, wantErr)
				}
				mu.Lock()
				gotCB := cbInvoked
				gotOrder := slices.Clone(stopOrder)
				mu.Unlock()
				wantCB := st.state.CBInvoked || eagerCB
				if gotCB != wantCB {
					t.Fatalf("step %d (coordFinish): cbInvoked=%v, want %v", stepIdx, gotCB, wantCB)
				}
				if !parallel && gotCB {
					wantOrder := make([]int, len(st.state.StopOrder))
					for j, v := range st.state.StopOrder {
						wantOrder[j] = int(v)
					}
					if !slices.Equal(gotOrder, wantOrder) {
						t.Fatalf("step %d (coordFinish): stopOrder=%v, want %v", stepIdx, gotOrder, wantOrder)
					}
				}
			default:
				t.Fatalf("step %d: unknown group action %q", stepIdx, st.action)
			}

			if fgCtx != nil && st.state.Coord.Tag == "GInCB" {
				if got := fgCtx.Err() != nil; got != st.state.FGCancel {
					t.Fatalf("step %d (%s): fgCtx canceled=%v, want %v", stepIdx, st.action, got, st.state.FGCancel)
				}
			}
		}
	})
}
