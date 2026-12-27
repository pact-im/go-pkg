package amqpprocess

import (
	"cmp"
	"context"
	"errors"
)

var (
	// ErrClosed is returned when an operation is attempted on a [Connection],
	// [Channel], or [Session] that is not running or is shutting down.
	ErrClosed = errors.New("amqpprocess: closed")

	// ErrNotConnected is returned by fail-fast operations
	// ([ConnHandle.Channel], [ChannelHandle.Acquire]) when no live connection
	// or channel is currently established.
	ErrNotConnected = errors.New("amqpprocess: not connected")

	// ErrConsumerClosed is returned by [Consumer.Run] when the delivery channel
	// closes unexpectedly (for example on server cancel or channel drop) rather
	// than after a graceful shutdown cancel.
	ErrConsumerClosed = errors.New("amqpprocess: consumer closed")

	errAlreadyRunning = errors.New("amqpprocess: already running")
)

// pickRunError resolves the combined error from a callback and a background
// manager loop: if the manager exited fatally and canceled cbCtx while the
// parent ctx remained active, the manager's error takes precedence over the
// induced context.Canceled.
func pickRunError(parentCtx context.Context, cbErr, mgrErr error) error {
	if mgrErr != nil && (cbErr == nil || (errors.Is(cbErr, context.Canceled) && parentCtx.Err() == nil)) {
		return mgrErr
	}
	return cmp.Or(cbErr, mgrErr)
}

// nonCanceledErr returns nil when ctx is already canceled (expected shutdown),
// otherwise returns err unchanged.
func nonCanceledErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	return err
}
