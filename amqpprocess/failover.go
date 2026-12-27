package amqpprocess

import (
	"context"
	"errors"
	"sync/atomic"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Failover is a [Connector] that tries each entry in Connectors in rotating
// round-robin order within a single [Failover.Connect] call until one succeeds
// or all fail.
//
// Each Connect call advances the starting index so reconnects do not retry a
// failed node first and connections distribute across cluster nodes. When every
// connector fails, Connect returns their joined errors so [Connection.Executor]
// applies backoff only when the entire cluster is unreachable.
//
// Connectors must be non-empty and must not be modified while Connect is
// active.
type Failover struct {
	// Connectors lists the candidate AMQP connectors to try.
	Connectors []Connector

	next atomic.Uint64
}

// Connect implements [Connector].
func (f *Failover) Connect(ctx context.Context) (*amqp.Connection, error) {
	n := len(f.Connectors)
	if n == 0 {
		panic("amqpprocess: empty Failover.Connectors")
	}

	start := int((f.next.Add(1) - 1) % uint64(n))
	errs := make([]error, 0, n)
	for i := range n {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, err := f.Connectors[(start+i)%n].Connect(ctx)
		if err == nil {
			return conn, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}
