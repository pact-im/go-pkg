package amqpprocess

import (
	"context"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ConfirmMode puts ch into publisher confirm mode. It can be used directly as
// [Channel.Setup].
func ConfirmMode(_ context.Context, ch *amqp.Channel) error {
	return ch.Confirm(false /* noWait */)
}
