package amqpprocess

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
)

type itfChanState struct {
	Phase    itfTag `json:"phase"`
	EpGen    itfInt `json:"epGen"`
	AfterGen itfInt `json:"afterGen"`
	ChAlive  bool   `json:"chAlive"`
	Leases   itfInt `json:"leases"`
	Waiters  itfInt `json:"waiters"`
}

type itfSysState struct {
	ConnPhase itfTag                       `json:"connPhase"`
	NextGen   itfInt                       `json:"nextGen"`
	CurGen    itfInt                       `json:"curGen"`
	ConnAlive bool                         `json:"connAlive"`
	Chans     itfMap[itfInt, itfChanState] `json:"chans"`
}

type itfAMQPFrame struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		ID itfOption[itfInt] `json:"id"`
	} `json:"mbt::nondetPicks"`
	S itfSysState `json:"amqpSmall::amqp::s"`
}

type replayWaiter struct {
	cancel context.CancelFunc
	res    chan waiterResult
}

type waiterResult struct {
	a   *activeChannel[*fakeChannel]
	err error
}

type replayChan struct {
	handle   channelHandle[*fakeConn, *fakeChannel]
	openGate chan error
	release  chan struct{}
	done     chan error

	mu      sync.Mutex
	curCh   *fakeChannel
	leases  []*activeChannel[*fakeChannel]
	waiters []*replayWaiter
	running bool
}

func (rc *replayChan) start(ctx context.Context, conn *connCore[*fakeConn, *fakeChannel]) {
	rc.openGate = make(chan error, 1)
	rc.release = make(chan struct{})
	rc.done = make(chan error, 1)
	rc.running = true

	exec := flaky.Retry(flaky.Constant(0))
	go func() {
		rc.done <- rc.handle.run(
			ctx,
			func(_ context.Context) error { <-rc.release; return nil },
			channelHandleConfig[*fakeConn, *fakeChannel]{
				conn: conn,
				exec: exec,
				setup: func(setupCtx context.Context, ch *fakeChannel) error {
					rc.mu.Lock()
					rc.curCh = ch
					rc.mu.Unlock()
					select {
					case err := <-rc.openGate:
						return err
					case <-setupCtx.Done():
						return setupCtx.Err()
					}
				},
			},
		)
	}()
	synctest.Wait()
}

func (rc *replayChan) acquireLease(t *testing.T) {
	t.Helper()
	a, err := rc.handle.acquire(t.Context(), true)
	if err != nil {
		t.Fatalf("replay acquireLease() = %v, want nil", err)
	}
	rc.leases = append(rc.leases, a)
	synctest.Wait()
}

func (rc *replayChan) releaseLease(t *testing.T) {
	t.Helper()
	if len(rc.leases) == 0 {
		t.Fatal("releaseLease with no active leases")
	}
	a := rc.leases[len(rc.leases)-1]
	rc.leases = rc.leases[:len(rc.leases)-1]
	a.rundown.Release()
	synctest.Wait()
}

func (rc *replayChan) startWaiter(ctx context.Context) {
	wctx, cancel := context.WithCancel(ctx)
	w := &replayWaiter{
		cancel: cancel,
		res:    make(chan waiterResult, 1),
	}
	go func() {
		a, err := rc.handle.acquire(wctx, false)
		w.res <- waiterResult{a: a, err: err}
	}()
	rc.waiters = append(rc.waiters, w)
	synctest.Wait()
}

func (rc *replayChan) cancelWaiter(t *testing.T) {
	t.Helper()
	if len(rc.waiters) == 0 {
		t.Fatal("cancelWaiter with no active waiters")
	}
	w := rc.waiters[len(rc.waiters)-1]
	rc.waiters = rc.waiters[:len(rc.waiters)-1]
	w.cancel()
	synctest.Wait()
	r := <-w.res
	if r.a != nil {
		r.a.rundown.Release()
	}
}

func (rc *replayChan) collectWaiterAcquire(t *testing.T) {
	t.Helper()
	if len(rc.waiters) == 0 {
		t.Fatal("waiterAcquire with no active waiters")
	}
	w := rc.waiters[0]
	rc.waiters = rc.waiters[1:]
	synctest.Wait()
	r := <-w.res
	w.cancel()
	if r.err != nil || r.a == nil {
		t.Fatalf("waiterAcquire result = (%v, %v), want active lease", r.a, r.err)
	}
	rc.leases = append(rc.leases, r.a)
}

func (rc *replayChan) releaseWokenWaiters() {
	rem := rc.waiters[:0]
	for _, w := range rc.waiters {
		select {
		case r := <-w.res:
			w.cancel()
			if r.a != nil {
				r.a.rundown.Release()
			}
		default:
			rem = append(rem, w)
		}
	}
	rc.waiters = rem
}

func (rc *replayChan) drainClosedWaiters(t *testing.T) {
	t.Helper()
	waiters := rc.waiters
	rc.waiters = nil
	for _, w := range waiters {
		r := <-w.res
		w.cancel()
		if r.a != nil {
			r.a.rundown.Release()
			t.Fatalf("waiter unexpectedly acquired lease during shutdown")
		}
		if !errors.Is(r.err, ErrClosed) {
			t.Fatalf("waiter on shutdown = %v, want ErrClosed", r.err)
		}
	}
}

func (rc *replayChan) stopGraceful() {
	select {
	case <-rc.release:
	default:
		close(rc.release)
	}
	synctest.Wait()
}

func (rc *replayChan) waitDone(t *testing.T) {
	t.Helper()
	synctest.Wait()
	if err := <-rc.done; err != nil {
		t.Fatalf("channel run() = %v, want nil", err)
	}
	rc.running = false
}

type replayHarness struct {
	conn        connCore[*fakeConn, *fakeChannel]
	dialGate    chan *fakeConn
	connRelease chan struct{}
	connDone    chan error
	connRunning bool
	curConn     *fakeConn
	chans       map[int]*replayChan
}

func newReplayHarness() *replayHarness {
	return &replayHarness{
		dialGate: make(chan *fakeConn, 1),
		chans:    map[int]*replayChan{1: {}, 2: {}},
	}
}

func (h *replayHarness) cleanup(t *testing.T) {
	t.Helper()
	for _, rc := range h.chans {
		for len(rc.waiters) > 0 {
			rc.cancelWaiter(t)
		}
		for len(rc.leases) > 0 {
			rc.releaseLease(t)
		}
		if rc.running {
			rc.stopGraceful()
			if err := <-rc.done; err != nil {
				t.Errorf("cleanup channel run() = %v", err)
			}
			rc.running = false
		}
	}
	if h.connRunning {
		select {
		case <-h.connRelease:
		default:
			close(h.connRelease)
		}
		synctest.Wait()
		if err := <-h.connDone; err != nil {
			t.Errorf("cleanup conn run() = %v", err)
		}
		h.connRunning = false
	}
}

func (h *replayHarness) step(t *testing.T, i int, frame itfAMQPFrame) {
	t.Helper()
	act := frame.Action
	want := frame.S

	switch act {
	case "doConnStart":
		h.startConn(t.Context())
	case "doConnDialOk":
		fc := newFakeConn()
		h.curConn = fc
		h.dialGate <- fc
		synctest.Wait()
	case "doConnDrop":
		h.curConn.drop(&amqp.Error{Code: 320, Reason: "drop"}, true)
		synctest.Wait()
		// If Go's eager waitEpoch already entered setup on the dropped
		// connection while Quint kept the channel in ChWaitingEpoch, unblock
		// that stale setup so Go returns to waitEpoch in lockstep with Quint.
		for id := 1; id <= 2; id++ {
			if want.Chans[itfInt(id)].Phase.Tag != "ChWaitingEpoch" {
				continue
			}
			rc := h.chans[id]
			rc.mu.Lock()
			stale := rc.curCh != nil && rc.curCh.IsClosed()
			rc.mu.Unlock()
			if stale {
				select {
				case rc.openGate <- amqp.ErrClosed:
					synctest.Wait()
				default:
				}
			}
		}
	case "doConnHandleNotifyClose":
		h.curConn.signalNotifyClose(&amqp.Error{Code: 320, Reason: "drop"})
		synctest.Wait()
	case "doConnBeginClose":
		close(h.connRelease)
		synctest.Wait()
	case "doConnFinishClose":
		if err := <-h.connDone; err != nil {
			t.Fatalf("step %d (%s): conn.run() = %v", i, act, err)
		}
		h.connRunning = false
	case "doChanStart":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].start(t.Context(), &h.conn)
	case "doChanOpenOk":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].openGate <- nil
		synctest.Wait()
	case "doChanOpenFailConnAlive":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].openGate <- errors.New("setup failed")
		synctest.Wait()
	case "doChanOpenFailConnDead":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].openGate <- amqp.ErrClosed
		synctest.Wait()
	case "doChanDrop":
		id := int(frame.Picks.ID.must(t))
		rc := h.chans[id]
		rc.mu.Lock()
		ch := rc.curCh
		rc.mu.Unlock()
		ch.drop(&amqp.Error{Code: 404, Reason: "not found"})
		synctest.Wait()
	case "doChanAcquireEpoch", "doChanBeginUnwind", "doChanFinishUnwind":
		synctest.Wait()
	case "doLeaseAcquire":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].acquireLease(t)
	case "doLeaseRelease":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].releaseLease(t)
	case "doWaiterStart":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].startWaiter(t.Context())
	case "doWaiterCancel":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].cancelWaiter(t)
	case "doWaiterAcquire":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].collectWaiterAcquire(t)
	case "doChanBeginGracefulStop":
		id := int(frame.Picks.ID.must(t))
		// Release any waiter that Go eagerly woke while ChActive before
		// Quint chose doChanBeginGracefulStop without doWaiterAcquire.
		h.chans[id].releaseWokenWaiters()
		h.chans[id].stopGraceful()
		h.chans[id].drainClosedWaiters(t)
	case "doChanFinishGracefulStop":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].waitDone(t)
	case "doChanStopWhileWaiting":
		id := int(frame.Picks.ID.must(t))
		h.chans[id].stopGraceful()
		h.chans[id].drainClosedWaiters(t)
		h.chans[id].waitDone(t)
	default:
		t.Fatalf("step %d: unknown action %q", i, act)
	}

	h.assertState(t, i, act, want)
}

func (h *replayHarness) startConn(ctx context.Context) {
	h.connRelease = make(chan struct{})
	h.connDone = make(chan error, 1)
	h.connRunning = true
	go func() {
		h.connDone <- h.conn.run(
			ctx,
			func(_ context.Context) error { <-h.connRelease; return nil },
			connConfig[*fakeConn, *fakeChannel]{
				connect: func(dialCtx context.Context) (*fakeConn, error) {
					select {
					case fc := <-h.dialGate:
						return fc, nil
					case <-dialCtx.Done():
						return nil, dialCtx.Err()
					}
				},
				exec: flaky.Retry(flaky.Constant(0)),
			},
		)
	}()
	synctest.Wait()
}

func (h *replayHarness) assertState(t *testing.T, step int, act string, want itfSysState) {
	t.Helper()

	h.conn.mu.Lock()
	gotPhase := h.conn.phase
	gotNextGen := h.conn.nextGen
	var gotCurGen uint64
	if h.conn.epoch != nil {
		gotCurGen = h.conn.epoch.gen
	}
	h.conn.mu.Unlock()

	if gotNextGen != uint64(want.NextGen) {
		t.Fatalf("step %d (%s): conn nextGen = %d, want %d", step, act, gotNextGen, want.NextGen)
	}
	if gotCurGen != uint64(want.CurGen) {
		t.Fatalf("step %d (%s): conn curGen = %d, want %d", step, act, gotCurGen, want.CurGen)
	}
	switch want.ConnPhase.Tag {
	case "CIdle":
		if gotPhase != connIdle {
			t.Fatalf("step %d (%s): conn phase = %v, want connIdle", step, act, gotPhase)
		}
	case "CRunning":
		if gotPhase != connRunning {
			t.Fatalf("step %d (%s): conn phase = %v, want connRunning", step, act, gotPhase)
		}
	case "CClosing":
		if !h.connRunning {
			t.Fatalf("step %d (%s): conn should still be closing", step, act)
		}
	}

	for id := 1; id <= 2; id++ {
		rc := h.chans[id]
		wc := want.Chans[itfInt(id)]

		// If a waiter was parked and Go already woke it upon ChActive before
		// Quint schedules doWaiterAcquire, account for the in-flight transfer.
		gotLeases := len(rc.leases)
		gotWaiters := len(rc.waiters)
		if gotLeases != int(wc.Leases) {
			t.Fatalf("step %d (%s): chan %d leases = %d, want %d", step, act, id, gotLeases, wc.Leases)
		}
		if gotWaiters != int(wc.Waiters) {
			t.Fatalf("step %d (%s): chan %d waiters = %d, want %d", step, act, id, gotWaiters, wc.Waiters)
		}

		// Behavioral fail-fast refinement probe matching Quint phase/chAlive.
		a, err := rc.handle.acquire(t.Context(), true)
		switch wc.Phase.Tag {
		case "ChIdle", "ChDraining":
			if !errors.Is(err, ErrClosed) {
				if a != nil {
					a.rundown.Release()
				}
				t.Fatalf("step %d (%s): chan %d (%s) fail-fast = %v, want ErrClosed", step, act, id, wc.Phase.Tag, err)
			}
		case "ChWaitingEpoch", "ChOpening", "ChUnwinding":
			if !errors.Is(err, ErrNotConnected) {
				if a != nil {
					a.rundown.Release()
				}
				t.Fatalf("step %d (%s): chan %d (%s) fail-fast = %v, want ErrNotConnected", step, act, id, wc.Phase.Tag, err)
			}
		case "ChActive":
			if wc.ChAlive {
				if err != nil {
					t.Fatalf("step %d (%s): chan %d (ChActive/alive) fail-fast = %v, want nil", step, act, id, err)
				}
				a.rundown.Release()
			} else if !errors.Is(err, ErrNotConnected) {
				if a != nil {
					a.rundown.Release()
				}
				t.Fatalf("step %d (%s): chan %d (ChActive/dead) fail-fast = %v, want ErrNotConnected", step, act, id, err)
			}
		}
	}
}

func TestQuintAMQPReplay(t *testing.T) {
	traces := loadITFTraces[itfAMQPFrame](t, "amqp*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(f itfAMQPFrame) string { return f.Action }, []string{
			"doConnStart", "doConnDialOk", "doConnDrop", "doConnHandleNotifyClose",
			"doConnBeginClose", "doConnFinishClose",
			"doChanStart", "doChanAcquireEpoch", "doChanOpenOk",
			"doChanOpenFailConnAlive", "doChanOpenFailConnDead",
			"doChanDrop", "doChanBeginUnwind", "doChanFinishUnwind",
			"doLeaseAcquire", "doLeaseRelease",
			"doWaiterStart", "doWaiterCancel", "doWaiterAcquire",
			"doChanBeginGracefulStop", "doChanFinishGracefulStop", "doChanStopWhileWaiting",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newReplayHarness()
				defer h.cleanup(t)
				for i := 1; i < len(tr.states); i++ {
					h.step(t, i, tr.states[i])
				}
			})
		})
	}
}
