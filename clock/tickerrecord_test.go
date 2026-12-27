package clock_test

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

const (
	goTickerTraceSeeds = 20
	goTickerTraceSteps = 40
)

type goTickerEvent struct {
	Gen       itfInt `json:"gen"`
	Step      itfInt `json:"step"`
	State     itfTag `json:"state"`
	TickStage itfTag `json:"tickStage"`
}

type goTickerState struct {
	Gen          itfInt                        `json:"gen"`
	StepNum      itfInt                        `json:"stepNum"`
	InstalledE   itfTag                        `json:"installedE"`
	Ch           itfTag                        `json:"ch"`
	LastRecvStep itfInt                        `json:"lastRecvStep"`
	NextEid      itfInt                        `json:"nextEid"`
	Events       itfMap[itfInt, goTickerEvent] `json:"events"`
	Threads      itfMap[itfInt, itfTag]        `json:"threads"`
}

type goTickerFrame struct {
	Action string                       `json:"mbt::actionTaken"`
	Picks  map[string]itfOption[itfInt] `json:"mbt::nondetPicks"`
	State  goTickerState                `json:"tickerSmall::ticker::s"`
}

// TestRecordTickerGoTraces drives the real zero-goroutine portable
// [clock.Clock.Ticker] over [replayScheduler] under [testing/synctest] and
// writes ITF traces to [testing.T.ArtifactDir] for reverse validation by Lean's
// `tracecheck --require-coverage` (`Go → Lean`).
func TestRecordTickerGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	t.Run("races", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			frames := recordTickerRaces(t)
			writeITFTrace(t, dir, "ticker_go_races.itf.json", frames)
		})
	})
	for seed := range uint64(goTickerTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0x71C4))
				frames := recordTickerRun(t, rng)
				writeITFTrace(t, dir, fmt.Sprintf("ticker_go%d.itf.json", seed), frames)
			})
		})
	}
}

type tickerEventTrack struct {
	gen       int
	step      int
	state     string
	tickStage string
	nextStep  int
	nextEid   int
}

type tickerRecorder struct {
	t            *testing.T
	s            *replayScheduler
	tk           clock.Ticker
	gen          int
	stepNum      int
	installedE   int
	chFull       bool
	chGen        int
	chStep       int
	chTS         int
	lastRecvStep int
	nextEid      int
	events       map[int]*tickerEventTrack
	threads      map[int]*timerThreadState
	frames       []goTickerFrame
}

func newTickerRecorder(t *testing.T) *tickerRecorder {
	t.Helper()
	s := newReplayScheduler()
	tk := clock.New(s).Ticker(time.Hour)
	tk.Stop()
	s.arm()

	r := &tickerRecorder{
		t:       t,
		s:       s,
		tk:      tk,
		nextEid: 1,
		events:  make(map[int]*tickerEventTrack),
		threads: map[int]*timerThreadState{
			1: {op: "Idle"},
			2: {op: "Idle"},
		},
	}
	r.frames = []goTickerFrame{r.snapshot("init", "", 0)}
	return r
}

func (r *tickerRecorder) cleanup() {
	r.s.drainAll()
	synctest.Wait()
	r.tk.Stop()
	synctest.Wait()
}

func (r *tickerRecorder) tickStageTag(ev *tickerEventTrack) itfTag {
	switch ev.tickStage {
	case "TickNone":
		return itfUnitTag("TickNone")
	case "TickPending":
		return itfUnitTag("TickPending")
	case "TickNeedSchedule":
		return itfValueTag("TickNeedSchedule", struct {
			NextStep itfInt `json:"nextStep"`
		}{itfInt(ev.nextStep)})
	case "TickNeedCommit":
		return itfValueTag("TickNeedCommit", struct {
			NextStep itfInt `json:"nextStep"`
			NextEid  itfInt `json:"nextEid"`
		}{itfInt(ev.nextStep), itfInt(ev.nextEid)})
	case "TickCancelNew":
		return itfValueTag("TickCancelNew", struct {
			NextEid itfInt `json:"nextEid"`
		}{itfInt(ev.nextEid)})
	case "TickDone":
		return itfUnitTag("TickDone")
	default:
		r.t.Fatalf("unknown tick stage %q", ev.tickStage)
		return itfTag{}
	}
}

func (r *tickerRecorder) threadTag(th *timerThreadState) itfTag {
	switch th.op {
	case "Idle":
		return itfUnitTag("Idle")
	case "ResetCancelOld":
		return itfValueTag("ResetCancelOld", struct {
			Gen  itfInt `json:"gen"`
			OldE itfInt `json:"oldE"`
		}{itfInt(th.gen), itfInt(th.oldE)})
	case "ResetSchedule":
		return itfValueTag("ResetSchedule", struct {
			Gen itfInt `json:"gen"`
		}{itfInt(th.gen)})
	case "ResetInstall":
		return itfValueTag("ResetInstall", struct {
			Gen itfInt `json:"gen"`
			Eid itfInt `json:"eid"`
		}{itfInt(th.gen), itfInt(th.eid)})
	case "ResetCancelNew":
		return itfValueTag("ResetCancelNew", struct {
			Eid itfInt `json:"eid"`
		}{itfInt(th.eid)})
	case "StopCancelOld":
		return itfValueTag("StopCancelOld", struct {
			OldE itfInt `json:"oldE"`
		}{itfInt(th.oldE)})
	default:
		r.t.Fatalf("unknown thread op %q", th.op)
		return itfTag{}
	}
}

func (r *tickerRecorder) snapshot(act, pickKey string, pickVal int) goTickerFrame {
	r.t.Helper()
	if got := len(r.tk.C()) > 0; got != r.chFull {
		r.t.Fatalf("after %s: chan full=%v, want %v", act, got, r.chFull)
	}

	instTag := itfUnitTag("NoEid")
	if r.installedE > 0 {
		instTag = itfValueTag("SomeEid", itfInt(r.installedE))
	}
	chTag := itfUnitTag("ChEmpty")
	if r.chFull {
		chTag = itfValueTag("ChFull", struct {
			Gen  itfInt `json:"gen"`
			Step itfInt `json:"step"`
			TS   itfInt `json:"ts"`
		}{itfInt(r.chGen), itfInt(r.chStep), itfInt(r.chTS)})
	}

	evs := make(itfMap[itfInt, goTickerEvent], len(r.events))
	for eid, ev := range r.events {
		evs[itfInt(eid)] = goTickerEvent{
			Gen:       itfInt(ev.gen),
			Step:      itfInt(ev.step),
			State:     itfUnitTag(ev.state),
			TickStage: r.tickStageTag(ev),
		}
	}
	ths := make(itfMap[itfInt, itfTag], len(r.threads))
	for tid, th := range r.threads {
		ths[itfInt(tid)] = r.threadTag(th)
	}

	picks := map[string]itfOption[itfInt]{"tid": {}, "eid": {}}
	if pickKey != "" {
		picks[pickKey] = itfSome(itfInt(pickVal))
	}

	return goTickerFrame{
		Action: act,
		Picks:  picks,
		State: goTickerState{
			Gen:          itfInt(r.gen),
			StepNum:      itfInt(r.stepNum),
			InstalledE:   instTag,
			Ch:           chTag,
			LastRecvStep: itfInt(r.lastRecvStep),
			NextEid:      itfInt(r.nextEid),
			Events:       evs,
			Threads:      ths,
		},
	}
}

func (r *tickerRecorder) verifyEvents(act string) {
	r.t.Helper()
	for eid, ev := range r.events {
		r.s.mu.Lock()
		realEv := r.s.events[eid]
		r.s.mu.Unlock()
		if realEv == nil {
			r.t.Fatalf("%s: missing Go event %d", act, eid)
		}
		var want scriptedEventState
		switch ev.state {
		case "EvActive":
			want = evActive
		case "EvStopped":
			want = evStopped
		case "EvFired":
			want = evFired
		}
		if got := realEv.State(); got != want {
			r.t.Fatalf("%s: event %d state=%v, want %v", act, eid, got, want)
		}
	}
}

func (r *tickerRecorder) record(act, pickKey string, pickVal int) {
	r.verifyEvents(act)
	r.frames = append(r.frames, r.snapshot(act, pickKey, pickVal))
}

func (r *tickerRecorder) resetStart(tid int) {
	owner := ownerKey{kind: "thread", id: tid}
	r.s.mu.Lock()
	r.s.nextSchedOwner = owner
	r.s.nextStopOwner = owner
	r.s.mu.Unlock()
	go r.tk.Reset(time.Second)
	synctest.Wait()

	r.gen++
	r.stepNum = 1
	oldE := r.installedE
	r.installedE = 0
	r.chFull = false
	r.lastRecvStep = 0
	if oldE > 0 {
		r.threads[tid] = &timerThreadState{op: "ResetCancelOld", gen: r.gen, oldE: oldE}
	} else {
		r.threads[tid] = &timerThreadState{op: "ResetSchedule", gen: r.gen}
	}
	r.record("resetStart", "tid", tid)
}

func (r *tickerRecorder) resetCancelOld(tid int) {
	th := r.threads[tid]
	owner := ownerKey{kind: "thread", id: tid}
	r.s.releaseStopGate(r.t, owner, new(owner))
	if r.events[th.oldE].state == "EvActive" {
		r.events[th.oldE].state = "EvStopped"
	}
	r.threads[tid] = &timerThreadState{op: "ResetSchedule", gen: th.gen}
	r.record("resetCancelOld", "tid", tid)
}

func (r *tickerRecorder) resetSchedule(tid int) {
	th := r.threads[tid]
	r.s.releaseGate(r.t, r.s.schedEntry, ownerKey{kind: "thread", id: tid}, "Schedule entry")
	eid := r.nextEid
	r.nextEid++
	r.events[eid] = &tickerEventTrack{
		gen:       th.gen,
		step:      1,
		state:     "EvActive",
		tickStage: "TickNone",
	}
	r.threads[tid] = &timerThreadState{op: "ResetInstall", gen: th.gen, eid: eid}
	r.record("resetSchedule", "tid", tid)
}

func (r *tickerRecorder) resetInstall(tid int) {
	th := r.threads[tid]
	r.s.releaseSchedRet(r.t, ownerKey{kind: "thread", id: tid})
	if r.gen == th.gen && r.stepNum == 1 {
		r.installedE = th.eid
		r.threads[tid] = &timerThreadState{op: "Idle"}
	} else {
		r.threads[tid] = &timerThreadState{op: "ResetCancelNew", eid: th.eid}
	}
	r.record("resetInstall", "tid", tid)
}

func (r *tickerRecorder) resetCancelNew(tid int) {
	th := r.threads[tid]
	r.s.releaseStopGate(r.t, ownerKey{kind: "thread", id: tid}, nil)
	if r.events[th.eid].state == "EvActive" {
		r.events[th.eid].state = "EvStopped"
	}
	r.threads[tid] = &timerThreadState{op: "Idle"}
	r.record("resetCancelNew", "tid", tid)
}

func (r *tickerRecorder) stopStart(tid int) {
	r.s.mu.Lock()
	r.s.nextStopOwner = ownerKey{kind: "thread", id: tid}
	r.s.mu.Unlock()
	go r.tk.Stop()
	synctest.Wait()

	r.gen++
	r.stepNum = 0
	oldE := r.installedE
	r.installedE = 0
	r.chFull = false
	r.lastRecvStep = 0
	if oldE == 0 {
		r.threads[tid] = &timerThreadState{op: "Idle"}
	} else {
		r.threads[tid] = &timerThreadState{op: "StopCancelOld", oldE: oldE}
	}
	r.record("stopStart", "tid", tid)
}

func (r *tickerRecorder) stopCancelOld(tid int) {
	th := r.threads[tid]
	r.s.releaseStopGate(r.t, ownerKey{kind: "thread", id: tid}, nil)
	if r.events[th.oldE].state == "EvActive" {
		r.events[th.oldE].state = "EvStopped"
	}
	r.threads[tid] = &timerThreadState{op: "Idle"}
	r.record("stopCancelOld", "tid", tid)
}

func (r *tickerRecorder) schedExpire(eid int) {
	r.s.expire(r.t, eid)
	r.events[eid].state = "EvFired"
	r.events[eid].tickStage = "TickPending"
	r.record("schedExpire", "eid", eid)
}

func (r *tickerRecorder) tickBegin(eid int) {
	ev := r.events[eid]
	ts := time.Unix(int64(ev.gen)*1000+int64(ev.step), 0).UTC()
	r.s.mu.Lock()
	r.s.nextSchedOwner = ownerKey{kind: "tick", id: eid}
	cb := r.s.pendingCB[eid]
	delete(r.s.pendingCB, eid)
	r.s.mu.Unlock()
	go cb(ts)
	synctest.Wait()

	if r.gen == ev.gen && r.stepNum == ev.step {
		r.stepNum = ev.step + 1
		r.installedE = 0
		ev.tickStage = "TickNeedSchedule"
		ev.nextStep = ev.step + 1
	} else {
		ev.tickStage = "TickDone"
	}
	r.record("tickBegin", "eid", eid)
}

func (r *tickerRecorder) tickSchedule(eid int) {
	ev := r.events[eid]
	r.s.releaseGate(r.t, r.s.schedEntry, ownerKey{kind: "tick", id: eid}, "Schedule entry")
	newEid := r.nextEid
	r.nextEid++
	r.events[newEid] = &tickerEventTrack{
		gen:       ev.gen,
		step:      ev.nextStep,
		state:     "EvActive",
		tickStage: "TickNone",
	}
	ev.tickStage = "TickNeedCommit"
	ev.nextEid = newEid
	r.record("tickSchedule", "eid", eid)
}

func (r *tickerRecorder) tickCommit(eid int) {
	ev := r.events[eid]
	r.s.releaseSchedRet(r.t, ownerKey{kind: "tick", id: eid})
	if r.gen == ev.gen && r.stepNum == ev.nextStep {
		r.installedE = ev.nextEid
		if !r.chFull {
			r.chFull = true
			r.chGen = ev.gen
			r.chStep = ev.step
			r.chTS = ev.step
		}
		ev.tickStage = "TickDone"
	} else {
		ev.tickStage = "TickCancelNew"
	}
	r.record("tickCommit", "eid", eid)
}

func (r *tickerRecorder) tickCancelNew(eid int) {
	ev := r.events[eid]
	r.s.releaseStopGate(r.t, ownerKey{kind: "tick", id: eid}, nil)
	if r.events[ev.nextEid].state == "EvActive" {
		r.events[ev.nextEid].state = "EvStopped"
	}
	ev.tickStage = "TickDone"
	r.record("tickCancelNew", "eid", eid)
}

func (r *tickerRecorder) recv() {
	expectChan(r.t, r.tk.C(), time.Unix(int64(r.chGen)*1000+int64(r.chStep), 0).UTC())
	r.chFull = false
	r.lastRecvStep = r.chStep
	r.record("recv", "", 0)
}

// recordTickerRaces deterministically hits every Lean Ticker Step constructor,
// including overtaken tick commit cancel, stale tick begin, reset-cancels-old,
// reset-install-cancel, and stop-cancels-old.
func recordTickerRaces(t *testing.T) []goTickerFrame {
	t.Helper()
	r := newTickerRecorder(t)
	defer r.cleanup()

	// Normal tick -> recv, then stop cancels the scheduled follow-up (stopCancelOld).
	r.resetStart(1)
	r.resetSchedule(1)
	r.resetInstall(1)
	r.schedExpire(1)
	r.tickBegin(1)
	r.tickSchedule(1)
	r.tickCommit(1)
	r.recv()
	r.stopStart(1)
	r.stopCancelOld(1)

	// Overtaken tick: step 2 overtakes step 1 before step 1 commits
	// (tickCommitCancel + tickCancelNew).
	r.resetStart(1)
	r.resetSchedule(1)
	r.resetInstall(1)
	r.schedExpire(3)
	r.tickBegin(3)
	r.tickSchedule(3)
	r.schedExpire(4)
	r.tickBegin(4)
	r.tickSchedule(4)
	r.tickCommit(4)
	r.recv()
	r.tickCommit(3)
	r.tickCancelNew(3)

	// Reset cancels installed event (resetCancelOld), then concurrent stop
	// causes resetInstallCancel + resetCancelNew, and stale event expires -> tickBeginStale.
	r.resetStart(1)
	r.resetCancelOld(1)
	r.resetSchedule(1)
	r.schedExpire(6)
	r.stopStart(2)
	r.resetInstall(1)
	r.resetCancelNew(1)
	r.tickBegin(6)

	return r.frames
}

func recordTickerRun(t *testing.T, rng *rand.Rand) []goTickerFrame {
	t.Helper()
	r := newTickerRecorder(t)
	defer r.cleanup()

	type move struct {
		act string
		id  int
	}
	for range goTickerTraceSteps {
		var moves []move
		for tid := 1; tid <= 2; tid++ {
			switch r.threads[tid].op {
			case "Idle":
				moves = append(moves, move{"resetStart", tid}, move{"stopStart", tid})
			case "ResetCancelOld":
				moves = append(moves, move{"resetCancelOld", tid})
			case "ResetSchedule":
				moves = append(moves, move{"resetSchedule", tid})
			case "ResetInstall":
				moves = append(moves, move{"resetInstall", tid})
			case "ResetCancelNew":
				moves = append(moves, move{"resetCancelNew", tid})
			case "StopCancelOld":
				moves = append(moves, move{"stopCancelOld", tid})
			}
		}
		for eid := 1; eid < r.nextEid; eid++ {
			ev := r.events[eid]
			if ev.state == "EvActive" {
				moves = append(moves, move{"schedExpire", eid})
			}
			switch ev.tickStage {
			case "TickPending":
				moves = append(moves, move{"tickBegin", eid})
			case "TickNeedSchedule":
				moves = append(moves, move{"tickSchedule", eid})
			case "TickNeedCommit":
				moves = append(moves, move{"tickCommit", eid})
			case "TickCancelNew":
				moves = append(moves, move{"tickCancelNew", eid})
			}
		}
		if r.chFull {
			moves = append(moves, move{"recv", 0})
		}

		m := moves[rng.IntN(len(moves))]
		switch m.act {
		case "resetStart":
			r.resetStart(m.id)
		case "resetCancelOld":
			r.resetCancelOld(m.id)
		case "resetSchedule":
			r.resetSchedule(m.id)
		case "resetInstall":
			r.resetInstall(m.id)
		case "resetCancelNew":
			r.resetCancelNew(m.id)
		case "stopStart":
			r.stopStart(m.id)
		case "stopCancelOld":
			r.stopCancelOld(m.id)
		case "schedExpire":
			r.schedExpire(m.id)
		case "tickBegin":
			r.tickBegin(m.id)
		case "tickSchedule":
			r.tickSchedule(m.id)
		case "tickCommit":
			r.tickCommit(m.id)
		case "tickCancelNew":
			r.tickCancelNew(m.id)
		case "recv":
			r.recv()
		}
	}
	return r.frames
}
