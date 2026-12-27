package amqpprocess

import (
	"sync/atomic"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/process"
)

// activeChannel isolates lease tracking to a single channel epoch so leases
// that outlive a timed-out drain cannot interfere with a subsequent epoch.
//
// Callers acquire rundown under channelHandle.mu.RLock while active == a and
// close it under channelHandle.mu.Lock when clearing active, so
// rundown.Acquire cannot observe a closed rundown.
type activeChannel[Ch rawChannel] struct {
	ch      Ch
	rundown process.Rundown
}

// Lease holds an active reference to a [Channel]'s current [*amqp.Channel],
// preventing graceful shutdown from closing the channel until [Lease.Release]
// is called.
type Lease struct {
	a        *activeChannel[*amqp.Channel]
	released atomic.Bool
}

// Channel returns the leased [*amqp.Channel].
func (l *Lease) Channel() *amqp.Channel {
	return l.a.ch
}

// Release returns the lease so graceful shutdown can finish draining. Calling
// Release more than once is a no-op.
func (l *Lease) Release() {
	if l.released.CompareAndSwap(false, true) {
		l.a.rundown.Release()
	}
}
