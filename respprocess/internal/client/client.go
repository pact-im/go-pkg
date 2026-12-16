// Package client provides a generic [process.Runner] lifecycle wrapper for
// client handles.
package client

import (
	"context"
	"sync/atomic"

	"go.pact.im/x/process"
)

var _ process.Runner = (*Client[any])(nil)

// Client manages the runtime lifecycle of a client handle of type C.
// It implements [process.Runner].
type Client[C any] struct {
	// Open constructs the underlying client handle when Run starts.
	Open func(context.Context) (C, error)

	// Close closes the underlying client handle when Run stops.
	Close func(C)

	pointer atomic.Pointer[C]
}

// Handle returns the underlying client handle, or the zero value of C if the
// client is not currently running.
func (c *Client[C]) Handle() C {
	p := c.pointer.Load()
	if p == nil {
		var zero C
		return zero
	}
	return *p
}

// Run implements the [process.Runner] interface.
func (c *Client[C]) Run(ctx context.Context, callback process.Callback) error {
	h, err := c.Open(ctx)
	if err != nil {
		return err
	}

	ptr := &h
	c.pointer.Store(ptr)

	callbackErr := callback(ctx)

	c.pointer.CompareAndSwap(ptr, nil)

	c.Close(h)

	return callbackErr
}
