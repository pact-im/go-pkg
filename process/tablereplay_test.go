package process_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

type itfSlot struct {
	State    itfTag `json:"state"`
	RunGen   itfTag `json:"runGen"`
	LockedBy itfTag `json:"lockedBy"`
}

func (s itfSlot) runGen(t *testing.T) (int, bool) {
	t.Helper()
	if s.RunGen.Tag != "SomeGen" {
		return 0, false
	}
	var g itfInt
	if err := json.Unmarshal(s.RunGen.Value, &g); err != nil {
		t.Fatalf("unmarshal SomeGen: %v", err)
	}
	return int(g), true
}

type itfRun struct {
	Key     itfInt     `json:"key"`
	Alive   bool       `json:"alive"`
	Rundown itfRundown `json:"rundown"`
}

type itfTableState struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		TID      itfOption[itfInt] `json:"tid"`
		K        itfOption[itfInt] `json:"k"`
		G        itfOption[itfInt] `json:"g"`
		Rem      itfOption[bool]   `json:"rem"`
		TimedOut itfOption[bool]   `json:"timedOut"`
	} `json:"mbt::nondetPicks"`
	State struct {
		Phase       itfTag                  `json:"phase"`
		ActiveOps   itfInt                  `json:"activeOps"`
		Slots       itfMap[itfInt, itfSlot] `json:"slots"`
		Runs        itfMap[itfInt, itfRun]  `json:"runs"`
		Watchers    itfMap[itfInt, itfTag]  `json:"watchers"`
		OnExitCount itfMap[itfInt, itfInt]  `json:"onExitCount"`
	} `json:"tableSmall::table::s"`
}

func parseEntryState(t *testing.T, tag string) process.EntryState {
	t.Helper()
	switch tag {
	case "EAbsent":
		return process.EntryAbsent
	case "EStopped":
		return process.EntryStopped
	case "EStarting":
		return process.EntryStarting
	case "ERunning":
		return process.EntryRunning
	case "EStopping":
		return process.EntryStopping
	default:
		t.Fatalf("unknown Quint EntryState tag %q", tag)
		return 0
	}
}

type replayTableWorker struct {
	gen       int
	startGate chan error
	stopGate  chan struct{}
	selfExit  chan struct{}
}

func newReplayTableWorker(gen int) *replayTableWorker {
	return &replayTableWorker{
		gen:       gen,
		startGate: make(chan error, 1),
		stopGate:  make(chan struct{}),
		selfExit:  make(chan struct{}),
	}
}

func (w *replayTableWorker) Run(ctx context.Context, callback process.Callback) error {
	if err := <-w.startGate; err != nil {
		return err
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

	_ = callback(cbCtx)
	<-w.stopGate
	return nil
}

type editCmdKind uint8

const (
	cmdPutStopped editCmdKind = iota
	cmdStart
	cmdStop
	cmdRemove
	cmdRelease
)

type editCmd struct {
	kind   editCmdKind
	worker *replayTableWorker
	ctx    context.Context
	ack    chan error
}

type editThread struct {
	key        int
	spawned    bool
	cancel     context.CancelFunc
	acquired   chan struct{}
	cmds       chan editCmd
	done       chan error
	stopCancel context.CancelFunc
	stopAck    chan error
	startAck   chan error
	curWorker  *replayTableWorker
}

func TestQuintTableReplay(t *testing.T) {
	errStartFail := errors.New("replay start fail")
	traces := loadITFTraces[itfTableState](t, "table*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(s itfTableState) string { return s.Action }, []string{
			"runOpen", "runBeginClose", "shutdownStopSlot", "shutdownClearStopped", "runFinishClose",
			"editEnterWait", "editAcquireOk", "editWaitAbort", "editRelease",
			"entryPutStopped", "entryStartBegin", "entryStartOk", "entryStartFail",
			"entryStopBegin", "entryDrainDone", "entryStopFinish", "entryRemoveStopped",
			"acquireLease", "releaseLease", "procSelfExit",
			"watcherWakeSkip", "watcherWakeClaim", "watcherAcquireLock",
			"watcherAbortClose", "watcherFinishOnExit",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var onExitMu sync.Mutex
				onExitCount := make(map[int]int)
				onExitEntered := make(map[int]chan struct{})
				onExitCmd := make(map[int]chan bool)

				tbl := process.Table[int, *replayTableWorker]{
					OnExit: func(ctx context.Context, _ int, e *process.Entry[*replayTableWorker], inst *replayTableWorker, _ error) {
						onExitMu.Lock()
						onExitCount[inst.gen]++
						ent := onExitEntered[inst.gen]
						cmd := onExitCmd[inst.gen]
						onExitMu.Unlock()
						if ent != nil {
							close(ent)
						}
						if cmd != nil {
							if <-cmd {
								_ = e.Remove(ctx)
							}
						}
					},
				}

				var runCancel context.CancelFunc
				var cbRelease chan struct{}
				var runDone chan error

				threads := make(map[int]*editThread)
				workers := make(map[int]*replayTableWorker)
				leases := make(map[int][]func())
				nextGen := 1

				closeWorkerStop := func(w *replayTableWorker) {
					select {
					case <-w.stopGate:
					default:
						close(w.stopGate)
					}
				}

				defer func() {
					for _, ls := range leases {
						for _, rel := range ls {
							rel()
						}
					}
					for _, w := range workers {
						select {
						case w.startGate <- errStartFail:
						default:
						}
						closeWorkerStop(w)
					}
					onExitMu.Lock()
					for _, cmd := range onExitCmd {
						select {
						case cmd <- false:
						default:
						}
					}
					onExitMu.Unlock()
					synctest.Wait()
					for _, th := range threads {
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
					if cbRelease != nil {
						select {
						case <-cbRelease:
						default:
							close(cbRelease)
						}
						if runDone != nil {
							select {
							case err := <-runDone:
								_ = err
							default:
								runCancel()
								err := <-runDone
								_ = err
							}
						}
					}
					synctest.Wait()
				}()

				spawnEdit := func(th *editThread) {
					ctx, cancel := context.WithCancel(t.Context())
					th.spawned = true
					th.cancel = cancel
					th.acquired = make(chan struct{})
					th.cmds = make(chan editCmd)
					th.done = make(chan error, 1)
					go func() {
						th.done <- tbl.Edit(ctx, th.key, func(ectx context.Context, e *process.Entry[*replayTableWorker]) error {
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

				for i, st := range tr.states {
					switch st.Action {
					case "init":
					case "runOpen":
						runCtx, cancel := context.WithCancel(t.Context())
						defer cancel()
						runCancel = cancel
						opened := make(chan struct{})
						cbRelease = make(chan struct{})
						runDone = make(chan error, 1)
						go func() {
							runDone <- tbl.Run(runCtx, func(_ context.Context) error {
								close(opened)
								<-cbRelease
								return nil
							})
						}()
						<-opened
						synctest.Wait()
					case "runBeginClose":
						close(cbRelease)
						synctest.Wait()
					case "shutdownStopSlot":
						k := int(st.Picks.K.must(t))
						for _, w := range workers {
							if w != nil {
								closeWorkerStop(w)
							}
						}
						_ = k
						synctest.Wait()
					case "shutdownClearStopped":
						synctest.Wait()
					case "runFinishClose":
						hasLeases := false
						for _, ls := range leases {
							if len(ls) > 0 {
								hasLeases = true
								break
							}
						}
						if hasLeases {
							runCancel()
							synctest.Wait()
						}
						err := <-runDone
						if !hasLeases && err != nil {
							t.Fatalf("step %d (runFinishClose): Run() = %v", i, err)
						}
						runDone = nil
						cbRelease = nil
						runCancel()
						synctest.Wait()
					case "editEnterWait":
						tid := int(st.Picks.TID.must(t))
						k := int(st.Picks.K.must(t))
						threads[tid] = &editThread{key: k}
					case "editAcquireOk":
						tid := int(st.Picks.TID.must(t))
						th := threads[tid]
						spawnEdit(th)
						<-th.acquired
						synctest.Wait()
					case "editWaitAbort":
						tid := int(st.Picks.TID.must(t))
						th := threads[tid]
						if st.State.Phase.Tag != "PhaseOpen" {
							err := tbl.Edit(t.Context(), th.key, func(_ context.Context, _ *process.Entry[*replayTableWorker]) error {
								t.Errorf("step %d (editWaitAbort): Edit callback ran while closed", i)
								return nil
							})
							if !errors.Is(err, process.ErrClosed) {
								t.Fatalf("step %d (editWaitAbort closed): Edit() = %v, want ErrClosed", i, err)
							}
						} else {
							sl, hasSlot := st.State.Slots[itfInt(th.key)]
							if hasSlot && sl.LockedBy.Tag != "NoThread" {
								spawnEdit(th)
								th.cancel()
								synctest.Wait()
								err := <-th.done
								if !errors.Is(err, context.Canceled) {
									t.Fatalf("step %d (editWaitAbort): Edit() = %v, want context.Canceled", i, err)
								}
							}
						}
						delete(threads, tid)
					case "editRelease":
						tid := int(st.Picks.TID.must(t))
						th := threads[tid]
						th.cmds <- editCmd{kind: cmdRelease}
						synctest.Wait()
						if err := <-th.done; err != nil {
							t.Fatalf("step %d (editRelease): Edit() = %v", i, err)
						}
						th.cancel()
						delete(threads, tid)
					case "entryPutStopped":
						tid := int(st.Picks.TID.must(t))
						ack := make(chan error, 1)
						threads[tid].cmds <- editCmd{kind: cmdPutStopped, ack: ack}
						synctest.Wait()
						if err := <-ack; err != nil {
							t.Fatalf("step %d (entryPutStopped): PutStopped() = %v", i, err)
						}
					case "entryStartBegin":
						tid := int(st.Picks.TID.must(t))
						g := nextGen
						nextGen++
						w := newReplayTableWorker(g)
						workers[g] = w
						onExitMu.Lock()
						onExitEntered[g] = make(chan struct{})
						onExitCmd[g] = make(chan bool, 1)
						onExitMu.Unlock()
						th := threads[tid]
						th.curWorker = w
						th.startAck = make(chan error, 1)
						th.cmds <- editCmd{kind: cmdStart, worker: w, ack: th.startAck}
						synctest.Wait()
					case "entryStartOk":
						tid := int(st.Picks.TID.must(t))
						th := threads[tid]
						th.curWorker.startGate <- nil
						synctest.Wait()
						if err := <-th.startAck; err != nil {
							t.Fatalf("step %d (entryStartOk): Start() = %v", i, err)
						}
					case "entryStartFail":
						tid := int(st.Picks.TID.must(t))
						th := threads[tid]
						th.curWorker.startGate <- errStartFail
						synctest.Wait()
						if err := <-th.startAck; !errors.Is(err, errStartFail) {
							t.Fatalf("step %d (entryStartFail): Start() = %v, want %v", i, err, errStartFail)
						}
					case "entryStopBegin":
						tid := int(st.Picks.TID.must(t))
						rem := st.Picks.Rem.must(t)
						th := threads[tid]
						g, ok := st.State.Slots[itfInt(th.key)].runGen(t)
						if !ok {
							t.Fatalf("step %d (entryStopBegin): slot %d has no runGen", i, th.key)
						}
						th.curWorker = workers[g]
						sctx, scancel := context.WithCancel(t.Context())
						th.stopCancel = scancel
						th.stopAck = make(chan error, 1)
						kind := cmdStop
						if rem {
							kind = cmdRemove
						}
						th.cmds <- editCmd{kind: kind, ctx: sctx, ack: th.stopAck}
						synctest.Wait()
					case "entryDrainDone":
						tid := int(st.Picks.TID.must(t))
						timedOut := st.Picks.TimedOut.must(t)
						if timedOut {
							threads[tid].stopCancel()
						}
						synctest.Wait()
					case "entryStopFinish":
						tid := int(st.Picks.TID.must(t))
						th := threads[tid]
						closeWorkerStop(th.curWorker)
						synctest.Wait()
						err := <-th.stopAck
						_ = err
						th.stopCancel()
					case "entryRemoveStopped":
						tid := int(st.Picks.TID.must(t))
						ack := make(chan error, 1)
						threads[tid].cmds <- editCmd{kind: cmdRemove, ctx: t.Context(), ack: ack}
						synctest.Wait()
						if err := <-ack; err != nil {
							t.Fatalf("step %d (entryRemoveStopped): Remove() = %v", i, err)
						}
					case "acquireLease":
						k := int(st.Picks.K.must(t))
						w, rel, err := tbl.Acquire(k)
						if err != nil {
							t.Fatalf("step %d (acquireLease): Acquire(%d) = %v", i, k, err)
						}
						leases[w.gen] = append(leases[w.gen], rel)
					case "releaseLease":
						g := int(st.Picks.G.must(t))
						ls := leases[g]
						rel := ls[len(ls)-1]
						leases[g] = ls[:len(ls)-1]
						rel()
						synctest.Wait()
					case "procSelfExit":
						g := int(st.Picks.G.must(t))
						close(workers[g].selfExit)
						synctest.Wait()
					case "watcherWakeClaim":
						synctest.Wait()
					case "watcherWakeSkip", "watcherAbortClose":
						g := int(st.Picks.G.must(t))
						closeWorkerStop(workers[g])
						synctest.Wait()
					case "watcherAcquireLock":
						g := int(st.Picks.G.must(t))
						closeWorkerStop(workers[g])
						synctest.Wait()
						if st.State.Watchers[itfInt(g)].Tag == "WInOnExit" {
							onExitMu.Lock()
							ent := onExitEntered[g]
							onExitMu.Unlock()
							<-ent
						}
					case "watcherFinishOnExit":
						g := int(st.Picks.G.must(t))
						rem := st.Picks.Rem.must(t)
						onExitMu.Lock()
						cmd := onExitCmd[g]
						onExitMu.Unlock()
						cmd <- rem
						synctest.Wait()
					default:
						t.Fatalf("step %d: unknown table action %q", i, st.Action)
					}

					if st.State.Phase.Tag == "PhaseOpen" || st.State.Phase.Tag == "PhaseIdle" {
						wantLen := 0
						for _, k := range []int{1, 2} {
							wantState := process.EntryAbsent
							if sl, ok := st.State.Slots[itfInt(k)]; ok {
								wantState = parseEntryState(t, sl.State.Tag)
							}
							if wantState != process.EntryAbsent {
								wantLen++
							}
							if got := tbl.State(k); got != wantState {
								t.Fatalf("step %d (%s): State(%d) = %v, want %v", i, st.Action, k, got, wantState)
							}
						}
						if got := tbl.Len(); got != wantLen {
							t.Fatalf("step %d (%s): Len() = %d, want %d", i, st.Action, got, wantLen)
						}
					}

					for g, r := range st.State.Runs {
						if got := len(leases[int(g)]); got != int(r.Rundown.Refs) {
							t.Fatalf("step %d (%s): run %d refs = %d, want %d", i, st.Action, g, got, r.Rundown.Refs)
						}
					}

					onExitMu.Lock()
					for g, want := range st.State.OnExitCount {
						if got := onExitCount[int(g)]; got != int(want) {
							onExitMu.Unlock()
							t.Fatalf("step %d (%s): onExitCount[%d] = %d, want %d", i, st.Action, g, got, want)
						}
					}
					onExitMu.Unlock()
				}
			})
		})
	}
}
