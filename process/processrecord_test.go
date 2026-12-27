package process_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

const (
	goProcessTraceSeeds = 20
	goProcessTraceSteps = 25
)

type goProcessState struct {
	PState     itfTag                 `json:"pState"`
	BgCanceled bool                   `json:"bgCanceled"`
	StopClosed bool                   `json:"stopClosed"`
	DoneClosed bool                   `json:"doneClosed"`
	ErrFinal   itfTag                 `json:"errFinal"`
	InitClosed bool                   `json:"initClosed"`
	Runner     itfTag                 `json:"runner"`
	EnteredCB  bool                   `json:"enteredCB"`
	Spawned    itfInt                 `json:"spawned"`
	Callers    itfMap[itfInt, itfTag] `json:"callers"`
}

type goProcessFrame struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		TID itfOption[itfInt] `json:"tid"`
		Err itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State goProcessState `json:"procSmall::proc::s"`
}

// TestRecordProcessGoTraces drives the real [process.Process] implementation
// under [testing/synctest] and writes ITF traces to [testing.T.ArtifactDir]
// for reverse validation by Lean's `tracecheck --require-coverage` (`Go → Lean`).
func TestRecordProcessGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	scenarios := []struct {
		name string
		fn   func(*testing.T) []goProcessFrame
	}{
		{"happyStopEscalate", recordProcessHappyStopEscalate},
		{"startAbortedAndJoin", recordProcessStartAbortedAndJoin},
		{"earlyExitAndParentCancel", recordProcessEarlyExitAndParentCancel},
		{"startCanceledInitial", recordProcessStartCanceledInitial},
		{"stopInitial", recordProcessStopInitial},
		{"startCtxCancel", recordProcessStartCtxCancel},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				frames := sc.fn(t)
				writeITFTrace(t, dir, fmt.Sprintf("process_go_%s.itf.json", sc.name), frames)
			})
		})
	}
	for seed := range uint64(goProcessTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0x90CE))
				frames := recordProcessRun(t, rng)
				writeITFTrace(t, dir, fmt.Sprintf("process_go%d.itf.json", seed), frames)
			})
		})
	}
}

type procRecorder struct {
	t            *testing.T
	errRun       error
	parentCancel context.CancelFunc
	enterCB      chan struct{}
	exitEarly    chan error
	finishCh     chan error
	cbMu         sync.Mutex
	cbCancel     context.CancelFunc
	p            *process.Process

	startCancels map[int]context.CancelFunc
	startResults map[int]chan error
	stopCancels  map[int]context.CancelFunc
	stopResults  map[int]chan error
	escalated    map[int]bool

	pState     string
	bgCanceled bool
	stopClosed bool
	doneClosed bool
	errFinal   string
	initClosed bool
	runner     string
	enteredCB  bool
	spawned    int
	callers    map[int]string
	frames     []goProcessFrame
}

func newProcRecorder(t *testing.T) *procRecorder {
	t.Helper()
	parentCtx, parentCancel := context.WithCancel(t.Context())
	r := &procRecorder{
		t:            t,
		errRun:       errors.New("go proc run err"),
		parentCancel: parentCancel,
		enterCB:      make(chan struct{}),
		exitEarly:    make(chan error, 1),
		finishCh:     make(chan error, 1),
		startCancels: make(map[int]context.CancelFunc),
		startResults: make(map[int]chan error),
		stopCancels:  make(map[int]context.CancelFunc),
		stopResults:  make(map[int]chan error),
		escalated:    make(map[int]bool),
		pState:       "StInitial",
		errFinal:     "ErrNone",
		runner:       "RIdle",
		callers:      map[int]string{1: "CIdle", 2: "CIdle"},
	}
	r.p = process.New(parentCtx, process.RunnerFunc(func(_ context.Context, callback process.Callback) error {
		select {
		case <-r.enterCB:
		case err := <-r.exitEarly:
			return err
		}
		cbCtx, cancel := context.WithCancel(t.Context())
		r.cbMu.Lock()
		r.cbCancel = cancel
		r.cbMu.Unlock()
		defer cancel()

		_ = callback(cbCtx)
		return <-r.finishCh
	}))
	r.frames = []goProcessFrame{r.snapshot("init", 0, "")}
	return r
}

func (r *procRecorder) cleanup() {
	select {
	case <-r.enterCB:
	default:
		select {
		case r.exitEarly <- r.errRun:
		default:
		}
	}
	r.cbMu.Lock()
	cancel := r.cbCancel
	r.cbMu.Unlock()
	if cancel != nil {
		cancel()
	}
	select {
	case r.finishCh <- nil:
	default:
	}
	r.parentCancel()
	for _, c := range r.startCancels {
		c()
	}
	for _, c := range r.stopCancels {
		c()
	}
	_ = r.p.Stop(r.t.Context())
	synctest.Wait()
}

func (r *procRecorder) snapshot(act string, tid int, errTag string) goProcessFrame {
	r.t.Helper()
	if got, want := r.p.State(), parseProcState(r.t, r.pState); got != want {
		r.t.Fatalf("after %s: State() = %v, want %v", act, got, want)
	}
	if got := chanClosed(r.p.Done()); got != r.doneClosed {
		r.t.Fatalf("after %s: Done() closed = %v, want %v", act, got, r.doneClosed)
	}

	callers := make(itfMap[itfInt, itfTag], len(r.callers))
	for k, v := range r.callers {
		callers[itfInt(k)] = itfUnitTag(v)
	}

	var f goProcessFrame
	f.Action = act
	if tid > 0 {
		f.Picks.TID = itfSome(itfInt(tid))
	}
	if errTag != "" {
		f.Picks.Err = itfSome(itfUnitTag(errTag))
	}
	f.State = goProcessState{
		PState:     itfUnitTag(r.pState),
		BgCanceled: r.bgCanceled,
		StopClosed: r.stopClosed,
		DoneClosed: r.doneClosed,
		ErrFinal:   itfUnitTag(r.errFinal),
		InitClosed: r.initClosed,
		Runner:     itfUnitTag(r.runner),
		EnteredCB:  r.enteredCB,
		Spawned:    itfInt(r.spawned),
		Callers:    callers,
	}
	return f
}

func (r *procRecorder) record(act string, tid int, errTag string) {
	r.frames = append(r.frames, r.snapshot(act, tid, errTag))
}

func (r *procRecorder) startBegin(tid int) {
	ctx, cancel := context.WithCancel(r.t.Context())
	res := make(chan error, 1)
	r.startCancels[tid] = cancel
	r.startResults[tid] = res
	go func() { res <- r.p.Start(ctx) }()
	synctest.Wait()

	r.pState = "StStarting"
	r.runner = "RBeforeCB"
	r.spawned++
	r.callers[tid] = "CStartWait"
	r.record("startBegin", tid, "")
}

func (r *procRecorder) startCanceledInitial(tid int) {
	cctx, ccancel := context.WithCancel(r.t.Context())
	ccancel()
	if err := r.p.Start(cctx); !errors.Is(err, context.Canceled) {
		r.t.Fatalf("startCanceledInitial: Start() = %v, want context.Canceled", err)
	}
	r.pState = "StStopped"
	r.doneClosed = true
	r.errFinal = "ErrRun"
	r.callers[tid] = "CStartDoneErr"
	r.record("startCanceledInitial", tid, "")
}

func (r *procRecorder) startReject(tid int) {
	if err := r.p.Start(r.t.Context()); !errors.Is(err, process.ErrInvalidState) {
		r.t.Fatalf("startReject: Start() = %v, want ErrInvalidState", err)
	}
	r.callers[tid] = "CStartDoneErr"
	r.record("startReject", tid, "")
}

func (r *procRecorder) runnerEnterCBOk() {
	close(r.enterCB)
	synctest.Wait()
	r.pState = "StRunning"
	r.initClosed = true
	r.enteredCB = true
	r.runner = "RInCB"
	r.record("runnerEnterCBOk", 0, "")
}

func (r *procRecorder) runnerEnterCBAborted() {
	close(r.enterCB)
	synctest.Wait()
	r.enteredCB = true
	r.runner = "RUnwinding"
	r.record("runnerEnterCBAborted", 0, "")
}

func (r *procRecorder) runnerExitEarly(errTag string) {
	var err error
	if errTag == "ErrRun" {
		err = r.errRun
	}
	r.exitEarly <- err
	synctest.Wait()
	r.pState = "StStopped"
	r.bgCanceled = true
	r.doneClosed = true
	r.errFinal = errTag
	r.runner = "RDone"
	r.record("runnerExitEarly", 0, errTag)
}

func (r *procRecorder) runnerLeaveCB() {
	r.cbMu.Lock()
	cancel := r.cbCancel
	r.cbMu.Unlock()
	cancel()
	synctest.Wait()
	if r.pState == "StRunning" {
		r.pState = "StStopping"
	}
	r.runner = "RUnwinding"
	r.record("runnerLeaveCB", 0, "")
}

func (r *procRecorder) runnerFinish(errTag string) {
	var err error
	if errTag == "ErrRun" {
		err = r.errRun
	}
	r.finishCh <- err
	synctest.Wait()
	r.pState = "StStopped"
	r.bgCanceled = true
	r.doneClosed = true
	r.errFinal = errTag
	r.runner = "RDone"
	r.record("runnerFinish", 0, errTag)
}

func (r *procRecorder) startFinishOk(tid int) {
	if err := <-r.startResults[tid]; err != nil {
		r.t.Fatalf("startFinishOk: Start() = %v, want nil", err)
	}
	r.startCancels[tid]()
	r.callers[tid] = "CStartDoneOk"
	r.record("startFinishOk", tid, "")
}

func (r *procRecorder) startFinishDone(tid int) {
	if err := <-r.startResults[tid]; err == nil {
		r.t.Fatal("startFinishDone: Start() = nil, want non-nil")
	}
	r.startCancels[tid]()
	r.callers[tid] = "CStartDoneErr"
	r.record("startFinishDone", tid, "")
}

func (r *procRecorder) startCtxCancel(tid int) {
	r.escalated[tid] = true
	r.stopResults[tid] = r.startResults[tid]
	r.startCancels[tid]()
	synctest.Wait()

	if r.pState == "StStarting" || r.pState == "StRunning" {
		r.pState = "StStopping"
	}
	r.bgCanceled = true
	r.callers[tid] = "CStopWait"
	r.record("startCtxCancel", tid, "")
}

func (r *procRecorder) stopInitial(tid int) {
	if err := r.p.Stop(r.t.Context()); err != nil {
		r.t.Fatalf("stopInitial: Stop() = %v, want nil", err)
	}
	r.pState = "StStopped"
	r.doneClosed = true
	r.callers[tid] = "CStopDone"
	r.record("stopInitial", tid, "")
}

func (r *procRecorder) stopStarting(tid int) {
	ctx, cancel := context.WithCancel(r.t.Context())
	res := make(chan error, 1)
	r.stopCancels[tid] = cancel
	r.stopResults[tid] = res
	go func() { res <- r.p.Stop(ctx) }()
	synctest.Wait()

	r.pState = "StStopping"
	r.bgCanceled = true
	r.callers[tid] = "CStopWait"
	r.record("stopStarting", tid, "")
}

func (r *procRecorder) stopRunning(tid int) {
	ctx, cancel := context.WithCancel(r.t.Context())
	res := make(chan error, 1)
	r.stopCancels[tid] = cancel
	r.stopResults[tid] = res
	go func() { res <- r.p.Stop(ctx) }()
	synctest.Wait()

	r.pState = "StStopping"
	r.stopClosed = true
	r.callers[tid] = "CStopWait"
	r.record("stopRunning", tid, "")
}

func (r *procRecorder) stopJoin(tid int) {
	ctx, cancel := context.WithCancel(r.t.Context())
	res := make(chan error, 1)
	r.stopCancels[tid] = cancel
	r.stopResults[tid] = res
	go func() { res <- r.p.Stop(ctx) }()
	synctest.Wait()

	r.callers[tid] = "CStopWait"
	r.record("stopJoin", tid, "")
}

func (r *procRecorder) stopAlreadyStopped(tid int) {
	err := r.p.Stop(r.t.Context())
	if wantErr := r.errFinal != "ErrNone"; (err != nil) != wantErr {
		r.t.Fatalf("stopAlreadyStopped: Stop() = %v, wantErr=%v", err, wantErr)
	}
	r.callers[tid] = "CStopDone"
	r.record("stopAlreadyStopped", tid, "")
}

func (r *procRecorder) stopEscalate(tid int) {
	r.escalated[tid] = true
	r.stopCancels[tid]()
	synctest.Wait()
	r.bgCanceled = true
	r.record("stopEscalate", tid, "")
}

func (r *procRecorder) stopFinish(tid int) {
	err := <-r.stopResults[tid]
	if r.escalated[tid] {
		if !errors.Is(err, context.Canceled) {
			r.t.Fatalf("stopFinish escalated: err = %v, want context.Canceled", err)
		}
	} else if wantErr := r.errFinal != "ErrNone"; (err != nil) != wantErr {
		r.t.Fatalf("stopFinish: err = %v, wantErr=%v", err, wantErr)
	}
	if cancel := r.stopCancels[tid]; cancel != nil {
		cancel()
	}
	r.callers[tid] = "CStopDone"
	r.record("stopFinish", tid, "")
}

func (r *procRecorder) parentCancelStep() {
	r.parentCancel()
	synctest.Wait()
	r.bgCanceled = true
	r.record("parentCancel", 0, "")
}

func recordProcessHappyStopEscalate(t *testing.T) []goProcessFrame {
	t.Helper()
	r := newProcRecorder(t)
	defer r.cleanup()
	r.startBegin(1)
	r.runnerEnterCBOk()
	r.startFinishOk(1)
	r.stopRunning(2)
	r.stopEscalate(2)
	r.runnerLeaveCB()
	r.runnerFinish("ErrNone")
	r.stopFinish(2)
	return r.frames
}

func recordProcessStartAbortedAndJoin(t *testing.T) []goProcessFrame {
	t.Helper()
	r := newProcRecorder(t)
	defer r.cleanup()
	r.startBegin(1)
	r.stopStarting(2)
	r.runnerEnterCBAborted()
	r.runnerFinish("ErrRun")
	r.startFinishDone(1)
	r.stopFinish(2)
	return r.frames
}

func recordProcessEarlyExitAndParentCancel(t *testing.T) []goProcessFrame {
	t.Helper()
	r := newProcRecorder(t)
	defer r.cleanup()
	r.startBegin(1)
	r.startReject(2)
	r.parentCancelStep()
	r.runnerExitEarly("ErrEarlyExit")
	r.startFinishDone(1)
	return r.frames
}

func recordProcessStartCanceledInitial(t *testing.T) []goProcessFrame {
	t.Helper()
	r := newProcRecorder(t)
	defer r.cleanup()
	r.startCanceledInitial(1)
	r.stopAlreadyStopped(2)
	return r.frames
}

func recordProcessStopInitial(t *testing.T) []goProcessFrame {
	t.Helper()
	r := newProcRecorder(t)
	defer r.cleanup()
	r.stopInitial(1)
	r.startReject(2)
	return r.frames
}

func recordProcessStartCtxCancel(t *testing.T) []goProcessFrame {
	t.Helper()
	r := newProcRecorder(t)
	defer r.cleanup()
	r.startBegin(1)
	r.startCtxCancel(1)
	r.stopJoin(2)
	r.runnerExitEarly("ErrRun")
	r.stopFinish(1)
	r.stopFinish(2)
	return r.frames
}

func recordProcessRun(t *testing.T, rng *rand.Rand) []goProcessFrame {
	t.Helper()
	r := newProcRecorder(t)
	defer r.cleanup()

	type move struct {
		act string
		tid int
	}
	for range goProcessTraceSteps {
		var moves []move
		for tid := 1; tid <= 2; tid++ {
			switch r.callers[tid] {
			case "CIdle":
				switch r.pState {
				case "StInitial":
					moves = append(moves,
						move{"startBegin", tid},
						move{"startCanceledInitial", tid},
						move{"stopInitial", tid},
					)
				case "StStarting":
					moves = append(moves, move{"startReject", tid}, move{"stopStarting", tid})
				case "StRunning":
					moves = append(moves, move{"startReject", tid}, move{"stopRunning", tid})
				case "StStopping":
					moves = append(moves, move{"startReject", tid}, move{"stopJoin", tid})
				case "StStopped":
					moves = append(moves, move{"startReject", tid}, move{"stopAlreadyStopped", tid})
				}
			case "CStartWait":
				switch {
				case r.initClosed:
					moves = append(moves, move{"startFinishOk", tid})
				case r.doneClosed:
					moves = append(moves, move{"startFinishDone", tid})
				default:
					moves = append(moves, move{"startCtxCancel", tid})
				}
			case "CStopWait":
				if r.doneClosed {
					moves = append(moves, move{"stopFinish", tid})
				} else if !r.bgCanceled && r.stopCancels[tid] != nil {
					moves = append(moves, move{"stopEscalate", tid})
				}
			}
		}

		switch r.runner {
		case "RBeforeCB":
			if r.pState == "StStarting" {
				moves = append(moves, move{"runnerEnterCBOk", 0})
			}
			if r.pState == "StStopping" {
				moves = append(moves, move{"runnerEnterCBAborted", 0})
			}
			moves = append(moves, move{"runnerExitEarly", 0})
		case "RInCB":
			moves = append(moves, move{"runnerLeaveCB", 0})
		case "RUnwinding":
			moves = append(moves, move{"runnerFinish", 0})
		}
		if (r.pState == "StStarting" || r.pState == "StRunning" || r.pState == "StStopping") && !r.bgCanceled {
			moves = append(moves, move{"parentCancel", 0})
		}

		if len(moves) == 0 {
			break
		}
		m := moves[rng.IntN(len(moves))]
		switch m.act {
		case "startBegin":
			r.startBegin(m.tid)
		case "startCanceledInitial":
			r.startCanceledInitial(m.tid)
		case "startReject":
			r.startReject(m.tid)
		case "runnerEnterCBOk":
			r.runnerEnterCBOk()
		case "runnerEnterCBAborted":
			r.runnerEnterCBAborted()
		case "runnerExitEarly":
			if rng.IntN(2) == 0 {
				r.runnerExitEarly("ErrRun")
			} else {
				r.runnerExitEarly("ErrEarlyExit")
			}
		case "runnerLeaveCB":
			r.runnerLeaveCB()
		case "runnerFinish":
			if rng.IntN(2) == 0 {
				r.runnerFinish("ErrNone")
			} else {
				r.runnerFinish("ErrRun")
			}
		case "startFinishOk":
			r.startFinishOk(m.tid)
		case "startFinishDone":
			r.startFinishDone(m.tid)
		case "startCtxCancel":
			r.startCtxCancel(m.tid)
		case "stopInitial":
			r.stopInitial(m.tid)
		case "stopStarting":
			r.stopStarting(m.tid)
		case "stopRunning":
			r.stopRunning(m.tid)
		case "stopJoin":
			r.stopJoin(m.tid)
		case "stopAlreadyStopped":
			r.stopAlreadyStopped(m.tid)
		case "stopEscalate":
			r.stopEscalate(m.tid)
		case "stopFinish":
			r.stopFinish(m.tid)
		case "parentCancel":
			r.parentCancelStep()
		}
	}
	return r.frames
}
