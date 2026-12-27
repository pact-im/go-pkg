package amqpprocess

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	goAMQPTraceSeeds = 20
	goAMQPTraceSteps = 35
)

// TestRecordAMQPGoTraces drives the real [connCore] and two [channelHandle]
// instances under [testing/synctest] with deterministic schedules and writes
// ITF traces to [testing.T.ArtifactDir] for reverse validation by Lean's
// `tracecheck --require-coverage` (`Go → Lean`).
func TestRecordAMQPGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	t.Run("lifecycle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			frames := recordAMQPLifecycleRun(t)
			writeITFTrace(t, dir, "amqp_go_lifecycle.itf.json", frames)
		})
	})
	for seed := range uint64(goAMQPTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0xA11CE))
				frames := recordAMQPRun(t, rng)
				writeITFTrace(t, dir, fmt.Sprintf("amqp_go%d.itf.json", seed), frames)
			})
		})
	}
}

type amqpRecorder struct {
	t           *testing.T
	h           *replayHarness
	ct          [3]amqpChanTrack
	connClosing bool
	frames      []itfAMQPFrame
}

type amqpChanTrack struct {
	phase    string
	epGen    uint64
	afterGen uint64
}

func newAMQPRecorder(t *testing.T) *amqpRecorder {
	t.Helper()
	r := &amqpRecorder{
		t: t,
		h: newReplayHarness(),
		ct: [3]amqpChanTrack{
			{},
			{phase: "ChIdle"},
			{phase: "ChIdle"},
		},
	}
	r.frames = []itfAMQPFrame{r.snapshot("init", 0)}
	return r
}

func (r *amqpRecorder) chanAlive(rc *replayChan) bool {
	rc.handle.mu.RLock()
	act := rc.handle.active
	rc.handle.mu.RUnlock()
	return act != nil && !act.ch.IsClosed()
}

func (r *amqpRecorder) snapshot(act string, id int) itfAMQPFrame {
	r.h.conn.mu.Lock()
	nextGen := r.h.conn.nextGen
	var curGen uint64
	var connAlive bool
	if r.h.conn.epoch != nil {
		curGen = r.h.conn.epoch.gen
		connAlive = !r.h.conn.epoch.conn.IsClosed()
	}
	connPhaseTag := "CIdle"
	switch {
	case r.connClosing:
		connPhaseTag = "CClosing"
		curGen = 0
		connAlive = false
	case r.h.conn.phase == connRunning:
		connPhaseTag = "CRunning"
	}
	r.h.conn.mu.Unlock()

	chans := make(itfMap[itfInt, itfChanState], 2)
	for i := 1; i <= 2; i++ {
		rc := r.h.chans[i]
		var chAlive bool
		switch r.ct[i].phase {
		case "ChActive":
			chAlive = r.chanAlive(rc)
		case "ChDraining":
			chAlive = connAlive && r.ct[i].epGen == curGen
		}
		chans[itfInt(i)] = itfChanState{
			Phase:    itfUnitTag(r.ct[i].phase),
			EpGen:    itfInt(r.ct[i].epGen),
			AfterGen: itfInt(r.ct[i].afterGen),
			ChAlive:  chAlive,
			Leases:   itfInt(len(rc.leases)),
			Waiters:  itfInt(len(rc.waiters)),
		}
	}

	var f itfAMQPFrame
	f.Action = act
	if id > 0 {
		f.Picks.ID = itfSome(itfInt(id))
	}
	f.S = itfSysState{
		ConnPhase: itfUnitTag(connPhaseTag),
		NextGen:   itfInt(nextGen),
		CurGen:    itfInt(curGen),
		ConnAlive: connAlive,
		Chans:     chans,
	}
	return f
}

func (r *amqpRecorder) record(act string, id int) {
	r.frames = append(r.frames, r.snapshot(act, id))
}

func (r *amqpRecorder) do(act string, id int) {
	r.t.Helper()
	rc := r.h.chans[id]
	switch act {
	case "doConnStart":
		r.h.startConn(r.t.Context())
		r.record("doConnStart", 0)
	case "doConnDialOk":
		fc := newFakeConn()
		r.h.curConn = fc
		r.h.dialGate <- fc
		synctest.Wait()
		r.record("doConnDialOk", 0)
	case "doConnDrop":
		r.h.curConn.drop(&amqp.Error{Code: 320, Reason: "go-trace"}, true)
		// If any channel is still ChWaitingEpoch and Go eagerly entered setup
		// on the now-dead connection, unblock that stale setup attempt.
		for i := 1; i <= 2; i++ {
			if r.ct[i].phase == "ChWaitingEpoch" && r.h.chans[i].running {
				select {
				case r.h.chans[i].openGate <- errors.New("stale epoch"):
				default:
				}
			}
		}
		synctest.Wait()
		r.record("doConnDrop", 0)
	case "doConnHandleNotifyClose":
		r.h.curConn.signalNotifyClose(&amqp.Error{Code: 320, Reason: "go-trace"})
		synctest.Wait()
		r.record("doConnHandleNotifyClose", 0)
	case "doConnBeginClose":
		close(r.h.connRelease)
		r.connClosing = true
		r.record("doConnBeginClose", 0)
	case "doConnFinishClose":
		synctest.Wait()
		if err := <-r.h.connDone; err != nil {
			r.t.Fatalf("conn.run() = %v, want nil", err)
		}
		r.h.connRunning = false
		r.connClosing = false
		r.record("doConnFinishClose", 0)
	case "doChanStart":
		rc.start(r.t.Context(), &r.h.conn)
		r.ct[id] = amqpChanTrack{phase: "ChWaitingEpoch"}
		r.record("doChanStart", id)
	case "doChanAcquireEpoch":
		r.h.conn.mu.Lock()
		curGen := r.h.conn.epoch.gen
		r.h.conn.mu.Unlock()
		r.ct[id].phase = "ChOpening"
		r.ct[id].epGen = curGen
		r.ct[id].afterGen = curGen
		r.record("doChanAcquireEpoch", id)
	case "doChanOpenOk":
		rc.openGate <- nil
		synctest.Wait()
		r.ct[id].phase = "ChActive"
		r.record("doChanOpenOk", id)
		if len(rc.waiters) > 0 {
			rc.collectWaiterAcquire(r.t)
			r.record("doWaiterAcquire", id)
		}
	case "doChanOpenFailConnAlive":
		rc.openGate <- errors.New("go-trace setup fail")
		synctest.Wait()
		r.record("doChanOpenFailConnAlive", id)
	case "doChanOpenFailConnDead":
		rc.openGate <- errors.New("go-trace conn dead")
		synctest.Wait()
		r.ct[id].phase = "ChWaitingEpoch"
		r.ct[id].epGen = 0
		r.record("doChanOpenFailConnDead", id)
	case "doChanDrop":
		rc.mu.Lock()
		ch := rc.curCh
		rc.mu.Unlock()
		ch.drop(&amqp.Error{Code: 404, Reason: "go-trace ch drop"})
		synctest.Wait()
		r.record("doChanDrop", id)
	case "doChanBeginUnwind":
		r.ct[id].phase = "ChUnwinding"
		r.record("doChanBeginUnwind", id)
	case "doChanFinishUnwind":
		r.h.conn.mu.Lock()
		var curGen uint64
		var connAlive bool
		if r.h.conn.epoch != nil {
			curGen = r.h.conn.epoch.gen
			connAlive = !r.h.conn.epoch.conn.IsClosed()
		}
		r.h.conn.mu.Unlock()
		if connAlive && curGen == r.ct[id].epGen {
			r.ct[id].phase = "ChOpening"
		} else {
			r.ct[id].phase = "ChWaitingEpoch"
			r.ct[id].epGen = 0
		}
		r.record("doChanFinishUnwind", id)
	case "doLeaseAcquire":
		rc.acquireLease(r.t)
		r.record("doLeaseAcquire", id)
	case "doLeaseRelease":
		rc.releaseLease(r.t)
		r.record("doLeaseRelease", id)
	case "doWaiterStart":
		rc.startWaiter(r.t.Context())
		r.record("doWaiterStart", id)
	case "doWaiterCancel":
		rc.cancelWaiter(r.t)
		r.record("doWaiterCancel", id)
	case "doWaiterAcquire":
		rc.collectWaiterAcquire(r.t)
		r.record("doWaiterAcquire", id)
	case "doChanBeginGracefulStop":
		rc.stopGraceful()
		synctest.Wait()
		rc.drainClosedWaiters(r.t)
		r.ct[id].phase = "ChDraining"
		r.record("doChanBeginGracefulStop", id)
	case "doChanFinishGracefulStop":
		rc.waitDone(r.t)
		r.ct[id] = amqpChanTrack{phase: "ChIdle"}
		r.record("doChanFinishGracefulStop", id)
	case "doChanStopWhileWaiting":
		rc.stopGraceful()
		synctest.Wait()
		rc.drainClosedWaiters(r.t)
		rc.waitDone(r.t)
		r.ct[id] = amqpChanTrack{phase: "ChIdle"}
		r.record("doChanStopWhileWaiting", id)
	default:
		r.t.Fatalf("unknown recorder action %q", act)
	}
}

// recordAMQPLifecycleRun deterministically exercises channel-drop live-conn
// reuse, direct lease acquire/drain, and full connection close/reopen.
func recordAMQPLifecycleRun(t *testing.T) []itfAMQPFrame {
	t.Helper()
	r := newAMQPRecorder(t)
	defer r.h.cleanup(t)

	r.do("doConnStart", 0)
	r.do("doConnDialOk", 0)
	r.do("doChanStart", 1)
	r.do("doChanAcquireEpoch", 1)
	r.do("doChanOpenFailConnAlive", 1)
	r.do("doChanOpenOk", 1)
	r.do("doLeaseAcquire", 1)
	r.do("doChanDrop", 1)
	r.do("doChanBeginUnwind", 1)
	r.do("doLeaseRelease", 1)
	r.do("doChanFinishUnwind", 1) // live connection reuse (chanFinishUnwindLive)
	r.do("doChanOpenOk", 1)
	r.do("doLeaseAcquire", 1)
	r.do("doChanBeginGracefulStop", 1)
	r.do("doLeaseRelease", 1)
	r.do("doChanFinishGracefulStop", 1)
	r.do("doConnBeginClose", 0)
	r.do("doConnFinishClose", 0)
	return r.frames
}

func recordAMQPRun(t *testing.T, rng *rand.Rand) []itfAMQPFrame {
	t.Helper()
	r := newAMQPRecorder(t)
	defer r.h.cleanup(t)

	r.do("doConnStart", 0)

	for range goAMQPTraceSteps {
		r.h.conn.mu.Lock()
		nextGen := r.h.conn.nextGen
		var curGen uint64
		var connAlive bool
		if r.h.conn.epoch != nil {
			curGen = r.h.conn.epoch.gen
			connAlive = !r.h.conn.epoch.conn.IsClosed()
		}
		cPhase := r.h.conn.phase
		r.h.conn.mu.Unlock()

		type move struct {
			act string
			id  int
		}
		var moves []move

		switch {
		case r.connClosing:
			moves = append(moves, move{"doConnFinishClose", 0})
		case !r.h.connRunning:
			moves = append(moves, move{"doConnStart", 0})
		default:
			if cPhase == connRunning && curGen == 0 && nextGen < 3 {
				noLive := true
				for i := 1; i <= 2; i++ {
					if r.ct[i].phase == "ChActive" && r.chanAlive(r.h.chans[i]) {
						noLive = false
					}
				}
				if noLive {
					moves = append(moves, move{"doConnDialOk", 0})
				}
			}
			if cPhase == connRunning && curGen > 0 && connAlive {
				moves = append(moves, move{"doConnDrop", 0})
			}
			if cPhase == connRunning && curGen > 0 && !connAlive {
				moves = append(moves, move{"doConnHandleNotifyClose", 0})
			}
			if cPhase == connRunning && r.ct[1].phase == "ChIdle" && r.ct[2].phase == "ChIdle" {
				moves = append(moves, move{"doConnBeginClose", 0})
			}
		}

		for i := 1; i <= 2; i++ {
			rc := r.h.chans[i]
			chAlive := r.ct[i].phase == "ChActive" && r.chanAlive(rc)

			switch r.ct[i].phase {
			case "ChIdle":
				if cPhase == connRunning && !r.connClosing && r.h.connRunning {
					moves = append(moves, move{"doChanStart", i})
				}
			case "ChWaitingEpoch":
				if cPhase == connRunning && connAlive && curGen > r.ct[i].afterGen {
					moves = append(moves, move{"doChanAcquireEpoch", i})
				}
				if len(rc.waiters) < 1 {
					moves = append(moves, move{"doWaiterStart", i})
				}
				if len(rc.waiters) > 0 {
					moves = append(moves, move{"doWaiterCancel", i})
				}
				moves = append(moves, move{"doChanStopWhileWaiting", i})
			case "ChOpening":
				if connAlive && curGen == r.ct[i].epGen {
					moves = append(moves, move{"doChanOpenOk", i}, move{"doChanOpenFailConnAlive", i})
				} else {
					moves = append(moves, move{"doChanOpenFailConnDead", i})
				}
			case "ChActive":
				if chAlive {
					moves = append(moves, move{"doChanDrop", i})
					if len(rc.leases) < 2 {
						moves = append(moves, move{"doLeaseAcquire", i})
					}
					if len(rc.waiters) > 0 && len(rc.leases) < 2 {
						moves = append(moves, move{"doWaiterAcquire", i})
					}
					moves = append(moves, move{"doChanBeginGracefulStop", i})
				} else {
					moves = append(moves, move{"doChanBeginUnwind", i})
				}
				if len(rc.leases) > 0 {
					moves = append(moves, move{"doLeaseRelease", i})
				}
			case "ChUnwinding":
				if len(rc.leases) > 0 {
					moves = append(moves, move{"doLeaseRelease", i})
				} else {
					moves = append(moves, move{"doChanFinishUnwind", i})
				}
			case "ChDraining":
				if len(rc.leases) > 0 {
					moves = append(moves, move{"doLeaseRelease", i})
				} else {
					moves = append(moves, move{"doChanFinishGracefulStop", i})
				}
			}
		}

		if len(moves) == 0 {
			break
		}
		m := moves[rng.IntN(len(moves))]
		r.do(m.act, m.id)
	}

	return r.frames
}
