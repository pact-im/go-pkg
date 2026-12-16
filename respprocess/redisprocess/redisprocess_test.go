package redisprocess

import (
	"context"
	"net"
	"testing"
	"testing/synctest"

	"github.com/redis/go-redis/v9"

	"go.pact.im/x/respprocess/internal/testsuite"
)

func TestClient(t *testing.T) {
	testsuite.RunSuite(t, testsuite.Options[*redis.Client]{
		New: func(dial func(context.Context) (net.Conn, error)) testsuite.Runner[*redis.Client] {
			return NewClient(&redis.Options{
				Addr: "[::1]:6379",
				Dialer: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dial(ctx)
				},
			})
		},
		Ping: func(ctx context.Context, h *redis.Client) (string, error) {
			return h.Ping(ctx).Result()
		},
	})
}

func TestUniversalClient(t *testing.T) {
	testsuite.RunSuite(t, testsuite.Options[redis.UniversalClient]{
		New: func(dial func(context.Context) (net.Conn, error)) testsuite.Runner[redis.UniversalClient] {
			return NewUniversalClient(&redis.UniversalOptions{
				Addrs: []string{"[::1]:6379"},
				Dialer: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return dial(ctx)
				},
			})
		},
		Ping: func(ctx context.Context, h redis.UniversalClient) (string, error) {
			return h.Ping(ctx).Result()
		},
	})
}

func TestOtherConstructors(t *testing.T) {
	failDialer := func(_ context.Context, _, _ string) (net.Conn, error) {
		return nil, net.ErrClosed
	}

	t.Run("Failover", func(t *testing.T) {
		testLazyConstructor(t, NewFailoverClient(&redis.FailoverOptions{
			MasterName:    "mymaster",
			SentinelAddrs: []string{"[::1]:26379"},
			Dialer:        failDialer,
		}))
	})

	t.Run("Cluster", func(t *testing.T) {
		opt := &redis.ClusterOptions{
			Addrs:  []string{"[::1]:6379", "[::1]:6380"},
			Dialer: failDialer,
		}
		testLazyConstructor(t, NewClusterClient(opt))
		if opt.PoolSize != 0 || opt.MaxRedirects != 0 {
			t.Fatalf(
				"caller ClusterOptions were mutated: PoolSize = %d, MaxRedirects = %d",
				opt.PoolSize,
				opt.MaxRedirects,
			)
		}
	})

	t.Run("FailoverCluster", func(t *testing.T) {
		testLazyConstructor(t, NewFailoverClusterClient(&redis.FailoverOptions{
			MasterName:    "mymaster",
			SentinelAddrs: []string{"[::1]:26379"},
			Dialer:        failDialer,
		}))
	})

	t.Run("Ring", func(t *testing.T) {
		testLazyConstructor(t, NewRing(&redis.RingOptions{
			Addrs:  map[string]string{"shard1": "[::1]:6379"},
			Dialer: failDialer,
		}))
	})
}

func testLazyConstructor[C comparable](t *testing.T, c testsuite.Runner[C]) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		var zero C
		if c.Handle() != zero {
			t.Fatal("expected zero Handle before Run")
		}
		if err := c.Run(t.Context(), func(_ context.Context) error {
			if c.Handle() == zero {
				t.Fatal("expected non-zero Handle inside Run")
			}
			return nil
		}); err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if c.Handle() != zero {
			t.Fatal("expected zero Handle after Run")
		}
	})
}
