package amqpprocess

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestConsumerSequentialGracefulCancelAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newFakeConsumerChannel(2)
		ack := &fakeAck{}

		inHandler := make(chan struct{})
		releaseHandler := make(chan struct{})

		c := &Consumer{
			Channel: ch,
			Queue:   "events",
			Handler: func(ctx context.Context, d amqp.Delivery) {
				close(inHandler)
				<-releaseHandler
				if ctx.Err() != nil {
					t.Errorf("handler ctx canceled during graceful shutdown: %v", ctx.Err())
				}
				_ = d.Ack(false)
			},
		}

		releaseCB := make(chan struct{})
		runDone := make(chan error, 1)
		go func() {
			runDone <- c.Run(t.Context(), func(_ context.Context) error {
				<-releaseCB
				return nil
			})
		}()
		synctest.Wait()

		ch.deliveries <- amqp.Delivery{Body: []byte("m1"), Acknowledger: ack}
		<-inHandler

		// Initiate graceful shutdown while handler is still in flight.
		close(releaseCB)
		synctest.Wait()

		if ch.cancelCount.Load() != 1 {
			t.Fatalf("Cancel count = %d, want 1", ch.cancelCount.Load())
		}
		if ch.consumeTag == "" || ch.consumeTag != ch.canceledTag {
			t.Fatalf("consumeTag=%q canceledTag=%q, want matching non-empty tag", ch.consumeTag, ch.canceledTag)
		}

		close(releaseHandler)
		if err := <-runDone; err != nil {
			t.Fatalf("Consumer.Run() = %v, want nil", err)
		}
		if ack.acked.Load() != 1 {
			t.Fatalf("acked = %d, want 1", ack.acked.Load())
		}
	})
}

func TestConsumerConcurrentBoundedAndGracefulDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newFakeConsumerChannel(4)
		ack := &fakeAck{}

		var (
			inFlight atomic.Int32
			maxSeen  atomic.Int32
			started  = make(chan struct{}, 4)
			release  = make(chan struct{})
		)

		c := &Consumer{
			Channel:     ch,
			Queue:       "jobs",
			Tag:         "custom-tag",
			Concurrency: 2,
			Handler: func(_ context.Context, d amqp.Delivery) {
				cur := inFlight.Add(1)
				for {
					prev := maxSeen.Load()
					if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
						break
					}
				}
				started <- struct{}{}
				<-release
				inFlight.Add(-1)
				_ = d.Ack(false)
			},
		}

		releaseCB := make(chan struct{})
		runDone := make(chan error, 1)
		go func() {
			runDone <- c.Run(t.Context(), func(_ context.Context) error {
				<-releaseCB
				return nil
			})
		}()
		synctest.Wait()

		for range 4 {
			ch.deliveries <- amqp.Delivery{Acknowledger: ack}
		}
		<-started
		<-started
		synctest.Wait()

		if maxSeen.Load() != 2 {
			t.Fatalf("max concurrent handlers = %d, want 2", maxSeen.Load())
		}

		close(releaseCB)
		synctest.Wait()
		close(release)

		if err := <-runDone; err != nil {
			t.Fatalf("Consumer.Run() = %v, want nil", err)
		}
		if ack.acked.Load() != 4 {
			t.Fatalf("acked = %d, want 4", ack.acked.Load())
		}
	})
}

func TestConsumerUnexpectedCloseReturnsErrConsumerClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newFakeConsumerChannel(0)
		c := &Consumer{
			Channel: ch,
			Queue:   "events",
			Handler: func(context.Context, amqp.Delivery) {},
		}

		err := c.Run(t.Context(), func(ctx context.Context) error {
			close(ch.deliveries)
			<-ctx.Done()
			return nil
		})
		if !errors.Is(err, ErrConsumerClosed) {
			t.Fatalf("Consumer.Run() = %v, want ErrConsumerClosed", err)
		}
	})
}

func TestConsumerForcedShutdownCancelsSemaphoreWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ch := newFakeConsumerChannel(2)
		var started atomic.Int32
		allStarted := make(chan struct{})

		c := &Consumer{
			Channel:     ch,
			Queue:       "jobs",
			Concurrency: 2,
			Handler: func(ctx context.Context, _ amqp.Delivery) {
				if started.Add(1) == 2 {
					close(allStarted)
				}
				<-ctx.Done()
			},
		}

		ctx, cancel := context.WithCancel(t.Context())
		runDone := make(chan error, 1)
		go func() {
			runDone <- c.Run(ctx, func(cbCtx context.Context) error {
				<-cbCtx.Done()
				return cbCtx.Err()
			})
		}()
		synctest.Wait()

		ch.deliveries <- amqp.Delivery{}
		ch.deliveries <- amqp.Delivery{}
		<-allStarted
		ch.deliveries <- amqp.Delivery{} // blocks on semaphore
		synctest.Wait()

		cancel()
		if err := <-runDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("Consumer.Run() = %v, want context.Canceled", err)
		}
	})
}

func TestConsumerForcedShutdownUnblocksStalledCancel(t *testing.T) {
	for _, tc := range []struct {
		name        string
		concurrency int
	}{
		{name: "Sequential", concurrency: 1},
		{name: "Concurrent", concurrency: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ch := newFakeConsumerChannel(1)
				ch.cancelGate = make(chan struct{})
				ch.cancelErr = amqp.ErrClosed

				c := &Consumer{
					Channel:     ch,
					Queue:       "stalled",
					Concurrency: tc.concurrency,
					Handler:     func(context.Context, amqp.Delivery) {},
				}

				ctx, cancel := context.WithCancel(t.Context())
				releaseCB := make(chan struct{})
				runDone := make(chan error, 1)
				go func() {
					runDone <- c.Run(ctx, func(_ context.Context) error {
						<-releaseCB
						return nil
					})
				}()
				synctest.Wait()

				// Start graceful shutdown so Cancel blocks on cancelGate, then
				// cancel ctx and unblock Cancel (modeling Connection.CloseDeadline
				// tearing down the channel while deliveries remains open).
				close(releaseCB)
				synctest.Wait()

				cancel()
				close(ch.cancelGate)
				if err := <-runDone; !errors.Is(err, context.Canceled) {
					t.Fatalf("Consumer.Run() = %v, want context.Canceled", err)
				}
			})
		})
	}
}

func TestConsumerErrorsAndPanics(t *testing.T) {
	t.Run("CanceledContext", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		c := &Consumer{
			Channel: newFakeConsumerChannel(0),
			Queue:   "events",
			Handler: func(context.Context, amqp.Delivery) {},
		}
		if err := c.Run(ctx, func(context.Context) error { return nil }); !errors.Is(err, context.Canceled) {
			t.Fatalf("Consumer.Run(canceled) = %v, want context.Canceled", err)
		}
	})
	t.Run("ConsumeError", func(t *testing.T) {
		wantErr := errors.New("queue not found")
		ch := newFakeConsumerChannel(0)
		ch.consumeErr = wantErr

		c := &Consumer{
			Channel: ch,
			Queue:   "missing",
			Handler: func(context.Context, amqp.Delivery) {},
		}
		if err := c.Run(t.Context(), func(context.Context) error { return nil }); !errors.Is(err, wantErr) {
			t.Fatalf("Consumer.Run() = %v, want %v", err, wantErr)
		}
	})
	t.Run("NilChannel", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic")
			}
		}()
		c := &Consumer{Handler: func(context.Context, amqp.Delivery) {}}
		_ = c.Run(t.Context(), func(context.Context) error { return nil })
	})
	t.Run("NilHandler", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic")
			}
		}()
		c := &Consumer{Channel: newFakeConsumerChannel(0)}
		_ = c.Run(t.Context(), func(context.Context) error { return nil })
	})
}

func TestConsumerForcedStopDoesNotDispatchBuffered(t *testing.T) {
	for _, conc := range []int{1, 2} {
		t.Run(fmt.Sprintf("Concurrency%d", conc), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ch := newFakeConsumerChannel(conc + 3)
				var started atomic.Int32
				release := make(chan struct{})

				c := &Consumer{
					Channel:     ch,
					Queue:       "events",
					Concurrency: conc,
					Handler: func(ctx context.Context, _ amqp.Delivery) {
						if ctx.Err() != nil {
							t.Errorf("Handler started with canceled ctx: %v", ctx.Err())
						}
						started.Add(1)
						<-release
					},
				}

				ctx, cancel := context.WithCancel(t.Context())
				releaseCB := make(chan struct{})
				runDone := make(chan error, 1)
				go func() {
					runDone <- c.Run(ctx, func(_ context.Context) error {
						<-releaseCB
						return nil
					})
				}()
				synctest.Wait()

				// Saturate all concurrency slots and buffer extra deliveries.
				for range conc + 2 {
					ch.deliveries <- amqp.Delivery{}
				}
				synctest.Wait()
				if got := int(started.Load()); got != conc {
					t.Fatalf("started = %d, want %d", got, conc)
				}

				// Cancel ctx (forced stop), then release blocked handlers.
				cancel()
				close(releaseCB)
				close(release)
				synctest.Wait()

				if err := <-runDone; !errors.Is(err, context.Canceled) {
					t.Fatalf("Consumer.Run() = %v, want context.Canceled", err)
				}
				if got := int(started.Load()); got != conc {
					t.Fatalf("started after forced stop = %d, want %d (no buffered dispatches)", got, conc)
				}
			})
		})
	}
}

func TestConsumerStopWithAlreadyCanceledContext(t *testing.T) {
	ch := newFakeConsumerChannel(0)
	c := &Consumer{Channel: ch}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	var canceled atomic.Bool
	loopDone := make(chan struct{})
	if err := c.stop(canceledCtx, "tag", &canceled, loopDone); !errors.Is(err, context.Canceled) {
		t.Fatalf("stop(canceledCtx) = %v, want context.Canceled", err)
	}
	if got := ch.cancelCount.Load(); got != 0 {
		t.Fatalf("Channel.Cancel called %d times on canceled stopCtx, want 0", got)
	}
}
