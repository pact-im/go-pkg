package process_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

const (
	goGroupTraceSeeds = 10
	goGroupTraceSteps = 35
)

type goGroupMember struct {
	Stage       itfTag `json:"stage"`
	Entered     bool   `json:"entered"`
	ReadyClosed bool   `json:"readyClosed"`
	StopClosed  bool   `json:"stopClosed"`
	BgCanceled  bool   `json:"bgCanceled"`
	Err         itfTag `json:"err"`
}

type goGroupState struct {
	Mode             itfTag                        `json:"mode"`
	Coord            itfTag                        `json:"coord"`
	NextStart        itfInt                        `json:"nextStart"`
	StopCursor       itfInt                        `json:"stopCursor"`
	StartDone        bool                          `json:"startDone"`
	StartAborted     bool                          `json:"startAborted"`
	StartCtxCanceled bool                          `json:"startCtxCanceled"`
	ParentCanceled   bool                          `json:"parentCanceled"`
	FgCanceled       bool                          `json:"fgCanceled"`
	CBInvoked        bool                          `json:"cbInvoked"`
	CBDone           bool                          `json:"cbDone"`
	CBErr            itfTag                        `json:"cbErr"`
	StopErr          itfTag                        `json:"stopErr"`
	StartErr         itfTag                        `json:"startErr"`
	ResultErr        itfTag                        `json:"resultErr"`
	Members          itfMap[itfInt, goGroupMember] `json:"members"`
	StopOrder        []itfInt                      `json:"stopOrder"`
}

type goGroupParallelFrame struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		I   itfOption[itfInt] `json:"i"`
		Err itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State goGroupState `json:"groupParallelSmall::group::s"`
}

type goGroupSequentialFrame struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		I   itfOption[itfInt] `json:"i"`
		Err itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State goGroupState `json:"groupSequentialSmall::group::s"`
}

// TestRecordGroupGoTraces drives real [process.Parallel] and
// [process.Sequential] groups under [testing/synctest] and writes ITF traces
// to [testing.T.ArtifactDir] for reverse validation by Lean's `tracecheck
// --require-coverage` (`Go → Lean`).
func TestRecordGroupGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	t.Run("Parallel/scenarios", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			writeITFTrace(t, dir, "groupparallel_go_happy.itf.json", recordGroupParallelHappy(t))
		})
		synctest.Test(t, func(t *testing.T) {
			writeITFTrace(t, dir, "groupparallel_go_abort.itf.json", recordGroupParallelAbort(t))
		})
	})
	t.Run("Sequential/scenarios", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			writeITFTrace(t, dir, "groupsequential_go_lifo.itf.json", recordGroupSequentialLIFO(t))
		})
		synctest.Test(t, func(t *testing.T) {
			writeITFTrace(t, dir, "groupsequential_go_crash.itf.json", recordGroupSequentialCrash(t))
		})
	})
	for seed := range uint64(goGroupTraceSeeds) {
		t.Run(fmt.Sprintf("Parallel/seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0x6001))
				writeITFTrace(t, dir, fmt.Sprintf("groupparallel_go%d.itf.json", seed), recordGroupParallelRand(t, rng))
			})
		})
		t.Run(fmt.Sprintf("Sequential/seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0x6002))
				writeITFTrace(t, dir, fmt.Sprintf("groupsequential_go%d.itf.json", seed), recordGroupSequentialRand(t, rng))
			})
		})
	}
}

type groupDepTrack struct {
	stage       string
	entered     bool
	readyClosed bool
	stopClosed  bool
	bgCanceled  bool
	err         string
}

type groupDepCtl struct {
	enterCh        chan struct{}
	earlyCh        chan error
	unspawnedAbort chan struct{}
	finishCh       chan error
	inUnwind       chan struct{}
	mu             sync.Mutex
	cbCancel       context.CancelFunc
}

type groupRecorder struct {
	t        *testing.T
	parallel bool
	errFail  error

	parentCtx    context.Context
	parentCancel context.CancelFunc
	ctls         [2]*groupDepCtl
	runner       process.Runner
	cbEntered    chan struct{}
	cbRelease    chan error
	fgCtxCh      chan context.Context
	runDone      chan error
	runStarted   bool
	runFinished  bool

	mu        sync.Mutex
	stopOrder []int
	cbInvoked bool

	coord            string
	nextStart        int
	stopCursor       int
	startDone        bool
	startAborted     bool
	startCtxCanceled bool
	parentCanceled   bool
	fgCanceled       bool
	cbInvokedModel   bool
	cbDone           bool
	cbErr            string
	stopErr          string
	startErr         string
	resultErr        string
	members          [2]groupDepTrack
	modelStopOrder   []itfInt

	pFrames []goGroupParallelFrame
	sFrames []goGroupSequentialFrame
}

func newGroupRecorder(t *testing.T, parallel bool) *groupRecorder {
	t.Helper()
	parentCtx, parentCancel := context.WithCancel(t.Context())
	r := &groupRecorder{
		t:            t,
		parallel:     parallel,
		errFail:      errors.New("go group err"),
		parentCtx:    parentCtx,
		parentCancel: parentCancel,
		cbEntered:    make(chan struct{}),
		cbRelease:    make(chan error, 1),
		fgCtxCh:      make(chan context.Context, 1),
		runDone:      make(chan error, 1),
		coord:        "GInit",
		stopCursor:   -1,
		cbErr:        "ErrNone",
		stopErr:      "ErrNone",
		startErr:     "ErrNone",
		resultErr:    "ErrNone",
	}
	deps := make([]process.Runner, 2)
	for idx := range 2 {
		r.members[idx] = groupDepTrack{stage: "DIdle", err: "ErrNone"}
		c := &groupDepCtl{
			enterCh:        make(chan struct{}),
			earlyCh:        make(chan error, 1),
			unspawnedAbort: make(chan struct{}),
			finishCh:       make(chan error, 1),
			inUnwind:       make(chan struct{}),
		}
		r.ctls[idx] = c
		deps[idx] = process.RunnerFunc(func(_ context.Context, callback process.Callback) error {
			select {
			case <-c.enterCh:
			case <-c.unspawnedAbort:
				return nil
			case err := <-c.earlyCh:
				r.mu.Lock()
				r.stopOrder = append(r.stopOrder, idx)
				r.mu.Unlock()
				return err
			}
			cbCtx, cancel := context.WithCancel(t.Context())
			c.mu.Lock()
			c.cbCancel = cancel
			c.mu.Unlock()
			defer cancel()

			_ = callback(cbCtx)
			close(c.inUnwind)
			err := <-c.finishCh
			r.mu.Lock()
			r.stopOrder = append(r.stopOrder, idx)
			r.mu.Unlock()
			return err
		})
	}
	if parallel {
		r.runner = process.Parallel(deps...)
	} else {
		r.runner = process.Sequential(deps...)
	}
	r.record("init", -1, "")
	return r
}

func (r *groupRecorder) startRun() {
	if r.runStarted {
		return
	}
	r.runStarted = true
	go func() {
		r.runDone <- r.runner.Run(r.parentCtx, func(ctx context.Context) error {
			r.mu.Lock()
			r.cbInvoked = true
			r.mu.Unlock()
			r.fgCtxCh <- ctx
			close(r.cbEntered)
			return <-r.cbRelease
		})
	}()
	synctest.Wait()
}

func (r *groupRecorder) cleanup() {
	select {
	case r.cbRelease <- nil:
	default:
	}
	for _, c := range r.ctls {
		select {
		case c.earlyCh <- r.errFail:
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
	r.parentCancel()
	if r.runStarted && !r.runFinished {
		err := <-r.runDone
		_ = err
	}
	synctest.Wait()
}

func (r *groupRecorder) state() goGroupState {
	mode := "ModeSequential"
	if r.parallel {
		mode = "ModeParallel"
	}
	members := make(itfMap[itfInt, goGroupMember], 2)
	for i := range 2 {
		m := r.members[i]
		members[itfInt(i)] = goGroupMember{
			Stage:       itfUnitTag(m.stage),
			Entered:     m.entered,
			ReadyClosed: m.readyClosed,
			StopClosed:  m.stopClosed,
			BgCanceled:  m.bgCanceled,
			Err:         itfUnitTag(m.err),
		}
	}
	stopOrd := slices.Clone(r.modelStopOrder)
	if stopOrd == nil {
		stopOrd = []itfInt{}
	}
	return goGroupState{
		Mode:             itfUnitTag(mode),
		Coord:            itfUnitTag(r.coord),
		NextStart:        itfInt(r.nextStart),
		StopCursor:       itfInt(r.stopCursor),
		StartDone:        r.startDone,
		StartAborted:     r.startAborted,
		StartCtxCanceled: r.startCtxCanceled,
		ParentCanceled:   r.parentCanceled,
		FgCanceled:       r.fgCanceled,
		CBInvoked:        r.cbInvokedModel,
		CBDone:           r.cbDone,
		CBErr:            itfUnitTag(r.cbErr),
		StopErr:          itfUnitTag(r.stopErr),
		StartErr:         itfUnitTag(r.startErr),
		ResultErr:        itfUnitTag(r.resultErr),
		Members:          members,
		StopOrder:        stopOrd,
	}
}

func (r *groupRecorder) record(act string, depIdx int, errTag string) {
	st := r.state()
	if r.parallel {
		var f goGroupParallelFrame
		f.Action = act
		if depIdx >= 0 {
			f.Picks.I = itfSome(itfInt(depIdx))
		}
		if errTag != "" {
			f.Picks.Err = itfSome(itfUnitTag(errTag))
		}
		f.State = st
		r.pFrames = append(r.pFrames, f)
	} else {
		var f goGroupSequentialFrame
		f.Action = act
		if depIdx >= 0 {
			f.Picks.I = itfSome(itfInt(depIdx))
		}
		if errTag != "" {
			f.Picks.Err = itfSome(itfUnitTag(errTag))
		}
		f.State = st
		r.sFrames = append(r.sFrames, f)
	}
}

func firstNonErr(a, b, c string) string {
	if a != "ErrNone" {
		return a
	}
	if b != "ErrNone" {
		return b
	}
	return c
}

func (r *groupRecorder) coordSpawnAll() {
	r.startRun()
	r.coord = "GStarting"
	r.nextStart = 2
	for i := range 2 {
		r.members[i].stage = "DStarting"
	}
	r.record("coordSpawnAll", -1, "")
}

func (r *groupRecorder) coordSpawnNext() {
	r.startRun()
	i := r.nextStart
	r.coord = "GStarting"
	r.nextStart = i + 1
	r.members[i].stage = "DStarting"
	r.record("coordSpawnNext", -1, "")
}

func (r *groupRecorder) depEnterCBOk(i int) {
	close(r.ctls[i].enterCh)
	synctest.Wait()
	r.members[i].stage = "DRunning"
	r.members[i].entered = true
	r.members[i].readyClosed = true
	r.record("depEnterCBOk", i, "")
}

func (r *groupRecorder) depEnterCBAborted(i int) {
	close(r.ctls[i].enterCh)
	synctest.Wait()
	r.members[i].stage = "DUnwinding"
	r.record("depEnterCBAborted", i, "")
}

func (r *groupRecorder) depExitEarly(i int) {
	r.ctls[i].earlyCh <- r.errFail
	synctest.Wait()
	if !r.startDone {
		r.startAborted = true
		r.startCtxCanceled = true
	}
	r.members[i].stage = "DDone"
	r.members[i].readyClosed = true
	r.members[i].bgCanceled = true
	r.members[i].err = "ErrFail"
	r.record("depExitEarly", i, "ErrFail")
}

func (r *groupRecorder) depCrashRunning(i int) {
	r.ctls[i].mu.Lock()
	cancel := r.ctls[i].cbCancel
	r.ctls[i].mu.Unlock()
	cancel()
	synctest.Wait()
	if !r.startDone {
		r.startAborted = true
		r.startCtxCanceled = true
	}
	r.fgCanceled = true
	r.members[i].stage = "DWaitCB"
	r.record("depCrashRunning", i, "")
}

func (r *groupRecorder) depObserveStop(i int) {
	select {
	case <-r.ctls[i].inUnwind:
	default:
		r.t.Fatalf("depObserveStop(%d): dep not unwinding", i)
	}
	r.members[i].stage = "DUnwinding"
	r.record("depObserveStop", i, "")
}

func (r *groupRecorder) depResumeUnwind(i int) {
	select {
	case <-r.ctls[i].inUnwind:
	default:
		r.t.Fatalf("depResumeUnwind(%d): dep not unwinding", i)
	}
	r.members[i].stage = "DUnwinding"
	r.record("depResumeUnwind", i, "")
}

func (r *groupRecorder) depFinish(i int, errTag string) {
	var err error
	if errTag == "ErrFail" {
		err = r.errFail
	}
	r.ctls[i].finishCh <- err
	synctest.Wait()
	r.members[i].stage = "DDone"
	r.members[i].readyClosed = true
	r.members[i].bgCanceled = true
	r.members[i].err = errTag
	r.record("depFinish", i, errTag)
}

func (r *groupRecorder) parentCancelStep() {
	r.parentCancel()
	synctest.Wait()
	r.parentCanceled = true
	r.startCtxCanceled = true
	r.fgCanceled = true
	r.record("parentCancel", -1, "")
}

func (r *groupRecorder) coordStartOk() {
	select {
	case <-r.cbEntered:
	default:
		r.t.Fatal("coordStartOk: callback not invoked")
	}
	r.coord = "GInCB"
	r.startDone = true
	r.cbInvokedModel = true
	r.record("coordStartOk", -1, "")
}

func (r *groupRecorder) coordStartAbort() {
	r.startRun()
	for idx := r.nextStart; idx < 2; idx++ {
		select {
		case <-r.ctls[idx].unspawnedAbort:
		default:
			close(r.ctls[idx].unspawnedAbort)
		}
	}
	synctest.Wait()
	r.coord = "GStopping"
	r.startDone = true
	r.startAborted = true
	r.cbDone = true
	r.startErr = "ErrFail"
	r.stopCursor = r.nextStart - 1
	for i := range r.nextStart {
		if !r.members[i].entered {
			r.members[i].bgCanceled = true
		} else if r.parallel {
			r.members[i].stopClosed = true
		}
	}
	r.record("coordStartAbort", -1, "")
}

func (r *groupRecorder) coordFinishCB(errTag string) {
	var err error
	if errTag == "ErrFail" {
		err = r.errFail
	}
	r.cbRelease <- err
	synctest.Wait()
	r.coord = "GStopping"
	r.cbDone = true
	r.cbErr = errTag
	r.stopCursor = r.nextStart - 1
	if r.parallel {
		for i := range 2 {
			r.members[i].stopClosed = true
		}
	}
	r.record("coordFinishCB", -1, errTag)
}

func (r *groupRecorder) coordSeqIssueStop() {
	i := r.stopCursor
	r.members[i].stopClosed = true
	synctest.Wait()
	r.record("coordSeqIssueStop", -1, "")
}

func (r *groupRecorder) coordSeqAdvanceStop() {
	i := r.stopCursor
	if r.members[i].err != "ErrNone" {
		r.stopErr = "ErrFail"
	}
	r.stopCursor = i - 1
	r.modelStopOrder = append(r.modelStopOrder, itfInt(i))
	synctest.Wait()
	r.record("coordSeqAdvanceStop", -1, "")
}

func (r *groupRecorder) coordForceStop(i int) {
	r.members[i].bgCanceled = true
	synctest.Wait()
	r.record("coordForceStop", i, "")
}

func (r *groupRecorder) coordFinish() {
	gotErr := <-r.runDone
	r.runFinished = true
	finalStopErr := r.stopErr
	if r.parallel {
		finalStopErr = "ErrNone"
		for i := range r.nextStart {
			if r.members[i].err != "ErrNone" {
				finalStopErr = "ErrFail"
			}
		}
	}
	r.coord = "GDone"
	r.stopErr = finalStopErr
	r.resultErr = firstNonErr(r.cbErr, finalStopErr, r.startErr)
	wantErr := r.resultErr != "ErrNone"
	if (gotErr != nil) != wantErr {
		r.t.Fatalf("coordFinish: Run() = %v, wantErr=%v", gotErr, wantErr)
	}
	r.record("coordFinish", -1, "")
}

func recordGroupParallelHappy(t *testing.T) []goGroupParallelFrame {
	t.Helper()
	r := newGroupRecorder(t, true)
	defer r.cleanup()
	r.coordSpawnAll()
	r.depEnterCBOk(0)
	r.depEnterCBOk(1)
	r.coordStartOk()
	r.depCrashRunning(0)
	r.parentCancelStep()
	r.coordFinishCB("ErrNone")
	r.coordForceStop(0)
	r.depResumeUnwind(0)
	r.depObserveStop(1)
	r.depFinish(0, "ErrFail")
	r.depFinish(1, "ErrNone")
	r.coordFinish()
	return r.pFrames
}

func recordGroupParallelAbort(t *testing.T) []goGroupParallelFrame {
	t.Helper()
	r := newGroupRecorder(t, true)
	defer r.cleanup()
	r.coordSpawnAll()
	r.depExitEarly(0)
	r.coordStartAbort()
	r.depEnterCBAborted(1)
	r.depFinish(1, "ErrNone")
	r.coordFinish()
	return r.pFrames
}

func recordGroupSequentialLIFO(t *testing.T) []goGroupSequentialFrame {
	t.Helper()
	r := newGroupRecorder(t, false)
	defer r.cleanup()
	r.coordSpawnNext()
	r.depEnterCBOk(0)
	r.coordSpawnNext()
	r.depEnterCBOk(1)
	r.coordStartOk()
	r.coordFinishCB("ErrNone")
	r.coordSeqIssueStop()
	r.depObserveStop(1)
	r.depFinish(1, "ErrNone")
	r.coordSeqAdvanceStop()
	r.coordSeqIssueStop()
	r.depObserveStop(0)
	r.depFinish(0, "ErrNone")
	r.coordSeqAdvanceStop()
	r.coordFinish()
	return r.sFrames
}

func recordGroupSequentialCrash(t *testing.T) []goGroupSequentialFrame {
	t.Helper()
	r := newGroupRecorder(t, false)
	defer r.cleanup()
	r.coordSpawnNext()
	r.depEnterCBOk(0)
	r.coordSpawnNext()
	r.depCrashRunning(0)
	r.coordStartAbort()
	r.depEnterCBAborted(1)
	r.depFinish(1, "ErrNone")
	r.coordSeqAdvanceStop()
	r.coordSeqIssueStop()
	r.depResumeUnwind(0)
	r.depFinish(0, "ErrFail")
	r.coordSeqAdvanceStop()
	r.coordFinish()
	return r.sFrames
}

func (r *groupRecorder) driveRandom(rng *rand.Rand) {
	type move struct {
		act string
		i   int
	}
	for range goGroupTraceSteps {
		if r.coord == "GDone" {
			break
		}
		var moves []move
		if r.coord == "GInit" && r.parallel && !r.startCtxCanceled {
			moves = append(moves, move{"coordSpawnAll", -1})
		}
		if !r.parallel && (r.coord == "GInit" || r.coord == "GStarting") &&
			!r.startAborted && !r.startCtxCanceled && r.nextStart < 2 &&
			(r.nextStart == 0 || r.members[r.nextStart-1].readyClosed) {
			moves = append(moves, move{"coordSpawnNext", -1})
		}
		if r.coord == "GStarting" && r.nextStart == 2 && !r.startAborted && !r.startCtxCanceled &&
			r.members[0].readyClosed && r.members[0].entered &&
			r.members[1].readyClosed && r.members[1].entered {
			moves = append(moves, move{"coordStartOk", -1})
		}
		// Avoid coordStartAbort when all deps already entered (in Go, synctest
		// transitions immediately to callback as soon as both deps enter).
		allEntered := r.nextStart == 2 && r.members[0].entered && r.members[1].entered
		if (r.coord == "GStarting" || (r.coord == "GInit" && r.parentCanceled)) &&
			(r.startAborted || r.startCtxCanceled) && !allEntered {
			moves = append(moves, move{"coordStartAbort", -1})
		}
		if r.coord == "GInCB" {
			moves = append(moves, move{"coordFinishCB", -1})
		}
		if r.coord == "GStopping" && !r.parallel && r.stopCursor >= 0 {
			i := r.stopCursor
			m := r.members[i]
			if m.entered && !m.stopClosed {
				moves = append(moves, move{"coordSeqIssueStop", -1})
			}
			if m.stage == "DDone" && (!m.entered || m.stopClosed) {
				moves = append(moves, move{"coordSeqAdvanceStop", -1})
			}
		}
		if r.coord == "GStopping" && (r.parallel || r.stopCursor < 0) {
			allDone := true
			for i := range r.nextStart {
				if r.members[i].stage != "DDone" {
					allDone = false
				}
			}
			if allDone {
				moves = append(moves, move{"coordFinish", -1})
			}
		}
		if !r.parentCanceled && r.coord != "GDone" {
			moves = append(moves, move{"parentCancel", -1})
		}
		for i := range 2 {
			m := r.members[i]
			switch m.stage {
			case "DStarting":
				if !r.startAborted {
					moves = append(moves, move{"depEnterCBOk", i})
				} else {
					moves = append(moves, move{"depEnterCBAborted", i})
				}
				moves = append(moves, move{"depExitEarly", i})
			case "DRunning":
				moves = append(moves, move{"depCrashRunning", i})
				if m.stopClosed {
					moves = append(moves, move{"depObserveStop", i})
				}
			case "DWaitCB":
				if m.stopClosed {
					moves = append(moves, move{"depResumeUnwind", i})
				}
			case "DUnwinding":
				moves = append(moves, move{"depFinish", i})
			}
			if r.coord == "GStopping" && r.parentCanceled && i < r.nextStart && m.stage != "DDone" && !m.bgCanceled {
				moves = append(moves, move{"coordForceStop", i})
			}
		}

		if len(moves) == 0 {
			break
		}
		mv := moves[rng.IntN(len(moves))]
		switch mv.act {
		case "coordSpawnAll":
			r.coordSpawnAll()
		case "coordSpawnNext":
			r.coordSpawnNext()
		case "depEnterCBOk":
			r.depEnterCBOk(mv.i)
		case "depEnterCBAborted":
			r.depEnterCBAborted(mv.i)
		case "depExitEarly":
			r.depExitEarly(mv.i)
		case "depCrashRunning":
			r.depCrashRunning(mv.i)
		case "depObserveStop":
			r.depObserveStop(mv.i)
		case "depResumeUnwind":
			r.depResumeUnwind(mv.i)
		case "depFinish":
			if rng.IntN(2) == 0 {
				r.depFinish(mv.i, "ErrNone")
			} else {
				r.depFinish(mv.i, "ErrFail")
			}
		case "parentCancel":
			r.parentCancelStep()
		case "coordStartOk":
			r.coordStartOk()
		case "coordStartAbort":
			r.coordStartAbort()
		case "coordFinishCB":
			if rng.IntN(2) == 0 {
				r.coordFinishCB("ErrNone")
			} else {
				r.coordFinishCB("ErrFail")
			}
		case "coordSeqIssueStop":
			r.coordSeqIssueStop()
		case "coordSeqAdvanceStop":
			r.coordSeqAdvanceStop()
		case "coordForceStop":
			r.coordForceStop(mv.i)
		case "coordFinish":
			r.coordFinish()
		}
	}
}

func recordGroupParallelRand(t *testing.T, rng *rand.Rand) []goGroupParallelFrame {
	t.Helper()
	r := newGroupRecorder(t, true)
	defer r.cleanup()
	r.driveRandom(rng)
	return r.pFrames
}

func recordGroupSequentialRand(t *testing.T, rng *rand.Rand) []goGroupSequentialFrame {
	t.Helper()
	r := newGroupRecorder(t, false)
	defer r.cleanup()
	r.driveRandom(rng)
	return r.sFrames
}
