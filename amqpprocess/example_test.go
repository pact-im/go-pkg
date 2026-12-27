package amqpprocess_test

import (
	"context"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/flaky"
	"go.pact.im/x/process"

	"go.pact.im/x/amqpprocess"
)

func Example() {
	conn := &amqpprocess.Connection{
		Connector: &amqpprocess.Dialer{
			Address: "amqp://guest:guest@[::1]:5672/",
		},
		Executor: flaky.Once(),
	}

	pubCh := &amqpprocess.Channel{
		Connection: conn,
		Setup:      amqpprocess.ConfirmMode,
	}

	eventsSub := &amqpprocess.Session{
		Connection: conn,
		Build: func(_ context.Context, ch *amqp.Channel) (process.Runner, error) {
			return &amqpprocess.Consumer{
				Channel:     ch,
				Queue:       "events",
				Concurrency: 8,
				Handler: func(_ context.Context, d amqp.Delivery) {
					_ = d.Ack(false)
				},
			}, nil
		},
	}

	// Start Connection, then run publisher and consumer channels concurrently
	// without blocking startup on broker availability. On graceful shutdown,
	// channels drain and close before Connection closes.
	_ = process.Chain(
		conn,
		process.Parallel(pubCh, eventsSub),
	)
}
