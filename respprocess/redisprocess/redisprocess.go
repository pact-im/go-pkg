// Package redisprocess provides [process.Runner] wrappers for go-redis clients.
package redisprocess

import (
	"context"
	"io"

	"github.com/redis/go-redis/v9"

	"go.pact.im/x/process"

	"go.pact.im/x/respprocess/internal/client"
)

var (
	_ process.Runner = (*Client)(nil)
	_ process.Runner = (*ClusterClient)(nil)
	_ process.Runner = (*Ring)(nil)
	_ process.Runner = (*UniversalClient)(nil)
)

func openOption[O, C any](option *O, open func(*O) C) func(context.Context) (C, error) {
	return func(_ context.Context) (C, error) {
		opt := option
		if opt != nil {
			// Pass a shallow copy because some go-redis constructors (such as
			// redis.NewClusterClient) mutate the options struct in place via
			// init, which would otherwise modify the caller’s options and race
			// across Run invocations.
			opt = new(*opt)
		}
		return open(opt), nil
	}
}

func closeClient[C io.Closer](c C) {
	_ = c.Close()
}

// Client wraps [*redis.Client] to delay client setup to application runtime.
type Client struct {
	client client.Client[*redis.Client]
}

// NewClient returns a [*Client] that constructs a [*redis.Client] from option
// when [Client.Run] starts.
func NewClient(option *redis.Options) *Client {
	return &Client{
		client: client.Client[*redis.Client]{
			Open:  openOption(option, redis.NewClient),
			Close: closeClient[*redis.Client],
		},
	}
}

// NewFailoverClient returns a [*Client] that constructs a sentinel-backed
// failover [*redis.Client] from option when [Client.Run] starts.
func NewFailoverClient(option *redis.FailoverOptions) *Client {
	return &Client{
		client: client.Client[*redis.Client]{
			Open:  openOption(option, redis.NewFailoverClient),
			Close: closeClient[*redis.Client],
		},
	}
}

// Handle returns the underlying [*redis.Client], or nil if not connected.
func (c *Client) Handle() *redis.Client {
	return c.client.Handle()
}

// Run implements the [process.Runner] interface.
func (c *Client) Run(ctx context.Context, callback process.Callback) error {
	return c.client.Run(ctx, callback)
}

// ClusterClient wraps [*redis.ClusterClient] to delay client setup to
// application runtime.
type ClusterClient struct {
	client client.Client[*redis.ClusterClient]
}

// NewClusterClient returns a [*ClusterClient] that constructs a
// [*redis.ClusterClient] from option when [ClusterClient.Run] starts.
func NewClusterClient(option *redis.ClusterOptions) *ClusterClient {
	return &ClusterClient{
		client: client.Client[*redis.ClusterClient]{
			Open:  openOption(option, redis.NewClusterClient),
			Close: closeClient[*redis.ClusterClient],
		},
	}
}

// NewFailoverClusterClient returns a [*ClusterClient] that constructs a
// sentinel-backed failover [*redis.ClusterClient] from option when
// [ClusterClient.Run] starts.
func NewFailoverClusterClient(option *redis.FailoverOptions) *ClusterClient {
	return &ClusterClient{
		client: client.Client[*redis.ClusterClient]{
			Open:  openOption(option, redis.NewFailoverClusterClient),
			Close: closeClient[*redis.ClusterClient],
		},
	}
}

// Handle returns the underlying [*redis.ClusterClient], or nil if not connected.
func (c *ClusterClient) Handle() *redis.ClusterClient {
	return c.client.Handle()
}

// Run implements the [process.Runner] interface.
func (c *ClusterClient) Run(ctx context.Context, callback process.Callback) error {
	return c.client.Run(ctx, callback)
}

// Ring wraps [*redis.Ring] to delay client setup to application runtime.
type Ring struct {
	client client.Client[*redis.Ring]
}

// NewRing returns a [*Ring] that constructs a [*redis.Ring] from option when
// [Ring.Run] starts.
func NewRing(option *redis.RingOptions) *Ring {
	return &Ring{
		client: client.Client[*redis.Ring]{
			Open:  openOption(option, redis.NewRing),
			Close: closeClient[*redis.Ring],
		},
	}
}

// Handle returns the underlying [*redis.Ring], or nil if not connected.
func (r *Ring) Handle() *redis.Ring {
	return r.client.Handle()
}

// Run implements the [process.Runner] interface.
func (r *Ring) Run(ctx context.Context, callback process.Callback) error {
	return r.client.Run(ctx, callback)
}

// UniversalClient wraps [redis.UniversalClient] to delay client setup to
// application runtime.
type UniversalClient struct {
	client client.Client[redis.UniversalClient]
}

// NewUniversalClient returns a [*UniversalClient] that constructs a
// [redis.UniversalClient] from option when [UniversalClient.Run] starts.
func NewUniversalClient(option *redis.UniversalOptions) *UniversalClient {
	return &UniversalClient{
		client: client.Client[redis.UniversalClient]{
			Open:  openOption(option, redis.NewUniversalClient),
			Close: closeClient[redis.UniversalClient],
		},
	}
}

// Handle returns the underlying [redis.UniversalClient], or nil if not
// connected.
func (c *UniversalClient) Handle() redis.UniversalClient {
	return c.client.Handle()
}

// Run implements the [process.Runner] interface.
func (c *UniversalClient) Run(ctx context.Context, callback process.Callback) error {
	return c.client.Run(ctx, callback)
}
