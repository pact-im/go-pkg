package main

import (
	"context"
	"errors"
	"log/slog"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/amqpprocess"
	"go.pact.im/x/flaky"
	"go.pact.im/x/process"
)

// ErrNack is returned when the broker negatively acknowledges a published
// message in publisher confirm mode.
var ErrNack = errors.New("broker nacked publish")

// Publisher publishes events over a supervised [amqpprocess.Channel] in
// publisher confirm mode. It implements [process.Runner].
type Publisher struct {
	ch *amqpprocess.Channel
}

// NewPublisher returns a Publisher attached to conn.
func NewPublisher(conn *amqpprocess.Connection, exec flaky.Executor) *Publisher {
	return &Publisher{
		ch: &amqpprocess.Channel{
			Connection: conn,
			Executor:   exec,
			Setup: func(ctx context.Context, ch *amqp.Channel) error {
				if err := amqpprocess.ConfirmMode(ctx, ch); err != nil {
					return err
				}
				return declareExchange(ch)
			},
			OnError: func(_ context.Context, err error) {
				slog.Warn("publisher channel error", "err", err)
			},
			OnReturn: func(_ context.Context, r amqp.Return) {
				slog.Warn("unroutable message returned",
					"exchange", r.Exchange,
					"routing_key", r.RoutingKey,
					"reply_code", r.ReplyCode,
					"reply_text", r.ReplyText,
				)
			},
		},
	}
}

// Run implements [process.Runner].
func (p *Publisher) Run(ctx context.Context, callback process.Callback) error {
	return p.ch.Run(ctx, callback)
}

// Publish publishes payload under key with publisher confirmation. It uses
// [amqpprocess.Channel.FailFast] so callers receive [amqpprocess.ErrNotConnected]
// immediately while reconnecting (use p.ch.Acquire(ctx) instead when waiting
// across brief reconnects is preferred).
func (p *Publisher) Publish(ctx context.Context, key string, payload []byte) error {
	lease, err := p.ch.FailFast().Acquire(ctx)
	if err != nil {
		return err
	}
	defer lease.Release()

	dc, err := lease.Channel().PublishWithDeferredConfirmWithContext(
		ctx,
		exchangeName,
		key,
		true,  // mandatory: triggers OnReturn if no queue is bound
		false, // immediate
		amqp.Publishing{
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Body:         payload,
		},
	)
	if err != nil {
		return err
	}
	acked, err := dc.WaitContext(ctx)
	if err != nil {
		return err
	}
	if !acked {
		return ErrNack
	}
	return nil
}

func declareExchange(ch *amqp.Channel) error {
	return ch.ExchangeDeclare(
		exchangeName,
		amqp.ExchangeTopic,
		true,  // durable
		false, // auto-deleted
		false, // internal
		false, // no-wait
		nil,   // args
	)
}
