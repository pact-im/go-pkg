package clock_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/clock/fakeclock"
)

type timerOpKind uint8

const (
	opReset timerOpKind = iota
	opStop
	opRecv
)

type timerOp struct {
	kind timerOpKind
	call int64
	ret  int64
	res  bool // return value of Stop()
}

// checkTimerLinearizable checks whether ops is linearizable against the
// two-state ({Stopped, Armed}) Timer sequential specification.
func checkTimerLinearizable(ops []timerOp) bool {
	n := len(ops)
	if n > 64 {
		panic("checkTimerLinearizable supports up to 64 operations")
	}

	type memoKey struct {
		done  uint64
		armed bool
	}
	failed := make(map[memoKey]struct{})

	var dfs func(done uint64, armed bool) bool
	dfs = func(done uint64, armed bool) bool {
		if done == (uint64(1)<<n)-1 {
			return true
		}
		key := memoKey{done: done, armed: armed}
		if _, seen := failed[key]; seen {
			return false
		}

		minRet := int64(1<<62 - 1)
		for i := range n {
			if done&(uint64(1)<<i) == 0 && ops[i].ret < minRet {
				minRet = ops[i].ret
			}
		}

		for i := range n {
			bit := uint64(1) << i
			if done&bit != 0 || ops[i].call > minRet {
				continue
			}

			var nextArmed, ok bool
			switch ops[i].kind {
			case opReset:
				nextArmed, ok = true, true
			case opStop:
				nextArmed, ok = false, ops[i].res == armed
			case opRecv:
				nextArmed, ok = false, armed
			}
			if ok && dfs(done|bit, nextArmed) {
				return true
			}
		}

		failed[key] = struct{}{}
		return false
	}

	return dfs(0, false)
}

func TestLinearizabilityCheckerSanity(t *testing.T) {
	t.Run("ValidOverlappingStopAndRecv", func(t *testing.T) {
		ops := []timerOp{
			{kind: opReset, call: 0, ret: 1},
			{kind: opStop, call: 2, ret: 5, res: false},
			{kind: opRecv, call: 3, ret: 4},
		}
		if !checkTimerLinearizable(ops) {
			t.Fatal("valid history rejected")
		}
	})

	t.Run("RejectsDoubleTrueStop", func(t *testing.T) {
		ops := []timerOp{
			{kind: opReset, call: 0, ret: 1},
			{kind: opStop, call: 2, ret: 4, res: true},
			{kind: opStop, call: 2, ret: 4, res: true},
		}
		if checkTimerLinearizable(ops) {
			t.Fatal("non-linearizable double-true Stop accepted")
		}
	})

	t.Run("RejectsStaleRecvAfterStop", func(t *testing.T) {
		ops := []timerOp{
			{kind: opReset, call: 0, ret: 1},
			{kind: opStop, call: 2, ret: 3, res: true},
			{kind: opRecv, call: 4, ret: 5},
		}
		if checkTimerLinearizable(ops) {
			t.Fatal("non-linearizable stale Recv after Stop accepted")
		}
	})
}

func TestEventTimerLinearizability(t *testing.T) {
	t.Run("OverlappingResetStopFireRecv", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tm := clock.New(s).Timer(time.Hour)
			tm.Stop()

			var (
				mu    sync.Mutex
				tick  atomic.Int64
				ops   []timerOp
				gate  = newStepGate()
				armed bool
			)
			record := func(op timerOp) {
				mu.Lock()
				ops = append(ops, op)
				mu.Unlock()
			}

			s.onSched = func(id int, _ time.Duration, ev *scriptedEvent) {
				switch id {
				case 2:
					ev.fire(time.Unix(2, 0).UTC())
				case 3:
					if !armed {
						armed = true
						gate.entered <- id
						<-gate.release
					}
				}
			}

			c1 := tick.Add(1)
			tm.Reset(time.Second)
			record(timerOp{kind: opReset, call: c1, ret: tick.Add(1)})

			synctest.Wait()
			c2 := tick.Add(1)
			<-tm.C()
			record(timerOp{kind: opRecv, call: c2, ret: tick.Add(1)})

			var wg sync.WaitGroup
			wg.Go(func() {
				c3 := tick.Add(1)
				tm.Reset(time.Second)
				record(timerOp{kind: opReset, call: c3, ret: tick.Add(1)})
			})

			<-gate.entered
			c4 := tick.Add(1)
			stopped := tm.Stop()
			record(timerOp{kind: opStop, call: c4, ret: tick.Add(1), res: stopped})

			close(gate.release)
			wg.Wait()

			c5 := tick.Add(1)
			stopped2 := tm.Stop()
			record(timerOp{kind: opStop, call: c5, ret: tick.Add(1), res: stopped2})

			if !checkTimerLinearizable(ops) {
				t.Fatalf("eventTimer history is not linearizable: %+v", ops)
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("FakeClockTimerLinearizability", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			fc := fakeclock.Unix()
			tm := fc.Timer(time.Hour)
			tm.Stop()

			var tick atomic.Int64
			var ops []timerOp

			c1 := tick.Add(1)
			tm.Reset(time.Second)
			ops = append(ops, timerOp{kind: opReset, call: c1, ret: tick.Add(1)})

			fc.Advance(time.Second)

			c2 := tick.Add(1)
			res2 := tm.Stop()
			ops = append(ops, timerOp{kind: opStop, call: c2, ret: tick.Add(1), res: res2})

			c3 := tick.Add(1)
			tm.Reset(2 * time.Second)
			ops = append(ops, timerOp{kind: opReset, call: c3, ret: tick.Add(1)})

			fc.Advance(2 * time.Second)

			c4 := tick.Add(1)
			<-tm.C()
			ops = append(ops, timerOp{kind: opRecv, call: c4, ret: tick.Add(1)})

			c5 := tick.Add(1)
			res5 := tm.Stop()
			ops = append(ops, timerOp{kind: opStop, call: c5, ret: tick.Add(1), res: res5})

			if !checkTimerLinearizable(ops) {
				t.Fatalf("fakeclock timer history is not linearizable: %+v", ops)
			}
		})
	})
}
