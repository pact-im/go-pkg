// Package valkeyprocess provides a [process.Runner] wrapper for [valkey.Client].
package valkeyprocess

import (
	"context"

	"github.com/valkey-io/valkey-go"

	"go.pact.im/x/process"

	"go.pact.im/x/respprocess/internal/client"
	"go.pact.im/x/respprocess/internal/startup"
)

var _ process.Runner = (*Client)(nil)

// Client wraps [valkey.Client] to delay client setup to application runtime.
type Client struct {
	client client.Client[valkey.Client]
}

// New returns a [*Client] that constructs a [valkey.Client] from option when
// [Client.Run] starts.
func New(option valkey.ClientOption) *Client {
	return &Client{
		client: client.Client[valkey.Client]{
			Open: func(ctx context.Context) (valkey.Client, error) {
				opt := option
				wrapped, disarm := startup.Dial(ctx, opt.DialCtxFn, opt.DialFn)
				defer disarm()
				opt.DialCtxFn = wrapped
				return valkey.NewClient(opt)
			},
			Close: valkey.Client.Close,
		},
	}
}

// Handle returns the underlying [valkey.Client], or nil if not connected.
func (c *Client) Handle() valkey.Client {
	return c.client.Handle()
}

// Run implements the [process.Runner] interface.
func (c *Client) Run(ctx context.Context, callback process.Callback) error {
	return c.client.Run(ctx, callback)
}
