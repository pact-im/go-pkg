package amqpprocess

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"
)

type itfConsumerState struct {
	DeliveriesOpen bool   `json:"deliveriesOpen"`
	Queued         itfInt `json:"queued"`
	DeliveredTotal itfInt `json:"deliveredTotal"`
	InFlight       itfInt `json:"inFlight"`
	Acked          itfInt `json:"acked"`
	Canceled       bool   `json:"canceled"`
	Forced         bool   `json:"forced"`
	LoopDone       bool   `json:"loopDone"`
	StopDone       bool   `json:"stopDone"`
	ResultErr      itfTag `json:"resultErr"`
}

type itfConsumerFrame struct {
	Action string           `json:"mbt::actionTaken"`
	S      itfConsumerState `json:"consumerSmall::consumer::s"`
}

type consumerReplayHarness struct {
	ch            *fakeConsumerChannel
	ack           *fakeAck
	workerStarted chan chan struct{}
	cancelRun     context.CancelFunc
	releaseCB     chan struct{}
	runDone       chan error

	mu         sync.Mutex
	workers    []chan struct{}
	finished   bool
	cbReleased bool
	cancelGate chan struct{}
}

func startConsumerReplay(t *testing.T) *consumerReplayHarness {
	t.Helper()
	runCtx, cancelRun := context.WithCancel(t.Context())
	h := &consumerReplayHarness{
		ch:            newFakeConsumerChannel(4),
		ack:           &fakeAck{},
		workerStarted: make(chan chan struct{}, 4),
		cancelRun:     cancelRun,
		releaseCB:     make(chan struct{}),
		runDone:       make(chan error, 1),
	}

	c := &Consumer{
		Channel:     h.ch,
		Queue:       "q",
		Concurrency: 2,
		Handler: func(hctx context.Context, d amqp.Delivery) {
			if hctx.Err() != nil {
				t.Errorf("Handler started with canceled ctx: %v", hctx.Err())
			}
			rel := make(chan struct{})
			h.workerStarted <- rel
			select {
			case <-rel:
				if hctx.Err() == nil {
					_ = d.Ack(false)
				}
			case <-hctx.Done():
			}
		},
	}

	go func() {
		h.runDone <- c.Run(runCtx, func(cbCtx context.Context) error {
			select {
			case <-h.releaseCB:
				return nil
			case <-cbCtx.Done():
				return runCtx.Err()
			}
		})
	}()
	synctest.Wait()
	return h
}

func (h *consumerReplayHarness) releaseAllWorkers() {
	h.mu.Lock()
	for _, rel := range h.workers {
		close(rel)
	}
	h.workers = nil
	h.mu.Unlock()
}

func (h *consumerReplayHarness) drainStarted() {
	synctest.Wait()
	for {
		select {
		case rel := <-h.workerStarted:
			h.mu.Lock()
			h.workers = append(h.workers, rel)
			h.mu.Unlock()
		default:
			return
		}
	}
}

func (h *consumerReplayHarness) cleanup(t *testing.T) {
	t.Helper()
	if h.cancelGate != nil {
		close(h.cancelGate)
	}
	h.releaseAllWorkers()
	if !h.cbReleased {
		close(h.releaseCB)
		h.cbReleased = true
	}
	h.cancelRun()
	if !h.finished {
		synctest.Wait()
		if err := <-h.runDone; err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, ErrConsumerClosed) {
			t.Errorf("cleanup Consumer.Run() = %v", err)
		}
	}
}

func (h *consumerReplayHarness) step(t *testing.T, i int, frame itfConsumerFrame) {
	t.Helper()
	act := frame.Action
	want := frame.S

	switch act {
	case "doDeliver":
		h.ch.deliveries <- amqp.Delivery{Acknowledger: h.ack}
		h.drainStarted()
	case "doWorkerStart":
		h.drainStarted()
	case "doWorkerFinishAck":
		h.mu.Lock()
		if len(h.workers) > 0 {
			rel := h.workers[0]
			h.workers = h.workers[1:]
			close(rel)
		}
		h.mu.Unlock()
		h.drainStarted()
	case "doWorkerFinishCanceled", "doLoopExitNormal", "doLoopExitForced":
		synctest.Wait()
	case "doUnexpectedClose":
		if h.ch.cancelCount.Add(1) == 1 {
			close(h.ch.deliveries)
		}
		synctest.Wait()
	case "doBeginGracefulStop":
		if !h.cbReleased {
			close(h.releaseCB)
			h.cbReleased = true
		}
		synctest.Wait()
	case "doBeginForcedStop":
		if h.cancelGate == nil {
			h.cancelGate = make(chan struct{})
			h.ch.cancelGate = h.cancelGate
		}
		if !h.cbReleased {
			close(h.releaseCB)
			h.cbReleased = true
			synctest.Wait()
		}
		h.cancelRun()
		synctest.Wait()
	case "doStopFinish":
		h.releaseAllWorkers()
		synctest.Wait()
		gotErr := <-h.runDone
		h.finished = true
		h.assertResult(t, i, gotErr, want)
	default:
		t.Fatalf("step %d: unknown action %q", i, act)
	}

	// Per-step safety refinement checks.
	if got := h.ack.acked.Load(); got > int32(want.DeliveredTotal) {
		t.Fatalf("step %d (%s): acked %d > deliveredTotal %d", i, act, got, want.DeliveredTotal)
	}
	if !want.Forced && !want.LoopDone {
		h.mu.Lock()
		gotPending := len(h.workers) + len(h.ch.deliveries)
		h.mu.Unlock()
		if wantPending := int(want.InFlight + want.Queued); gotPending != wantPending {
			t.Fatalf("step %d (%s): inFlight+queued = %d, want %d", i, act, gotPending, wantPending)
		}
	}
	if !want.Forced && want.StopDone && h.ack.acked.Load() != int32(want.Acked) {
		t.Fatalf("step %d (%s): acked = %d, want %d", i, act, h.ack.acked.Load(), want.Acked)
	}
}

func (h *consumerReplayHarness) assertResult(t *testing.T, step int, gotErr error, want itfConsumerState) {
	t.Helper()
	switch want.ResultErr.Tag {
	case "ResNil":
		if gotErr != nil {
			t.Fatalf("step %d: Run() = %v, want nil", step, gotErr)
		}
		if h.ack.acked.Load() != int32(want.Acked) {
			t.Fatalf("step %d: acked = %d, want %d", step, h.ack.acked.Load(), want.Acked)
		}
	case "ResConsumerClosed":
		if !errors.Is(gotErr, ErrConsumerClosed) {
			t.Fatalf("step %d: Run() = %v, want ErrConsumerClosed", step, gotErr)
		}
	case "ResCanceled":
		if !errors.Is(gotErr, context.Canceled) {
			t.Fatalf("step %d: Run() = %v, want context.Canceled", step, gotErr)
		}
	}
}

func TestQuintConsumerReplay(t *testing.T) {
	traces := loadITFTraces[itfConsumerFrame](t, "consumer*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(f itfConsumerFrame) string { return f.Action }, []string{
			"doDeliver", "doWorkerStart", "doWorkerFinishAck", "doWorkerFinishCanceled",
			"doUnexpectedClose", "doBeginGracefulStop", "doBeginForcedStop",
			"doLoopExitNormal", "doLoopExitForced", "doStopFinish",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := startConsumerReplay(t)
				defer h.cleanup(t)
				for i := 1; i < len(tr.states); i++ {
					h.step(t, i, tr.states[i])
				}
			})
		})
	}
}
