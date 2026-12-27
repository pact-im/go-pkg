package main

import (
	"context"
	"log/slog"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/amqpprocess"
	"go.pact.im/x/flaky"
	"go.pact.im/x/process"
)

const (
	consumerPrefetch    = 16
	consumerConcurrency = 4
)

// Event represents a consumed AMQP message stored in [EventLog].
type Event struct {
	RoutingKey string `json:"routing_key"`
	Payload    string `json:"payload"`
}

// EventLog records consumed events in memory for inspection over HTTP.
type EventLog struct {
	mu     sync.RWMutex
	events []Event
}

// Append appends e to the log.
func (l *EventLog) Append(e Event) {
	l.mu.Lock()
	l.events = append(l.events, e)
	l.mu.Unlock()
}

// Snapshot returns a copy of all recorded events.
func (l *EventLog) Snapshot() []Event {
	l.mu.RLock()
	out := make([]Event, len(l.events))
	copy(out, l.events)
	l.mu.RUnlock()
	return out
}

// NewConsumerSession returns an [amqpprocess.Session] that declares the worker
// queue, binds it to the events exchange, and consumes deliveries into log.
func NewConsumerSession(
	conn *amqpprocess.Connection,
	exec flaky.Executor,
	log *EventLog,
) *amqpprocess.Session {
	return &amqpprocess.Session{
		Connection: conn,
		Executor:   exec,
		OnError: func(_ context.Context, err error) {
			slog.Warn("consumer session error", "err", err)
		},
		Build: func(_ context.Context, ch *amqp.Channel) (process.Runner, error) {
			if err := setupConsumerChannel(ch); err != nil {
				return nil, err
			}
			return &amqpprocess.Consumer{
				Channel:     ch,
				Queue:       queueName,
				Concurrency: consumerConcurrency,
				Handler: func(_ context.Context, d amqp.Delivery) {
					handleDelivery(log, d)
				},
			}, nil
		},
	}
}

func handleDelivery(log *EventLog, d amqp.Delivery) {
	log.Append(Event{
		RoutingKey: d.RoutingKey,
		Payload:    string(d.Body),
	})
	if err := d.Ack(false /* multiple */); err != nil {
		slog.Warn("ack failed", "err", err)
	}
}

func setupConsumerChannel(ch *amqp.Channel) error {
	if err := ch.Qos(
		consumerPrefetch,
		0,     // prefetchSize (unlimited)
		false, // global (per-consumer)
	); err != nil {
		return err
	}
	if err := declareExchange(ch); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(
		queueName,
		true,  // durable
		false, // auto-delete
		false, // exclusive
		false, // no-wait
		nil,   // args
	); err != nil {
		return err
	}
	return ch.QueueBind(
		queueName,
		routingKey,
		exchangeName,
		false, // no-wait
		nil,   // args
	)
}
