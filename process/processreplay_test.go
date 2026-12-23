package process_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

type itfProcessState struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		TID itfOption[itfInt] `json:"tid"`
		Err itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State struct {
		PState     itfTag `json:"pState"`
		InitClosed bool   `json:"initClosed"`
		DoneClosed bool   `json:"doneClosed"`
		ErrFinal   itfTag `json:"errFinal"`
	} `json:"procSmall::proc::s"`
}

func parseProcState(t *testing.T, tag string) process.State {
	t.Helper()
	switch tag {
	case "StInitial":
		return process.StateInitial
	case "StStarting":
		return process.StateStarting
	case "StRunning":
		return process.StateRunning
	case "StStopping":
		return process.StateStopping
	case "StStopped":
		return process.StateStopped
	default:
		t.Fatalf("unknown Quint ProcState tag %q", tag)
		return 0
	}
}

func TestQuintProcessReplay(t *testing.T) {
	errRun := errors.New("replay run error")

	traces := loadITFTraces[itfProcessState](t, "process*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(s itfProcessState) string { return s.Action }, []string{
			"startBegin", "startCanceledInitial", "startReject",
			"runnerEnterCBOk", "runnerEnterCBAborted", "runnerExitEarly", "runnerLeaveCB", "runnerFinish",
			"startFinishOk", "startFinishDone", "startCtxCancel",
			"stopInitial", "stopAlreadyStopped", "stopStarting", "stopRunning", "stopJoin",
			"stopEscalate", "stopFinish", "parentCancel",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				parentCtx, parentCancel := context.WithCancel(t.Context())
				defer parentCancel()

				enterCB := make(chan struct{})
				exitEarly := make(chan error, 1)
				finishCh := make(chan error, 1)

				var cbMu sync.Mutex
				var cbCancel context.CancelFunc

				runner := process.RunnerFunc(func(_ context.Context, callback process.Callback) error {
					select {
					case <-enterCB:
					case err := <-exitEarly:
						return err
					}
					// Use a runner-controlled callback context so parentCancel cancels
					// bgctx without prematurely triggering runnerLeaveCB before the
					// trace schedules that step.
					cbCtx, cancel := context.WithCancel(t.Context())
					cbMu.Lock()
					cbCancel = cancel
					cbMu.Unlock()
					defer cancel()

					_ = callback(cbCtx)
					return <-finishCh
				})

				p := process.New(parentCtx, runner)

				startCancels := make(map[int]context.CancelFunc)
				startResults := make(map[int]chan error)
				stopCancels := make(map[int]context.CancelFunc)
				stopResults := make(map[int]chan error)
				escalated := make(map[int]bool)

				defer func() {
					select {
					case <-enterCB:
					default:
						select {
						case exitEarly <- errRun:
						default:
						}
					}
					cbMu.Lock()
					cancel := cbCancel
					cbMu.Unlock()
					if cancel != nil {
						cancel()
					}
					select {
					case finishCh <- nil:
					default:
					}
					parentCancel()
					for _, c := range startCancels {
						c()
					}
					for _, c := range stopCancels {
						c()
					}
					_ = p.Stop(t.Context())
					synctest.Wait()
				}()

				errForTag := func(tag string) error {
					switch tag {
					case "ErrNone":
						return nil
					case "ErrRun":
						return errRun
					case "ErrEarlyExit":
						return nil // runner returns nil before callback -> Process synthesizes ErrEarlyExit
					default:
						t.Fatalf("unknown ErrKind tag %q", tag)
						return nil
					}
				}

				for i, st := range tr.states {
					switch st.Action {
					case "init":
					case "startBegin":
						tid := int(st.Picks.TID.must(t))
						ctx, cancel := context.WithCancel(t.Context())
						res := make(chan error, 1)
						startCancels[tid] = cancel
						startResults[tid] = res
						go func() { res <- p.Start(ctx) }()
						synctest.Wait()
					case "startCanceledInitial":
						cctx, ccancel := context.WithCancel(t.Context())
						ccancel()
						if err := p.Start(cctx); !errors.Is(err, context.Canceled) {
							t.Fatalf("step %d (startCanceledInitial): Start() = %v, want context.Canceled", i, err)
						}
					case "startReject":
						if err := p.Start(t.Context()); !errors.Is(err, process.ErrInvalidState) {
							t.Fatalf("step %d (startReject): Start() = %v, want ErrInvalidState", i, err)
						}
					case "runnerEnterCBOk", "runnerEnterCBAborted":
						close(enterCB)
						synctest.Wait()
					case "runnerExitEarly":
						exitEarly <- errForTag(st.Picks.Err.must(t).Tag)
						synctest.Wait()
					case "runnerLeaveCB":
						cbMu.Lock()
						cancel := cbCancel
						cbMu.Unlock()
						if cancel != nil {
							cancel()
						}
						synctest.Wait()
					case "runnerFinish":
						finishCh <- errForTag(st.Picks.Err.must(t).Tag)
						synctest.Wait()
					case "startFinishOk":
						tid := int(st.Picks.TID.must(t))
						if err := <-startResults[tid]; err != nil {
							t.Fatalf("step %d (startFinishOk): Start() = %v, want nil", i, err)
						}
						startCancels[tid]()
					case "startFinishDone":
						tid := int(st.Picks.TID.must(t))
						if err := <-startResults[tid]; err == nil {
							t.Fatalf("step %d (startFinishDone): Start() = nil, want non-nil", i)
						}
						startCancels[tid]()
					case "startCtxCancel":
						tid := int(st.Picks.TID.must(t))
						escalated[tid] = true
						if i > 0 && tr.states[i-1].State.InitClosed {
							// In Go, Start already returned nil when init closed at
							// runnerEnterCBOk. Exercise the simultaneous ctx-cancel
							// path via Stop with an already-canceled ctx.
							if err := <-startResults[tid]; err != nil {
								t.Fatalf("step %d (startCtxCancel after init): Start() = %v, want nil", i, err)
							}
							startCancels[tid]()
							cctx, ccancel := context.WithCancel(t.Context())
							ccancel()
							res := make(chan error, 1)
							stopResults[tid] = res
							go func() { res <- p.Stop(cctx) }()
							synctest.Wait()
						} else {
							stopResults[tid] = startResults[tid]
							startCancels[tid]()
							synctest.Wait()
						}
					case "stopInitial", "stopAlreadyStopped":
						err := p.Stop(t.Context())
						if wantErr := st.State.ErrFinal.Tag != "ErrNone"; (err != nil) != wantErr {
							t.Fatalf("step %d (%s): Stop() = %v, wantErr=%v", i, st.Action, err, wantErr)
						}
					case "stopStarting", "stopRunning", "stopJoin":
						tid := int(st.Picks.TID.must(t))
						ctx, cancel := context.WithCancel(t.Context())
						res := make(chan error, 1)
						stopCancels[tid] = cancel
						stopResults[tid] = res
						go func() { res <- p.Stop(ctx) }()
						synctest.Wait()
					case "stopEscalate":
						tid := int(st.Picks.TID.must(t))
						escalated[tid] = true
						if cancel := stopCancels[tid]; cancel != nil {
							cancel()
						}
						synctest.Wait()
					case "stopFinish":
						tid := int(st.Picks.TID.must(t))
						err := <-stopResults[tid]
						if escalated[tid] {
							if !errors.Is(err, context.Canceled) {
								t.Fatalf("step %d (stopFinish escalated): err = %v, want context.Canceled", i, err)
							}
						} else if wantErr := st.State.ErrFinal.Tag != "ErrNone"; (err != nil) != wantErr {
							t.Fatalf("step %d (stopFinish): err = %v, wantErr=%v", i, err, wantErr)
						}
						if cancel := stopCancels[tid]; cancel != nil {
							cancel()
						}
					case "parentCancel":
						parentCancel()
						synctest.Wait()
					default:
						t.Fatalf("step %d: unknown process action %q", i, st.Action)
					}

					if got, want := p.State(), parseProcState(t, st.State.PState.Tag); got != want {
						t.Fatalf("step %d (%s): State() = %v, want %v", i, st.Action, got, want)
					}
					select {
					case <-p.Done():
						if !st.State.DoneClosed {
							t.Fatalf("step %d (%s): Done() closed, want open", i, st.Action)
						}
					default:
						if st.State.DoneClosed {
							t.Fatalf("step %d (%s): Done() open, want closed", i, st.Action)
						}
					}
				}
			})
		})
	}
}
