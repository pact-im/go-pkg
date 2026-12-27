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
	goTableTraceSeeds = 15
	goTableTraceSteps = 35
)

type goTableSlot struct {
	State     itfTag `json:"state"`
	PrevState itfTag `json:"prevState"`
	RunGen    itfTag `json:"runGen"`
	HasInst   bool   `json:"hasInst"`
	LockedBy  itfTag `json:"lockedBy"`
	Refs      itfInt `json:"refs"`
}

type goTableRun struct {
	Key          itfInt     `json:"key"`
	Alive        bool       `json:"alive"`
	Rundown      itfRundown `json:"rundown"`
	ExplicitStop bool       `json:"explicitStop"`
}

type goTableState struct {
	Phase       itfTag                      `json:"phase"`
	ActiveOps   itfInt                      `json:"activeOps"`
	NextGen     itfInt                      `json:"nextGen"`
	Slots       itfMap[itfInt, goTableSlot] `json:"slots"`
	Runs        itfMap[itfInt, goTableRun]  `json:"runs"`
	Watchers    itfMap[itfInt, itfTag]      `json:"watchers"`
	Threads     itfMap[itfInt, itfTag]      `json:"threads"`
	OnExitCount itfMap[itfInt, itfInt]      `json:"onExitCount"`
}

type goTableFrame struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		TID      itfOption[itfInt] `json:"tid"`
		K        itfOption[itfInt] `json:"k"`
		G        itfOption[itfInt] `json:"g"`
		Rem      itfOption[bool]   `json:"rem"`
		TimedOut itfOption[bool]   `json:"timedOut"`
	} `json:"mbt::nondetPicks"`
	State goTableState `json:"tableSmall::table::s"`
}

// TestRecordTableGoTraces drives the real [process.Table] implementation under
// [testing/synctest] and writes ITF traces to [testing.T.ArtifactDir] for
// reverse validation by Lean's `tracecheck --require-coverage` (`Go → Lean`).
func TestRecordTableGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	scenarios := []struct {
		name string
		fn   func(*testing.T) []goTableFrame
	}{
		{"lifecycle", recordTableLifecycle},
		{"selfExitOnExit", recordTableSelfExitOnExit},
		{"watcherAcquireSkip", recordTableWatcherAcquireSkip},
		{"watcherAbortClose", recordTableWatcherAbortClose},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				frames := sc.fn(t)
				writeITFTrace(t, dir, fmt.Sprintf("table_go_%s.itf.json", sc.name), frames)
			})
		})
	}
	for seed := range uint64(goTableTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0x7AB1))
				frames := recordTableRun(t, rng)
				writeITFTrace(t, dir, fmt.Sprintf("table_go%d.itf.json", seed), frames)
			})
		})
	}
}

type tableSlotTrack struct {
	state     string
	prevState string
	runGen    int
	hasInst   bool
	lockedBy  int // 0 = unlocked, >0 = thread tid, <0 = watcher -g
	refs      int
}

type tableRunTrack struct {
	key          int
	alive        bool
	closed       bool
	refs         int
	explicitStop bool
}

type tableThreadTrack struct {
	op     string
	key    int
	gen    int
	remove bool
}

type tableRecorder struct {
	t            *testing.T
	errStartFail error

	onExitMu      sync.Mutex
	onExitCount   map[int]int
	onExitEntered map[int]chan struct{}
	onExitCmd     map[int]chan bool

	tbl       process.Table[int, *replayTableWorker]
	runCancel context.CancelFunc
	cbRelease chan struct{}
	runDone   chan error

	editThreads map[int]*editThread
	workers     map[int]*replayTableWorker
	leases      map[int][]func()

	phase          string
	activeOps      int
	nextGen        int
	slots          map[int]*tableSlotTrack
	runs           map[int]*tableRunTrack
	watchers       map[int]string
	threads        map[int]*tableThreadTrack
	modelOnExitCnt map[int]int
	frames         []goTableFrame
}

func newTableRecorder(t *testing.T) *tableRecorder {
	t.Helper()
	r := &tableRecorder{
		t:              t,
		errStartFail:   errors.New("go table start fail"),
		onExitCount:    make(map[int]int),
		onExitEntered:  make(map[int]chan struct{}),
		onExitCmd:      make(map[int]chan bool),
		editThreads:    make(map[int]*editThread),
		workers:        make(map[int]*replayTableWorker),
		leases:         make(map[int][]func()),
		phase:          "PhaseIdle",
		nextGen:        1,
		slots:          make(map[int]*tableSlotTrack),
		runs:           make(map[int]*tableRunTrack),
		watchers:       make(map[int]string),
		threads:        map[int]*tableThreadTrack{1: {op: "TIdle"}, 2: {op: "TIdle"}},
		modelOnExitCnt: make(map[int]int),
	}
	r.tbl.OnExit = func(ctx context.Context, _ int, e *process.Entry[*replayTableWorker], inst *replayTableWorker, _ error) {
		r.onExitMu.Lock()
		r.onExitCount[inst.gen]++
		ent := r.onExitEntered[inst.gen]
		cmd := r.onExitCmd[inst.gen]
		r.onExitMu.Unlock()
		if ent != nil {
			close(ent)
		}
		if cmd != nil && <-cmd {
			_ = e.Remove(ctx)
		}
	}
	r.frames = []goTableFrame{r.snapshot("init", 0, 0, 0, nil, nil)}
	return r
}

func closeTableWorkerStop(w *replayTableWorker) {
	select {
	case <-w.stopGate:
	default:
		close(w.stopGate)
	}
}

func (r *tableRecorder) cleanup() {
	for _, ls := range r.leases {
		for _, rel := range ls {
			rel()
		}
	}
	for _, w := range r.workers {
		select {
		case w.startGate <- r.errStartFail:
		default:
		}
		closeTableWorkerStop(w)
	}
	r.onExitMu.Lock()
	for _, cmd := range r.onExitCmd {
		select {
		case cmd <- false:
		default:
		}
	}
	r.onExitMu.Unlock()
	synctest.Wait()
	for _, th := range r.editThreads {
		if !th.spawned {
			continue
		}
		if th.stopCancel != nil {
			th.stopCancel()
		}
		th.cancel()
		close(th.cmds)
		err := <-th.done
		_ = err
	}
	synctest.Wait()
	if r.cbRelease != nil {
		select {
		case <-r.cbRelease:
		default:
			close(r.cbRelease)
		}
		if r.runDone != nil {
			select {
			case err := <-r.runDone:
				_ = err
			default:
				r.runCancel()
				err := <-r.runDone
				_ = err
			}
		}
	}
	synctest.Wait()
}

func (r *tableRecorder) spawnEdit(th *editThread) {
	ctx, cancel := context.WithCancel(r.t.Context())
	th.spawned = true
	th.cancel = cancel
	th.acquired = make(chan struct{})
	th.cmds = make(chan editCmd)
	th.done = make(chan error, 1)
	go func() {
		th.done <- r.tbl.Edit(ctx, th.key, func(ectx context.Context, e *process.Entry[*replayTableWorker]) error {
			close(th.acquired)
			for cmd := range th.cmds {
				switch cmd.kind {
				case cmdPutStopped:
					cmd.ack <- e.PutStopped()
				case cmdStart:
					cmd.ack <- e.Start(ectx, cmd.worker)
				case cmdStop:
					cmd.ack <- e.Stop(cmd.ctx)
				case cmdRemove:
					cmd.ack <- e.Remove(cmd.ctx)
				case cmdRelease:
					return nil
				}
			}
			return nil
		})
	}()
	synctest.Wait()
}

func (r *tableRecorder) getSlot(k int) *tableSlotTrack {
	sl, ok := r.slots[k]
	if !ok {
		sl = &tableSlotTrack{state: "EAbsent", prevState: "EAbsent"}
		r.slots[k] = sl
	}
	return sl
}

func (r *tableRecorder) putOrGC(k int, sl *tableSlotTrack) {
	if sl.refs == 0 && sl.state == "EAbsent" {
		delete(r.slots, k)
	} else {
		r.slots[k] = sl
	}
}

func (r *tableRecorder) threadTag(th *tableThreadTrack) itfTag {
	switch th.op {
	case "TIdle":
		return itfUnitTag("TIdle")
	case "TWaitLock":
		return itfValueTag("TWaitLock", struct {
			Key itfInt `json:"key"`
		}{itfInt(th.key)})
	case "TInEdit":
		return itfValueTag("TInEdit", struct {
			Key itfInt `json:"key"`
		}{itfInt(th.key)})
	case "TStarting":
		return itfValueTag("TStarting", struct {
			Key itfInt `json:"key"`
			Gen itfInt `json:"gen"`
		}{itfInt(th.key), itfInt(th.gen)})
	case "TDraining":
		return itfValueTag("TDraining", struct {
			Key    itfInt `json:"key"`
			Gen    itfInt `json:"gen"`
			Remove bool   `json:"remove"`
		}{itfInt(th.key), itfInt(th.gen), th.remove})
	case "TStoppingProc":
		return itfValueTag("TStoppingProc", struct {
			Key    itfInt `json:"key"`
			Gen    itfInt `json:"gen"`
			Remove bool   `json:"remove"`
		}{itfInt(th.key), itfInt(th.gen), th.remove})
	default:
		r.t.Fatalf("unknown table thread op %q", th.op)
		return itfTag{}
	}
}

func (r *tableRecorder) snapshot(act string, tid, k, g int, rem, timedOut *bool) goTableFrame {
	r.t.Helper()
	if r.phase == "PhaseOpen" || r.phase == "PhaseIdle" {
		wantLen := 0
		for _, key := range []int{1, 2} {
			wantState := process.EntryAbsent
			if sl, ok := r.slots[key]; ok {
				wantState = parseEntryState(r.t, sl.state)
			}
			if wantState != process.EntryAbsent {
				wantLen++
			}
			if got := r.tbl.State(key); got != wantState {
				r.t.Fatalf("after %s: State(%d) = %v, want %v", act, key, got, wantState)
			}
		}
		if got := r.tbl.Len(); got != wantLen {
			r.t.Fatalf("after %s: Len() = %d, want %d", act, got, wantLen)
		}
	}
	for gen, run := range r.runs {
		if got := len(r.leases[gen]); got != run.refs {
			r.t.Fatalf("after %s: run %d leases = %d, want %d", act, gen, got, run.refs)
		}
	}
	r.onExitMu.Lock()
	for gen, want := range r.modelOnExitCnt {
		if got := r.onExitCount[gen]; got != want {
			r.onExitMu.Unlock()
			r.t.Fatalf("after %s: onExitCount[%d] = %d, want %d", act, gen, got, want)
		}
	}
	r.onExitMu.Unlock()

	slots := make(itfMap[itfInt, goTableSlot], len(r.slots))
	for key, sl := range r.slots {
		rg := itfUnitTag("NoGen")
		if sl.runGen > 0 {
			rg = itfValueTag("SomeGen", itfInt(sl.runGen))
		}
		lb := itfUnitTag("NoThread")
		if sl.lockedBy != 0 {
			lb = itfValueTag("SomeThread", itfInt(sl.lockedBy))
		}
		slots[itfInt(key)] = goTableSlot{
			State:     itfUnitTag(sl.state),
			PrevState: itfUnitTag(sl.prevState),
			RunGen:    rg,
			HasInst:   sl.hasInst,
			LockedBy:  lb,
			Refs:      itfInt(sl.refs),
		}
	}
	runs := make(itfMap[itfInt, goTableRun], len(r.runs))
	for gen, run := range r.runs {
		runs[itfInt(gen)] = goTableRun{
			Key:          itfInt(run.key),
			Alive:        run.alive,
			Rundown:      itfRundown{Closed: run.closed, Refs: itfInt(run.refs)},
			ExplicitStop: run.explicitStop,
		}
	}
	watchers := make(itfMap[itfInt, itfTag], len(r.watchers))
	for gen, w := range r.watchers {
		watchers[itfInt(gen)] = itfUnitTag(w)
	}
	threads := make(itfMap[itfInt, itfTag], len(r.threads))
	for id, th := range r.threads {
		threads[itfInt(id)] = r.threadTag(th)
	}
	onExit := make(itfMap[itfInt, itfInt], len(r.modelOnExitCnt))
	for gen, cnt := range r.modelOnExitCnt {
		onExit[itfInt(gen)] = itfInt(cnt)
	}

	var f goTableFrame
	f.Action = act
	if tid > 0 {
		f.Picks.TID = itfSome(itfInt(tid))
	}
	if k > 0 {
		f.Picks.K = itfSome(itfInt(k))
	}
	if g > 0 {
		f.Picks.G = itfSome(itfInt(g))
	}
	if rem != nil {
		f.Picks.Rem = itfSome(*rem)
	}
	if timedOut != nil {
		f.Picks.TimedOut = itfSome(*timedOut)
	}
	f.State = goTableState{
		Phase:       itfUnitTag(r.phase),
		ActiveOps:   itfInt(r.activeOps),
		NextGen:     itfInt(r.nextGen),
		Slots:       slots,
		Runs:        runs,
		Watchers:    watchers,
		Threads:     threads,
		OnExitCount: onExit,
	}
	return f
}

func (r *tableRecorder) record(act string, tid, k, g int, rem, timedOut *bool) {
	r.frames = append(r.frames, r.snapshot(act, tid, k, g, rem, timedOut))
}

func (r *tableRecorder) runOpen() {
	runCtx, cancel := context.WithCancel(r.t.Context())
	r.runCancel = cancel
	opened := make(chan struct{})
	r.cbRelease = make(chan struct{})
	r.runDone = make(chan error, 1)
	go func() {
		r.runDone <- r.tbl.Run(runCtx, func(_ context.Context) error {
			close(opened)
			<-r.cbRelease
			return nil
		})
	}()
	<-opened
	synctest.Wait()
	r.phase = "PhaseOpen"
	r.record("runOpen", 0, 0, 0, nil, nil)
}

func (r *tableRecorder) runBeginClose() {
	close(r.cbRelease)
	synctest.Wait()
	r.phase = "PhaseClosing"
	r.record("runBeginClose", 0, 0, 0, nil, nil)
}

func (r *tableRecorder) shutdownStopSlot(k int) {
	sl := r.slots[k]
	g := sl.runGen
	closeTableWorkerStop(r.workers[g])
	synctest.Wait()
	run := r.runs[g]
	run.alive = false
	run.closed = true
	run.explicitStop = true
	sl.state = "EAbsent"
	sl.runGen = 0
	sl.hasInst = false
	r.putOrGC(k, sl)
	r.record("shutdownStopSlot", 0, k, 0, nil, nil)
}

func (r *tableRecorder) shutdownClearStopped(k int) {
	sl := r.slots[k]
	sl.state = "EAbsent"
	sl.runGen = 0
	sl.hasInst = false
	r.putOrGC(k, sl)
	synctest.Wait()
	r.record("shutdownClearStopped", 0, k, 0, nil, nil)
}

func (r *tableRecorder) runFinishClose() {
	hasLeases := false
	for _, ls := range r.leases {
		if len(ls) > 0 {
			hasLeases = true
			break
		}
	}
	if hasLeases {
		r.runCancel()
		synctest.Wait()
	}
	err := <-r.runDone
	if !hasLeases && err != nil {
		r.t.Fatalf("runFinishClose: Run() = %v", err)
	}
	r.runDone = nil
	r.cbRelease = nil
	r.runCancel()
	synctest.Wait()
	r.phase = "PhaseIdle"
	r.slots = make(map[int]*tableSlotTrack)
	r.record("runFinishClose", 0, 0, 0, nil, nil)
}

func (r *tableRecorder) editEnterWait(tid, k int) {
	r.editThreads[tid] = &editThread{key: k}
	sl := r.getSlot(k)
	sl.refs++
	r.threads[tid] = &tableThreadTrack{op: "TWaitLock", key: k}
	r.record("editEnterWait", tid, k, 0, nil, nil)
}

func (r *tableRecorder) editAcquireOk(tid int) {
	th := r.editThreads[tid]
	r.spawnEdit(th)
	<-th.acquired
	synctest.Wait()
	sl := r.slots[th.key]
	sl.lockedBy = tid
	r.activeOps++
	r.threads[tid] = &tableThreadTrack{op: "TInEdit", key: th.key}
	r.record("editAcquireOk", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) editWaitAbort(tid int) {
	th := r.editThreads[tid]
	sl := r.slots[th.key]
	if r.phase != "PhaseOpen" {
		err := r.tbl.Edit(r.t.Context(), th.key, func(_ context.Context, _ *process.Entry[*replayTableWorker]) error {
			r.t.Error("editWaitAbort: callback ran while closed")
			return nil
		})
		if !errors.Is(err, process.ErrClosed) {
			r.t.Fatalf("editWaitAbort closed: Edit() = %v, want ErrClosed", err)
		}
	} else if sl.lockedBy != 0 {
		r.spawnEdit(th)
		th.cancel()
		synctest.Wait()
		if err := <-th.done; !errors.Is(err, context.Canceled) {
			r.t.Fatalf("editWaitAbort: Edit() = %v, want context.Canceled", err)
		}
	}
	delete(r.editThreads, tid)
	sl.refs--
	r.putOrGC(th.key, sl)
	r.threads[tid] = &tableThreadTrack{op: "TIdle"}
	r.record("editWaitAbort", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) editRelease(tid int) {
	th := r.editThreads[tid]
	th.cmds <- editCmd{kind: cmdRelease}
	synctest.Wait()
	if err := <-th.done; err != nil {
		r.t.Fatalf("editRelease: Edit() = %v", err)
	}
	th.cancel()
	delete(r.editThreads, tid)

	sl := r.slots[th.key]
	r.activeOps--
	sl.lockedBy = 0
	sl.refs--
	r.putOrGC(th.key, sl)
	r.threads[tid] = &tableThreadTrack{op: "TIdle"}
	r.record("editRelease", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) entryPutStopped(tid int) {
	th := r.editThreads[tid]
	ack := make(chan error, 1)
	th.cmds <- editCmd{kind: cmdPutStopped, ack: ack}
	synctest.Wait()
	if err := <-ack; err != nil {
		r.t.Fatalf("entryPutStopped: PutStopped() = %v", err)
	}
	r.slots[th.key].state = "EStopped"
	r.record("entryPutStopped", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) entryStartBegin(tid int) {
	th := r.editThreads[tid]
	g := r.nextGen
	r.nextGen++
	w := newReplayTableWorker(g)
	r.workers[g] = w
	r.onExitMu.Lock()
	r.onExitEntered[g] = make(chan struct{})
	r.onExitCmd[g] = make(chan bool, 1)
	r.onExitMu.Unlock()
	th.curWorker = w
	th.startAck = make(chan error, 1)
	th.cmds <- editCmd{kind: cmdStart, worker: w, ack: th.startAck}
	synctest.Wait()

	sl := r.slots[th.key]
	sl.prevState = sl.state
	sl.state = "EStarting"
	sl.runGen = g
	sl.hasInst = true
	r.runs[g] = &tableRunTrack{key: th.key, alive: true}
	r.modelOnExitCnt[g] = 0
	r.threads[tid] = &tableThreadTrack{op: "TStarting", key: th.key, gen: g}
	r.record("entryStartBegin", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) entryStartOk(tid int) {
	th := r.editThreads[tid]
	tr := r.threads[tid]
	th.curWorker.startGate <- nil
	synctest.Wait()
	if err := <-th.startAck; err != nil {
		r.t.Fatalf("entryStartOk: Start() = %v", err)
	}
	r.slots[tr.key].state = "ERunning"
	r.watchers[tr.gen] = "WWaitingProc"
	r.threads[tid] = &tableThreadTrack{op: "TInEdit", key: tr.key}
	r.record("entryStartOk", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) entryStartFail(tid int) {
	th := r.editThreads[tid]
	tr := r.threads[tid]
	th.curWorker.startGate <- r.errStartFail
	synctest.Wait()
	if err := <-th.startAck; !errors.Is(err, r.errStartFail) {
		r.t.Fatalf("entryStartFail: Start() = %v, want %v", err, r.errStartFail)
	}
	sl := r.slots[tr.key]
	sl.state = sl.prevState
	sl.runGen = 0
	sl.hasInst = false
	run := r.runs[tr.gen]
	run.alive = false
	run.closed = true
	run.explicitStop = true
	r.threads[tid] = &tableThreadTrack{op: "TInEdit", key: tr.key}
	r.record("entryStartFail", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) entryStopBegin(tid int, remove bool) {
	th := r.editThreads[tid]
	sl := r.slots[th.key]
	g := sl.runGen
	th.curWorker = r.workers[g]
	sctx, scancel := context.WithCancel(r.t.Context())
	th.stopCancel = scancel
	th.stopAck = make(chan error, 1)
	kind := cmdStop
	if remove {
		kind = cmdRemove
	}
	th.cmds <- editCmd{kind: kind, ctx: sctx, ack: th.stopAck}
	synctest.Wait()

	sl.state = "EStopping"
	r.runs[g].closed = true
	r.runs[g].explicitStop = true
	r.threads[tid] = &tableThreadTrack{op: "TDraining", key: th.key, gen: g, remove: remove}
	r.record("entryStopBegin", tid, 0, 0, &remove, nil)
}

func (r *tableRecorder) entryDrainDone(tid int, timedOut bool) {
	th := r.editThreads[tid]
	tr := r.threads[tid]
	if timedOut {
		th.stopCancel()
	}
	synctest.Wait()
	r.threads[tid] = &tableThreadTrack{op: "TStoppingProc", key: tr.key, gen: tr.gen, remove: tr.remove}
	r.record("entryDrainDone", tid, 0, 0, nil, &timedOut)
}

func (r *tableRecorder) entryStopFinish(tid int) {
	th := r.editThreads[tid]
	tr := r.threads[tid]
	closeTableWorkerStop(th.curWorker)
	synctest.Wait()
	err := <-th.stopAck
	_ = err
	th.stopCancel()

	r.runs[tr.gen].alive = false
	sl := r.slots[tr.key]
	if tr.remove {
		sl.state = "EAbsent"
	} else {
		sl.state = "EStopped"
	}
	sl.runGen = 0
	sl.hasInst = false
	r.threads[tid] = &tableThreadTrack{op: "TInEdit", key: tr.key}
	r.record("entryStopFinish", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) entryRemoveStopped(tid int) {
	th := r.editThreads[tid]
	ack := make(chan error, 1)
	th.cmds <- editCmd{kind: cmdRemove, ctx: r.t.Context(), ack: ack}
	synctest.Wait()
	if err := <-ack; err != nil {
		r.t.Fatalf("entryRemoveStopped: Remove() = %v", err)
	}
	r.slots[th.key].state = "EAbsent"
	r.record("entryRemoveStopped", tid, 0, 0, nil, nil)
}

func (r *tableRecorder) acquireLease(k int) {
	w, rel, err := r.tbl.Acquire(k)
	if err != nil {
		r.t.Fatalf("acquireLease(%d): %v", k, err)
	}
	r.leases[w.gen] = append(r.leases[w.gen], rel)
	r.runs[w.gen].refs++
	r.record("acquireLease", 0, k, 0, nil, nil)
}

func (r *tableRecorder) releaseLease(g int) {
	ls := r.leases[g]
	rel := ls[len(ls)-1]
	r.leases[g] = ls[:len(ls)-1]
	rel()
	synctest.Wait()
	r.runs[g].refs--
	r.record("releaseLease", 0, 0, g, nil, nil)
}

func (r *tableRecorder) procSelfExit(g int) {
	close(r.workers[g].selfExit)
	synctest.Wait()
	r.runs[g].alive = false
	r.record("procSelfExit", 0, 0, g, nil, nil)
}

func (r *tableRecorder) watcherWakeSkip(g int) {
	closeTableWorkerStop(r.workers[g])
	synctest.Wait()
	r.watchers[g] = "WDone"
	r.record("watcherWakeSkip", 0, 0, g, nil, nil)
}

func (r *tableRecorder) watcherWakeClaim(g int) {
	synctest.Wait()
	sl := r.slots[r.runs[g].key]
	sl.refs++
	r.watchers[g] = "WWaitLock"
	r.record("watcherWakeClaim", 0, 0, g, nil, nil)
}

func (r *tableRecorder) watcherAcquireLock(g int) {
	closeTableWorkerStop(r.workers[g])
	synctest.Wait()
	run := r.runs[g]
	sl := r.slots[run.key]
	if r.phase == "PhaseOpen" && sl.runGen == g && sl.state == "ERunning" {
		r.onExitMu.Lock()
		ent := r.onExitEntered[g]
		r.onExitMu.Unlock()
		<-ent
		r.activeOps++
		run.closed = true
		sl.state = "EStopped"
		sl.runGen = 0
		sl.hasInst = false
		sl.lockedBy = -g
		r.modelOnExitCnt[g]++
		r.watchers[g] = "WInOnExit"
	} else {
		sl.refs--
		r.putOrGC(run.key, sl)
		r.watchers[g] = "WDone"
	}
	r.record("watcherAcquireLock", 0, 0, g, nil, nil)
}

func (r *tableRecorder) watcherAbortClose(g int) {
	closeTableWorkerStop(r.workers[g])
	synctest.Wait()
	run := r.runs[g]
	sl := r.slots[run.key]
	sl.refs--
	r.putOrGC(run.key, sl)
	r.watchers[g] = "WDone"
	r.record("watcherAbortClose", 0, 0, g, nil, nil)
}

func (r *tableRecorder) watcherFinishOnExit(g int, remove bool) {
	r.onExitMu.Lock()
	cmd := r.onExitCmd[g]
	r.onExitMu.Unlock()
	cmd <- remove
	synctest.Wait()
	run := r.runs[g]
	sl := r.slots[run.key]
	r.activeOps--
	if remove {
		sl.state = "EAbsent"
	}
	sl.lockedBy = 0
	sl.refs--
	r.putOrGC(run.key, sl)
	r.watchers[g] = "WDone"
	r.record("watcherFinishOnExit", 0, 0, g, &remove, nil)
}

func recordTableLifecycle(t *testing.T) []goTableFrame {
	t.Helper()
	r := newTableRecorder(t)
	defer r.cleanup()

	r.runOpen()
	// PutStopped -> StartFail -> StartOk -> Lease -> Stop(keep) -> RemoveStopped.
	r.editEnterWait(1, 1)
	r.editAcquireOk(1)
	// Contended waiter aborts cleanly (editWaitAbort).
	r.editEnterWait(2, 1)
	r.editWaitAbort(2)

	r.entryPutStopped(1)
	r.entryStartBegin(1) // gen 1
	r.entryStartFail(1)
	r.entryStartBegin(1) // gen 2
	r.entryStartOk(1)
	r.acquireLease(1)
	r.entryStopBegin(1, false)
	r.releaseLease(2)
	r.entryDrainDone(1, false)
	r.entryStopFinish(1)
	r.watcherWakeSkip(2)
	r.entryRemoveStopped(1)

	// Start gen 3 on key 1 and leave running for shutdownStopSlot;
	// put stopped on key 2 for shutdownClearStopped.
	r.entryStartBegin(1) // gen 3
	r.entryStartOk(1)
	r.editRelease(1)

	r.editEnterWait(2, 2)
	r.editAcquireOk(2)
	r.entryPutStopped(2)
	r.editRelease(2)

	r.runBeginClose()
	r.shutdownStopSlot(1)
	r.watcherWakeSkip(3)
	r.shutdownClearStopped(2)
	r.runFinishClose()
	return r.frames
}

func recordTableSelfExitOnExit(t *testing.T) []goTableFrame {
	t.Helper()
	r := newTableRecorder(t)
	defer r.cleanup()

	r.runOpen()
	r.editEnterWait(1, 1)
	r.editAcquireOk(1)
	r.entryStartBegin(1) // gen 1
	r.entryStartOk(1)
	r.editRelease(1)

	r.procSelfExit(1)
	r.watcherWakeClaim(1)
	r.watcherAcquireLock(1) // watcherAcquireClaim
	r.watcherFinishOnExit(1, true)
	r.runBeginClose()
	r.runFinishClose()
	return r.frames
}

func recordTableWatcherAcquireSkip(t *testing.T) []goTableFrame {
	t.Helper()
	r := newTableRecorder(t)
	defer r.cleanup()

	r.runOpen()
	r.editEnterWait(1, 1)
	r.editAcquireOk(1)
	r.entryStartBegin(1) // gen 1
	r.entryStartOk(1)
	// Hold key 1 lock while gen 1 self-exits so watcher blocks on lock, then
	// explicitly stop+remove before releasing lock -> watcherAcquireSkip.
	r.procSelfExit(1)
	r.watcherWakeClaim(1)
	r.entryStopBegin(1, true)
	r.entryDrainDone(1, false)
	r.entryStopFinish(1)
	r.editRelease(1)
	r.watcherAcquireLock(1) // watcherAcquireSkip
	r.runBeginClose()
	r.runFinishClose()
	return r.frames
}

func recordTableWatcherAbortClose(t *testing.T) []goTableFrame {
	t.Helper()
	r := newTableRecorder(t)
	defer r.cleanup()

	r.runOpen()
	r.editEnterWait(1, 1)
	r.editAcquireOk(1)
	r.entryStartBegin(1) // gen 1
	r.entryStartOk(1)
	// Hold key 1 lock while gen 1 self-exits so watcher blocks on lock, then
	// begin closing table -> watcherAbortClose wakes on closing channel.
	r.procSelfExit(1)
	r.watcherWakeClaim(1)
	r.runBeginClose()
	r.watcherAbortClose(1)
	r.editRelease(1)
	r.shutdownStopSlot(1)
	r.runFinishClose()
	return r.frames
}

func recordTableRun(t *testing.T, rng *rand.Rand) []goTableFrame {
	t.Helper()
	r := newTableRecorder(t)
	defer r.cleanup()

	r.runOpen()

	type move struct {
		act string
		a   int
		b   int
	}
	for range goTableTraceSteps {
		var moves []move
		if r.phase == "PhaseIdle" {
			moves = append(moves, move{"runOpen", 0, 0})
		}
		if r.phase == "PhaseOpen" && r.nextGen >= 3 && r.activeOps == 0 {
			moves = append(moves, move{"runBeginClose", 0, 0})
		}
		if r.phase == "PhaseClosing" && r.activeOps == 0 {
			allAbsent := true
			for k, sl := range r.slots {
				switch {
				case sl.state == "ERunning":
					moves = append(moves, move{"shutdownStopSlot", k, 0})
					allAbsent = false
				case sl.state == "EStopped":
					moves = append(moves, move{"shutdownClearStopped", k, 0})
					allAbsent = false
				case sl.refs > 0:
					allAbsent = false
				}
			}
			allWatchersDone := true
			for _, w := range r.watchers {
				if w != "WDone" {
					allWatchersDone = false
				}
			}
			if allAbsent && allWatchersDone {
				moves = append(moves, move{"runFinishClose", 0, 0})
			}
		}

		for k := 1; k <= 2; k++ {
			if sl, ok := r.slots[k]; ok && r.phase == "PhaseOpen" && sl.state == "ERunning" && sl.runGen > 0 {
				if run := r.runs[sl.runGen]; !run.closed && run.refs < 2 {
					moves = append(moves, move{"acquireLease", k, 0})
				}
			}
		}

		for tid := 1; tid <= 2; tid++ {
			th := r.threads[tid]
			switch th.op {
			case "TIdle":
				if r.phase == "PhaseOpen" {
					moves = append(moves, move{"editEnterWait", tid, 1}, move{"editEnterWait", tid, 2})
				}
			case "TWaitLock":
				sl := r.slots[th.key]
				if r.phase == "PhaseOpen" && sl.lockedBy == 0 {
					moves = append(moves, move{"editAcquireOk", tid, 0})
				}
				if r.phase != "PhaseOpen" || sl.lockedBy != 0 {
					moves = append(moves, move{"editWaitAbort", tid, 0})
				}
			case "TInEdit":
				sl := r.slots[th.key]
				moves = append(moves, move{"editRelease", tid, 0})
				switch sl.state {
				case "EAbsent":
					moves = append(moves, move{"entryPutStopped", tid, 0})
					if r.nextGen <= 3 {
						moves = append(moves, move{"entryStartBegin", tid, 0})
					}
				case "EStopped":
					moves = append(moves, move{"entryRemoveStopped", tid, 0})
					if r.nextGen <= 3 {
						moves = append(moves, move{"entryStartBegin", tid, 0})
					}
				case "ERunning":
					moves = append(moves, move{"entryStopBegin", tid, 0}, move{"entryStopBegin", tid, 1})
				}
			case "TStarting":
				moves = append(moves, move{"entryStartOk", tid, 0}, move{"entryStartFail", tid, 0})
			case "TDraining":
				if r.runs[th.gen].refs == 0 {
					moves = append(moves, move{"entryDrainDone", tid, 0})
				}
				moves = append(moves, move{"entryDrainDone", tid, 1})
			case "TStoppingProc":
				moves = append(moves, move{"entryStopFinish", tid, 0})
			}
		}

		for g := 1; g < r.nextGen; g++ {
			run := r.runs[g]
			if run.refs > 0 {
				moves = append(moves, move{"releaseLease", g, 0})
			}
			w, hasW := r.watchers[g]
			if !hasW {
				continue
			}
			sl := r.slots[run.key]
			liveForRun := r.phase == "PhaseOpen" && sl != nil && sl.runGen == g && sl.state == "ERunning"
			switch w {
			case "WWaitingProc":
				switch {
				case run.alive:
					moves = append(moves, move{"procSelfExit", g, 0})
				case liveForRun:
					moves = append(moves, move{"watcherWakeClaim", g, 0})
				case sl == nil || sl.runGen != g || sl.state != "EStopping":
					moves = append(moves, move{"watcherWakeSkip", g, 0})
				}
			case "WWaitLock":
				if sl != nil && sl.lockedBy == 0 {
					moves = append(moves, move{"watcherAcquireLock", g, 0})
				}
				if r.phase == "PhaseClosing" {
					moves = append(moves, move{"watcherAbortClose", g, 0})
				}
			case "WInOnExit":
				moves = append(moves, move{"watcherFinishOnExit", g, 0}, move{"watcherFinishOnExit", g, 1})
			}
		}

		if len(moves) == 0 {
			break
		}
		m := moves[rng.IntN(len(moves))]
		switch m.act {
		case "runOpen":
			r.runOpen()
		case "runBeginClose":
			r.runBeginClose()
		case "shutdownStopSlot":
			r.shutdownStopSlot(m.a)
		case "shutdownClearStopped":
			r.shutdownClearStopped(m.a)
		case "runFinishClose":
			r.runFinishClose()
		case "editEnterWait":
			r.editEnterWait(m.a, m.b)
		case "editAcquireOk":
			r.editAcquireOk(m.a)
		case "editWaitAbort":
			r.editWaitAbort(m.a)
		case "editRelease":
			r.editRelease(m.a)
		case "entryPutStopped":
			r.entryPutStopped(m.a)
		case "entryStartBegin":
			r.entryStartBegin(m.a)
		case "entryStartOk":
			r.entryStartOk(m.a)
		case "entryStartFail":
			r.entryStartFail(m.a)
		case "entryStopBegin":
			r.entryStopBegin(m.a, m.b == 1)
		case "entryDrainDone":
			r.entryDrainDone(m.a, m.b == 1)
		case "entryStopFinish":
			r.entryStopFinish(m.a)
		case "entryRemoveStopped":
			r.entryRemoveStopped(m.a)
		case "acquireLease":
			r.acquireLease(m.a)
		case "releaseLease":
			r.releaseLease(m.a)
		case "procSelfExit":
			r.procSelfExit(m.a)
		case "watcherWakeSkip":
			r.watcherWakeSkip(m.a)
		case "watcherWakeClaim":
			r.watcherWakeClaim(m.a)
		case "watcherAcquireLock":
			r.watcherAcquireLock(m.a)
		case "watcherAbortClose":
			r.watcherAbortClose(m.a)
		case "watcherFinishOnExit":
			r.watcherFinishOnExit(m.a, m.b == 1)
		}
	}
	return r.frames
}
