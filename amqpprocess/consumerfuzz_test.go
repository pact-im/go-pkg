package amqpprocess

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Byte-stream encoding for FuzzConsumer:
//
//	bits 0..2: opcode (fuzzCons*)
//	bit  3:    concurrency selector (0 -> sequential, 1 -> concurrency=2)
const (
	fuzzConsOpMask   byte = 0x07
	fuzzConsConcBit  byte = 1 << 3
	fuzzConsMaxItems      = 6
)

const (
	fuzzConsDeliver byte = iota
	fuzzConsFinishWorker
	fuzzConsUnexpectedClose
	fuzzConsGracefulStop
	fuzzConsForcedStop
	fuzzConsStalledForcedStop
)

// FuzzConsumer drives [Consumer] with arbitrary delivery, worker completion,
// unexpected close, graceful shutdown, and forced shutdown sequences under
// [testing/synctest], verifying concurrency bounds and clean termination.
func FuzzConsumer(f *testing.F) {
	f.Add([]byte{fuzzConsDeliver, fuzzConsDeliver, fuzzConsGracefulStop, fuzzConsFinishWorker, fuzzConsFinishWorker})
	f.Add([]byte{fuzzConsDeliver | fuzzConsConcBit, fuzzConsUnexpectedClose, fuzzConsFinishWorker})
	f.Add([]byte{fuzzConsDeliver | fuzzConsConcBit, fuzzConsStalledForcedStop})
	f.Add([]byte{fuzzConsDeliver, fuzzConsForcedStop})
	f.Add([]byte{
		fuzzConsDeliver | fuzzConsConcBit,
		fuzzConsDeliver,
		fuzzConsDeliver,
		fuzzConsStalledForcedStop,
		fuzzConsFinishWorker,
		fuzzConsFinishWorker,
	})

	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) == 0 {
			return
		}
		conc := 1
		if ops[0]&fuzzConsConcBit != 0 {
			conc = 2
		}

		synctest.Test(t, func(t *testing.T) {
			ch := newFakeConsumerChannel(fuzzConsMaxItems)
			ack := &fakeAck{}
			workerStarted := make(chan chan struct{}, fuzzConsMaxItems)
			teardown := make(chan struct{})

			var (
				inFlight atomic.Int32
				mu       sync.Mutex
				workers  []chan struct{}
			)

			c := &Consumer{
				Channel:     ch,
				Queue:       "fuzz",
				Concurrency: conc,
				Handler: func(ctx context.Context, d amqp.Delivery) {
					if ctx.Err() != nil {
						t.Errorf("Handler started with canceled ctx: %v", ctx.Err())
					}
					if cur := inFlight.Add(1); int(cur) > conc {
						t.Errorf("inFlight %d exceeded Concurrency %d", cur, conc)
					}
					defer inFlight.Add(-1)

					rel := make(chan struct{})
					select {
					case workerStarted <- rel:
					case <-teardown:
						return
					}
					select {
					case <-rel:
						if ctx.Err() == nil {
							_ = d.Ack(false)
						}
					case <-teardown:
						if ctx.Err() == nil {
							_ = d.Ack(false)
						}
					case <-ctx.Done():
					}
				},
			}

			runCtx, cancelRun := context.WithCancel(t.Context())
			defer cancelRun()
			releaseCB := make(chan struct{})
			runDone := make(chan error, 1)
			go func() {
				runDone <- c.Run(runCtx, func(cbCtx context.Context) error {
					select {
					case <-releaseCB:
						return nil
					case <-cbCtx.Done():
						return runCtx.Err()
					}
				})
			}()
			synctest.Wait()

			var (
				delivered  int
				closedDel  bool
				cbReleased bool
				forced     bool
				cancelGate chan struct{}
			)
			drainStarted := func() {
				synctest.Wait()
				for {
					select {
					case rel := <-workerStarted:
						mu.Lock()
						workers = append(workers, rel)
						mu.Unlock()
					default:
						return
					}
				}
			}

			for _, b := range ops {
				switch b & fuzzConsOpMask {
				case fuzzConsDeliver:
					if !closedDel && !cbReleased && !forced && delivered < fuzzConsMaxItems {
						ch.deliveries <- amqp.Delivery{Acknowledger: ack}
						delivered++
						drainStarted()
					}
				case fuzzConsFinishWorker:
					mu.Lock()
					if len(workers) > 0 {
						rel := workers[0]
						workers = workers[1:]
						close(rel)
					}
					mu.Unlock()
					drainStarted()
				case fuzzConsUnexpectedClose:
					if !closedDel && !cbReleased && !forced {
						closedDel = true
						if ch.cancelCount.Add(1) == 1 {
							close(ch.deliveries)
						}
						synctest.Wait()
					}
				case fuzzConsGracefulStop:
					if !cbReleased && !forced {
						cbReleased = true
						closedDel = true
						close(releaseCB)
						synctest.Wait()
					}
				case fuzzConsForcedStop:
					if !forced {
						forced = true
						if cancelGate == nil {
							cancelGate = make(chan struct{})
							ch.cancelGate = cancelGate
						}
						if !cbReleased {
							cbReleased = true
							closedDel = true
							close(releaseCB)
							synctest.Wait()
						}
						cancelRun()
						synctest.Wait()
					}
				case fuzzConsStalledForcedStop:
					if !forced && !cbReleased && !closedDel {
						forced = true
						cancelGate = make(chan struct{})
						ch.cancelGate = cancelGate
						cbReleased = true
						close(releaseCB)
						synctest.Wait()
						cancelRun()
						synctest.Wait()
					}
				}
				if got := ack.acked.Load(); int(got) > delivered {
					t.Fatalf("acked %d > delivered %d", got, delivered)
				}
			}

			// Clean teardown: unblock all current and queued workers, trigger stop,
			// and verify Run exits.
			close(teardown)
			if !cbReleased {
				close(releaseCB)
			}
			if cancelGate != nil {
				close(cancelGate)
			}
			synctest.Wait()
			err := <-runDone
			if err != nil && !errors.Is(err, ErrConsumerClosed) && !errors.Is(err, context.Canceled) {
				t.Fatalf("unexpected Consumer.Run() error: %v", err)
			}
		})
	})
}
