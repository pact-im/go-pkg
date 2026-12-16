// Package rueidisprocess provides a [process.Runner] wrapper for [rueidis.Client].
package rueidisprocess

import (
	"context"

	"github.com/redis/rueidis"

	"go.pact.im/x/process"

	"go.pact.im/x/respprocess/internal/client"
	"go.pact.im/x/respprocess/internal/startup"
)

var _ process.Runner = (*Client)(nil)

// Client wraps [rueidis.Client] to delay client setup to application runtime.
type Client struct {
	client client.Client[rueidis.Client]
}

// New returns a [*Client] that constructs a [rueidis.Client] from option when
// [Client.Run] starts.
func New(option rueidis.ClientOption) *Client {
	return &Client{
		client: client.Client[rueidis.Client]{
			Open: func(ctx context.Context) (rueidis.Client, error) {
				opt := option
				wrapped, disarm := startup.Dial(ctx, opt.DialCtxFn, opt.DialFn)
				defer disarm()
				opt.DialCtxFn = wrapped
				return rueidis.NewClient(opt)
			},
			Close: rueidis.Client.Close,
		},
	}
}

// Handle returns the underlying [rueidis.Client], or nil if not connected.
func (c *Client) Handle() rueidis.Client {
	return c.client.Handle()
}

// Run implements the [process.Runner] interface.
func (c *Client) Run(ctx context.Context, callback process.Callback) error {
	return c.client.Run(ctx, callback)
}
