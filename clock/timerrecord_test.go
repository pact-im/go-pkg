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
	goTimerTraceSeeds = 20
	goTimerTraceSteps = 35
)

type goTimerEvent struct {
	Gen             itfInt `json:"gen"`
	State           itfTag `json:"state"`
	CallbackPending bool   `json:"callbackPending"`
}

type goTimerState struct {
	Seq        itfInt                       `json:"seq"`
	Pending    bool                         `json:"pending"`
	InstalledE itfTag                       `json:"installedE"`
	Ch         itfTag                       `json:"ch"`
	NextEid    itfInt                       `json:"nextEid"`
	Events     itfMap[itfInt, goTimerEvent] `json:"events"`
	Threads    itfMap[itfInt, itfTag]       `json:"threads"`
}

type goTimerFrame struct {
	Action string                       `json:"mbt::actionTaken"`
	Picks  map[string]itfOption[itfInt] `json:"mbt::nondetPicks"`
	State  goTimerState                 `json:"timerSmall::timer::s"`
}

// TestRecordTimerGoTraces drives the real portable [clock.Clock.Timer] over
// [replayScheduler] under [testing/synctest] and writes ITF traces to
// [testing.T.ArtifactDir] for reverse validation by Lean's `tracecheck
// --require-coverage` (`Go → Lean`).
func TestRecordTimerGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	t.Run("races", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			frames := recordTimerRaces(t)
			writeITFTrace(t, dir, "timer_go_races.itf.json", frames)
		})
	})
	for seed := range uint64(goTimerTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0x71AE))
				frames := recordTimerRun(t, rng)
				writeITFTrace(t, dir, fmt.Sprintf("timer_go%d.itf.json", seed), frames)
			})
		})
	}
}

type timerThreadState struct {
	op   string
	gen  int
	oldE int
	eid  int
}

type timerEventTrack struct {
	gen             int
	state           string
	callbackPending bool
}

type timerRecorder struct {
	t          *testing.T
	s          *replayScheduler
	tm         clock.Timer
	seq        int
	pending    bool
	installedE int
	chFull     bool
	chGen      int
	chTS       int
	nextEid    int
	events     map[int]*timerEventTrack
	threads    map[int]*timerThreadState
	stopResult map[int]chan bool
	stopWant   map[int]bool
	frames     []goTimerFrame
}

func newTimerRecorder(t *testing.T) *timerRecorder {
	t.Helper()
	s := newReplayScheduler()
	tm := clock.New(s).Timer(time.Hour)
	tm.Stop()
	s.arm()

	r := &timerRecorder{
		t:       t,
		s:       s,
		tm:      tm,
		nextEid: 1,
		events:  make(map[int]*timerEventTrack),
		threads: map[int]*timerThreadState{
			1: {op: "Idle"},
			2: {op: "Idle"},
		},
		stopResult: make(map[int]chan bool),
		stopWant:   make(map[int]bool),
	}
	r.frames = []goTimerFrame{r.snapshot("init", "", 0)}
	return r
}

func (r *timerRecorder) cleanup() {
	r.s.drainAll()
	synctest.Wait()
	r.tm.Stop()
	synctest.Wait()
}

func (r *timerRecorder) threadTag(th *timerThreadState) itfTag {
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

func (r *timerRecorder) snapshot(act, pickKey string, pickVal int) goTimerFrame {
	r.t.Helper()
	if got := len(r.tm.C()) > 0; got != r.chFull {
		r.t.Fatalf("after %s: chan full=%v, want %v", act, got, r.chFull)
	}

	instTag := itfUnitTag("NoEid")
	if r.installedE > 0 {
		instTag = itfValueTag("SomeEid", itfInt(r.installedE))
	}
	chTag := itfUnitTag("ChEmpty")
	if r.chFull {
		chTag = itfValueTag("ChFull", struct {
			Gen itfInt `json:"gen"`
			TS  itfInt `json:"ts"`
		}{itfInt(r.chGen), itfInt(r.chTS)})
	}

	evs := make(itfMap[itfInt, goTimerEvent], len(r.events))
	for eid, ev := range r.events {
		evs[itfInt(eid)] = goTimerEvent{
			Gen:             itfInt(ev.gen),
			State:           itfUnitTag(ev.state),
			CallbackPending: ev.callbackPending,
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

	return goTimerFrame{
		Action: act,
		Picks:  picks,
		State: goTimerState{
			Seq:        itfInt(r.seq),
			Pending:    r.pending,
			InstalledE: instTag,
			Ch:         chTag,
			NextEid:    itfInt(r.nextEid),
			Events:     evs,
			Threads:    ths,
		},
	}
}

func (r *timerRecorder) verifyEvents(act string) {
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

func (r *timerRecorder) record(act, pickKey string, pickVal int) {
	r.verifyEvents(act)
	r.frames = append(r.frames, r.snapshot(act, pickKey, pickVal))
}

func (r *timerRecorder) resetStart(tid int) {
	owner := ownerKey{kind: "thread", id: tid}
	r.s.mu.Lock()
	r.s.nextSchedOwner = owner
	r.s.nextStopOwner = owner
	r.s.mu.Unlock()
	go r.tm.Reset(time.Second)
	synctest.Wait()

	r.seq++
	r.pending = true
	oldE := r.installedE
	r.installedE = 0
	r.chFull = false
	if oldE > 0 {
		r.threads[tid] = &timerThreadState{op: "ResetCancelOld", gen: r.seq, oldE: oldE}
	} else {
		r.threads[tid] = &timerThreadState{op: "ResetSchedule", gen: r.seq}
	}
	r.record("resetStart", "tid", tid)
}

func (r *timerRecorder) resetCancelOld(tid int) {
	th := r.threads[tid]
	owner := ownerKey{kind: "thread", id: tid}
	r.s.releaseStopGate(r.t, owner, new(owner))
	if r.events[th.oldE].state == "EvActive" {
		r.events[th.oldE].state = "EvStopped"
	}
	r.threads[tid] = &timerThreadState{op: "ResetSchedule", gen: th.gen}
	r.record("resetCancelOld", "tid", tid)
}

func (r *timerRecorder) resetSchedule(tid int) {
	th := r.threads[tid]
	r.s.releaseGate(r.t, r.s.schedEntry, ownerKey{kind: "thread", id: tid}, "Schedule entry")
	eid := r.nextEid
	r.nextEid++
	r.events[eid] = &timerEventTrack{gen: th.gen, state: "EvActive"}
	r.threads[tid] = &timerThreadState{op: "ResetInstall", gen: th.gen, eid: eid}
	r.record("resetSchedule", "tid", tid)
}

func (r *timerRecorder) resetInstall(tid int) {
	th := r.threads[tid]
	r.s.releaseSchedRet(r.t, ownerKey{kind: "thread", id: tid})
	if r.seq == th.gen && r.pending {
		r.installedE = th.eid
		r.threads[tid] = &timerThreadState{op: "Idle"}
	} else {
		r.threads[tid] = &timerThreadState{op: "ResetCancelNew", eid: th.eid}
	}
	r.record("resetInstall", "tid", tid)
}

func (r *timerRecorder) resetCancelNew(tid int) {
	th := r.threads[tid]
	r.s.releaseStopGate(r.t, ownerKey{kind: "thread", id: tid}, nil)
	if r.events[th.eid].state == "EvActive" {
		r.events[th.eid].state = "EvStopped"
	}
	r.threads[tid] = &timerThreadState{op: "Idle"}
	r.record("resetCancelNew", "tid", tid)
}

func (r *timerRecorder) stopStart(tid int) {
	wantActive := r.pending || r.chFull
	resCh := make(chan bool, 1)
	r.s.mu.Lock()
	r.s.nextStopOwner = ownerKey{kind: "thread", id: tid}
	r.s.mu.Unlock()
	go func() { resCh <- r.tm.Stop() }()
	synctest.Wait()

	r.seq++
	r.pending = false
	oldE := r.installedE
	r.installedE = 0
	r.chFull = false
	if oldE == 0 {
		if got := <-resCh; got != wantActive {
			r.t.Fatalf("stopStart: Stop() = %v, want %v", got, wantActive)
		}
		r.threads[tid] = &timerThreadState{op: "Idle"}
	} else {
		r.stopResult[tid] = resCh
		r.stopWant[tid] = wantActive
		r.threads[tid] = &timerThreadState{op: "StopCancelOld", oldE: oldE}
	}
	r.record("stopStart", "tid", tid)
}

func (r *timerRecorder) stopCancelOld(tid int) {
	th := r.threads[tid]
	r.s.releaseStopGate(r.t, ownerKey{kind: "thread", id: tid}, nil)
	if got := <-r.stopResult[tid]; got != r.stopWant[tid] {
		r.t.Fatalf("stopCancelOld: Stop() = %v, want %v", got, r.stopWant[tid])
	}
	delete(r.stopResult, tid)
	if r.events[th.oldE].state == "EvActive" {
		r.events[th.oldE].state = "EvStopped"
	}
	r.threads[tid] = &timerThreadState{op: "Idle"}
	r.record("stopCancelOld", "tid", tid)
}

func (r *timerRecorder) schedExpire(eid int) {
	r.s.expire(r.t, eid)
	r.events[eid].state = "EvFired"
	r.events[eid].callbackPending = true
	r.record("schedExpire", "eid", eid)
}

func (r *timerRecorder) fireCommit(eid int) {
	ev := r.events[eid]
	ts := time.Unix(int64(ev.gen), 0).UTC()
	r.s.mu.Lock()
	cb := r.s.pendingCB[eid]
	delete(r.s.pendingCB, eid)
	r.s.mu.Unlock()
	go cb(ts)
	synctest.Wait()

	ev.callbackPending = false
	if r.seq == ev.gen && r.pending {
		r.pending = false
		r.installedE = 0
		r.chFull = true
		r.chGen = ev.gen
		r.chTS = ev.gen
	}
	r.record("fireCommit", "eid", eid)
}

func (r *timerRecorder) recv() {
	expectChan(r.t, r.tm.C(), time.Unix(int64(r.chTS), 0).UTC())
	r.chFull = false
	r.record("recv", "", 0)
}

// recordTimerRaces deterministically hits every Lean Timer Step constructor,
// including fire-before-install, reset-cancels-old, stop-cancels-old, and
// stale callback commit.
func recordTimerRaces(t *testing.T) []goTimerFrame {
	t.Helper()
	r := newTimerRecorder(t)
	defer r.cleanup()

	// Normal reset -> fire -> recv.
	r.resetStart(1)
	r.resetSchedule(1)
	r.resetInstall(1)
	r.schedExpire(1)
	r.fireCommit(1)
	r.recv()

	// Fire before install (resetInstallCancel + resetCancelNew) and stale commit.
	r.resetStart(1)
	r.resetSchedule(1)
	r.schedExpire(2)
	r.fireCommit(2)
	r.resetInstall(1)
	r.resetCancelNew(1)
	r.recv()

	// Reset cancels installed event (resetCancelOld), then stop cancels installed
	// event (stopCancelOld) while a fired callback commits stale (fireCommitStale).
	r.resetStart(1)
	r.resetSchedule(1)
	r.resetInstall(1)
	r.resetStart(2)
	r.resetCancelOld(2)
	r.resetSchedule(2)
	r.resetInstall(2)
	r.schedExpire(4)
	r.stopStart(1)
	r.stopCancelOld(1)
	r.fireCommit(4)

	return r.frames
}

func recordTimerRun(t *testing.T, rng *rand.Rand) []goTimerFrame {
	t.Helper()
	r := newTimerRecorder(t)
	defer r.cleanup()

	type move struct {
		act string
		id  int
	}
	for range goTimerTraceSteps {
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
			if ev.callbackPending {
				moves = append(moves, move{"fireCommit", eid})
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
		case "fireCommit":
			r.fireCommit(m.id)
		case "recv":
			r.recv()
		}
	}
	return r.frames
}
