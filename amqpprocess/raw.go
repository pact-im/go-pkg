package amqpprocess

import (
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// rawChannel is the minimal channel lifecycle surface used by the internal
// state machine. [*amqp.Channel] satisfies it directly.
type rawChannel interface {
	Close() error
	IsClosed() bool
	NotifyClose(chan *amqp.Error) chan *amqp.Error
	NotifyReturn(chan amqp.Return) chan amqp.Return
}

// rawConn is the minimal connection lifecycle surface used by the internal
// state machine. [*amqp.Connection] satisfies rawConn[*amqp.Channel] directly.
type rawConn[Ch rawChannel] interface {
	Channel() (Ch, error)
	Close() error
	CloseDeadline(time.Time) error
	IsClosed() bool
	NotifyClose(chan *amqp.Error) chan *amqp.Error
	NotifyBlocked(chan amqp.Blocking) chan amqp.Blocking
}

var (
	_ rawChannel             = (*amqp.Channel)(nil)
	_ rawConn[*amqp.Channel] = (*amqp.Connection)(nil)
)
