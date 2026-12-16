package valkeyprocess

import (
	"context"
	"crypto/tls"
	"net"
	"testing"

	"github.com/valkey-io/valkey-go"

	"go.pact.im/x/respprocess/internal/testsuite"
)

func TestClient(t *testing.T) {
	testsuite.RunSuite(t, testsuite.Options[valkey.Client]{
		New: func(dial func(context.Context) (net.Conn, error)) testsuite.Runner[valkey.Client] {
			return New(valkey.ClientOption{
				InitAddress:       []string{"[::1]:6379"},
				ForceSingleClient: true,
				DisableCache:      true,
				DialCtxFn: func(ctx context.Context, _ string, _ *net.Dialer, _ *tls.Config) (net.Conn, error) {
					return dial(ctx)
				},
			})
		},
		Ping: func(ctx context.Context, h valkey.Client) (string, error) {
			return h.Do(ctx, h.B().Ping().Build()).ToString()
		},
		EagerStartup: true,
	})
}
