package amqpprocess

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	goConsumerTraceSeeds = 20
	goConsumerTraceSteps = 30
)

type goConsumerState struct {
	DeliveriesOpen bool   `json:"deliveriesOpen"`
	Queued         itfInt `json:"queued"`
	DeliveredTotal itfInt `json:"deliveredTotal"`
	InFlight       itfInt `json:"inFlight"`
	Acked          itfInt `json:"acked"`
	Canceled       bool   `json:"canceled"`
	Forced         bool   `json:"forced"`
	RunCtxCanceled bool   `json:"runCtxCanceled"`
	LoopDone       bool   `json:"loopDone"`
	CBDone         bool   `json:"cbDone"`
	StopDone       bool   `json:"stopDone"`
	ResultErr      itfTag `json:"resultErr"`
}

type goConsumerFrame struct {
	Action string          `json:"mbt::actionTaken"`
	Picks  struct{}        `json:"mbt::nondetPicks"`
	S      goConsumerState `json:"consumerSmall::consumer::s"`
}

// TestRecordConsumerGoTraces drives the real [Consumer] implementation with
// deterministic randomized schedules under [testing/synctest] and writes ITF
// traces to [testing.T.ArtifactDir] for reverse validation by Lean's
// `tracecheck` (`Go → Lean`).
func TestRecordConsumerGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	for seed := range uint64(goConsumerTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0xC0FFEE))
				frames := recordConsumerRun(t, rng)
				writeITFTrace(t, dir, fmt.Sprintf("consumer_go%d.itf.json", seed), frames)
			})
		})
	}
}

func recordConsumerRun(t *testing.T, rng *rand.Rand) []goConsumerFrame {
	t.Helper()

	const maxConc = 2
	fc := newFakeConsumerChannel(8)
	closeDeliveries := func() {
		if fc.cancelCount.Add(1) == 1 {
			close(fc.deliveries)
		}
	}
	isDeliveriesOpen := func() bool {
		return fc.cancelCount.Load() == 0
	}

	var mu sync.Mutex
	var workers []chan struct{}
	var teardown chan struct{}
	var inFlight, acked, deliveredTotal atomic.Int64
	var cbDone, canceled, forced, runCtxCanceled, loopDone, stopDone bool
	var resultErr error

	h := Consumer{
		Channel:     fc,
		Queue:       "q",
		Concurrency: maxConc,
		Handler: func(ctx context.Context, _ amqp.Delivery) {
			if ctx.Err() != nil {
				t.Errorf("Handler started with canceled ctx: %v", ctx.Err())
			}
			inFlight.Add(1)
			defer inFlight.Add(-1)
			gate := make(chan struct{})
			mu.Lock()
			td := teardown
			workers = append(workers, gate)
			mu.Unlock()
			select {
			case <-gate:
				if ctx.Err() == nil {
					acked.Add(1)
				}
			case <-td:
			}
		},
	}

	releaseCB := make(chan struct{})
	runDone := make(chan error, 1)
	runCtx, runCancel := context.WithCancel(t.Context())
	defer runCancel()

	go func() {
		runDone <- h.Run(runCtx, func(_ context.Context) error {
			<-releaseCB
			return nil
		})
	}()
	synctest.Wait()

	defer func() {
		mu.Lock()
		if teardown == nil {
			teardown = make(chan struct{})
			close(teardown)
		}
		mu.Unlock()
		closeDeliveries()
		select {
		case <-releaseCB:
		default:
			close(releaseCB)
		}
		runCancel()
		if !loopDone {
			err := <-runDone
			_ = err
		}
	}()

	snapshot := func(act string) goConsumerFrame {
		open := isDeliveriesOpen()
		resTag := "ResNone"
		if loopDone {
			switch {
			case resultErr == nil:
				resTag = "ResNil"
			case errors.Is(resultErr, ErrConsumerClosed):
				resTag = "ResConsumerClosed"
			default:
				resTag = "ResCanceled"
			}
		}
		return goConsumerFrame{
			Action: act,
			S: goConsumerState{
				DeliveriesOpen: open,
				Queued:         itfInt(len(fc.deliveries)),
				DeliveredTotal: itfInt(deliveredTotal.Load()),
				InFlight:       itfInt(inFlight.Load()),
				Acked:          itfInt(acked.Load()),
				Canceled:       canceled,
				Forced:         forced,
				RunCtxCanceled: runCtxCanceled,
				LoopDone:       loopDone,
				CBDone:         cbDone,
				StopDone:       stopDone,
				ResultErr:      itfUnitTag(resTag),
			},
		}
	}

	frames := []goConsumerFrame{snapshot("init")}
	record := func(act string) {
		frames = append(frames, snapshot(act))
	}

	for range goConsumerTraceSteps {
		if stopDone {
			break
		}
		var choices []string
		open := isDeliveriesOpen()
		inf := inFlight.Load()
		q := len(fc.deliveries)

		if open && !loopDone && !runCtxCanceled && deliveredTotal.Load() < 3 {
			if inf < maxConc {
				choices = append(choices, "deliverAndStart")
			} else {
				choices = append(choices, "doDeliver")
			}
		}
		if inf > 0 && !runCtxCanceled {
			choices = append(choices, "doWorkerFinishAck")
		}
		if inf > 0 && runCtxCanceled {
			choices = append(choices, "doWorkerFinishCanceled")
		}
		if open && !cbDone {
			choices = append(choices, "doUnexpectedClose")
		}
		if !cbDone && !loopDone && !forced && (open || q > 0 || inf > 0) {
			choices = append(choices, "doBeginGracefulStop")
		}
		if !forced && !loopDone && !stopDone && (open || q > 0 || inf > 0) {
			choices = append(choices, "doBeginForcedStop")
		}
		if !loopDone && !open && q == 0 && inf == 0 && !runCtxCanceled {
			choices = append(choices, "doLoopExitNormal")
		}
		if !loopDone && runCtxCanceled && inf == 0 {
			choices = append(choices, "doLoopExitForced")
		}
		if !stopDone && loopDone {
			choices = append(choices, "doStopFinish")
		}
		if len(choices) == 0 {
			break
		}

		pick := choices[rng.IntN(len(choices))]
		switch pick {
		case "deliverAndStart":
			deliveredTotal.Add(1)
			pre := snapshot("doDeliver")
			pre.S.Queued++
			frames = append(frames, pre)
			fc.deliveries <- amqp.Delivery{}
			synctest.Wait()
			record("doWorkerStart")
		case "doDeliver":
			deliveredTotal.Add(1)
			fc.deliveries <- amqp.Delivery{}
			synctest.Wait()
			record("doDeliver")
		case "doWorkerFinishAck":
			mu.Lock()
			g := workers[0]
			workers = workers[1:]
			mu.Unlock()
			hadQueued := len(fc.deliveries) > 0
			if hadQueued {
				mid := snapshot("doWorkerFinishAck")
				mid.S.InFlight--
				mid.S.Acked++
				frames = append(frames, mid)
			}
			close(g)
			synctest.Wait()
			if hadQueued {
				record("doWorkerStart")
			} else {
				record("doWorkerFinishAck")
			}
		case "doWorkerFinishCanceled":
			mu.Lock()
			g := workers[0]
			workers = workers[1:]
			mu.Unlock()
			close(g)
			synctest.Wait()
			record("doWorkerFinishCanceled")
		case "doUnexpectedClose":
			closeDeliveries()
			synctest.Wait()
			record("doUnexpectedClose")
		case "doBeginGracefulStop":
			cbDone = true
			canceled = true
			close(releaseCB)
			synctest.Wait()
			record("doBeginGracefulStop")
		case "doBeginForcedStop":
			cbDone = true
			forced = true
			runCtxCanceled = true
			fc.cancelGate = make(chan struct{})
			defer close(fc.cancelGate)
			select {
			case <-releaseCB:
			default:
				close(releaseCB)
				synctest.Wait()
			}
			runCancel()
			synctest.Wait()
			record("doBeginForcedStop")
		case "doLoopExitNormal":
			select {
			case <-releaseCB:
			default:
				close(releaseCB)
			}
			resultErr = <-runDone
			loopDone = true
			record("doLoopExitNormal")
		case "doLoopExitForced":
			resultErr = <-runDone
			loopDone = true
			record("doLoopExitForced")
		case "doStopFinish":
			cbDone = true
			stopDone = true
			record("doStopFinish")
		}
	}
	return frames
}
