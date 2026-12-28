package amqpprocess

import (
	"cmp"
	"context"
	"sync"
	"sync/atomic"
	"uuid"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/process"
)

// ConsumerChannel is the subset of [*amqp.Channel] required by [Consumer].
// [*amqp.Channel] satisfies it directly.
type ConsumerChannel interface {
	Consume(
		queue, consumer string,
		autoAck, exclusive, noLocal, noWait bool,
		args amqp.Table,
	) (<-chan amqp.Delivery, error)
	Cancel(consumer string, noWait bool) error
}

var _ ConsumerChannel = (*amqp.Channel)(nil)

// Consumer is a [process.Runner] that consumes deliveries from a single AMQP
// channel epoch.
//
// On graceful shutdown, Consumer cancels its subscription via
// [ConsumerChannel.Cancel] and waits for all in-flight Handler calls to return
// without canceling their context, so acknowledgements can complete while the
// channel is still open. On forced shutdown, the handler context is canceled
// and the delivery loop exits once Cancel returns (when supervised by
// [Connection] and [Session], forced shutdown aborts the connection via
// CloseDeadline so an in-flight Cancel unblocks promptly). If the delivery
// channel closes unexpectedly, Run returns [ErrConsumerClosed].
//
// Fields must not be modified while [Consumer.Run] is active.
type Consumer struct {
	// Channel is the AMQP channel for this consumer epoch. It must be non-nil.
	Channel ConsumerChannel

	// Queue is the AMQP queue name to consume from.
	Queue string

	// Tag is the AMQP consumer tag. If empty, a unique UUIDv7 tag is generated
	// so graceful shutdown can always cancel the subscription explicitly.
	Tag string

	// Concurrency bounds the number of concurrent Handler calls. Values <= 1
	// process deliveries sequentially in the delivery loop.
	Concurrency int

	// AutoAck, Exclusive, NoLocal, NoWait, and Args are forwarded directly to
	// Consume.
	AutoAck   bool
	Exclusive bool
	NoLocal   bool
	NoWait    bool
	Args      amqp.Table

	// Handler processes each received delivery. It must be non-nil.
	Handler func(ctx context.Context, d amqp.Delivery)
}

// Run implements [process.Runner].
func (c *Consumer) Run(ctx context.Context, callback process.Callback) error {
	if c.Channel == nil {
		panic("amqpprocess: nil Consumer.Channel")
	}
	if c.Handler == nil {
		panic("amqpprocess: nil Consumer.Handler")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	tag := c.Tag
	if tag == "" {
		tag = uuid.NewV7().String()
	}

	deliveries, err := c.Channel.Consume(
		c.Queue,
		tag,
		c.AutoAck,
		c.Exclusive,
		c.NoLocal,
		c.NoWait,
		c.Args,
	)
	if err != nil {
		return err
	}

	var canceled atomic.Bool
	loopDone := make(chan struct{})
	return process.Leaf(
		func(runCtx context.Context) error {
			defer close(loopDone)
			if err := c.consumeLoop(runCtx, deliveries); err != nil {
				return err
			}
			if canceled.Load() {
				return nil
			}
			return ErrConsumerClosed
		},
		func(stopCtx context.Context) error {
			return c.stop(stopCtx, tag, &canceled, loopDone)
		},
	).Run(ctx, callback)
}

func (c *Consumer) stop(
	ctx context.Context,
	tag string,
	canceled *atomic.Bool,
	loopDone <-chan struct{},
) error {
	// If consumeLoop already exited (e.g. unexpected delivery close),
	// avoid sending a redundant Cancel.
	select {
	case <-loopDone:
		return nil
	default:
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	canceled.Store(true)
	cancelErr := c.Channel.Cancel(tag, false /* noWait */)
	if err := ctx.Err(); err != nil {
		return err
	}

	// Wait for consumeLoop and all in-flight handlers to finish before
	// returning so process.Leaf keeps runCtx alive during graceful drain.
	select {
	case <-loopDone:
		return cancelErr
	case <-ctx.Done():
		return cmp.Or(cancelErr, ctx.Err())
	}
}

func (c *Consumer) consumeLoop(ctx context.Context, deliveries <-chan amqp.Delivery) error {
	if c.Concurrency <= 1 {
		return c.consumeSequential(ctx, deliveries)
	}
	return c.consumeConcurrent(ctx, deliveries)
}

func (c *Consumer) consumeSequential(ctx context.Context, deliveries <-chan amqp.Delivery) error {
	for {
		d, ok, err := nextDelivery(ctx, deliveries)
		if !ok || err != nil {
			return err
		}
		c.Handler(ctx, d)
	}
}

func (c *Consumer) consumeConcurrent(ctx context.Context, deliveries <-chan amqp.Delivery) error {
	sem := make(chan struct{}, c.Concurrency)
	var wg sync.WaitGroup
	defer wg.Wait()

	for {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
		d, ok, err := nextDelivery(ctx, deliveries)
		if !ok || err != nil {
			<-sem
			return err
		}
		wg.Go(func() {
			defer func() { <-sem }()
			c.Handler(ctx, d)
		})
	}
}

func nextDelivery(ctx context.Context, deliveries <-chan amqp.Delivery) (amqp.Delivery, bool, error) {
	if err := ctx.Err(); err != nil {
		return amqp.Delivery{}, false, err
	}
	select {
	case d, ok := <-deliveries:
		return d, ok, nil
	case <-ctx.Done():
		return amqp.Delivery{}, false, ctx.Err()
	}
}
