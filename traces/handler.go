package traces

import "context"

// Handler receives finished span [Record] values from a [Tracer].
// Implementations must be safe for concurrent use.
//
// [Span.End] ignores any error returned by Handle; the error return is
// intended for direct callers, handler wrappers, and tests.
type Handler interface {
	// Handle processes a finished span record.
	Handle(ctx context.Context, rec Record) error
}

// HandlerFunc is a function that implements the [Handler] interface.
type HandlerFunc func(ctx context.Context, rec Record) error

// Handle implements the [Handler] interface.
func (f HandlerFunc) Handle(ctx context.Context, rec Record) error {
	return f(ctx, rec)
}

type discardHandler struct{}

func (*discardHandler) Handle(context.Context, Record) error {
	return nil
}

// DiscardHandler returns a [Handler] that discards all span records.
//
// Passing DiscardHandler() to [New] disables recording and sampling while
// preserving valid parent [SpanRef] values unchanged.
func DiscardHandler() Handler {
	return (*discardHandler)(nil)
}
