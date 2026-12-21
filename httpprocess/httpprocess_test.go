package httpprocess

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"testing/synctest"

	"go.pact.im/x/netchan"
	"go.pact.im/x/process"
)

func TestServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		lis := netchan.NewListener()
		srv := &http.Server{}

		p := process.NewProcess(ctx, Server(srv, lis))
		if err := p.Start(ctx); err != nil {
			t.Fatalf("start server: %v", err)
		}

		client := &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return lis.Dial(ctx)
				},
			},
		}
		if err := httpGet(ctx, client, "http://example.com"); err != nil {
			t.Fatalf("http get: %v", err)
		}

		if err := p.Stop(ctx); err != nil {
			t.Fatalf("stop server: %v", err)
		}
	})
}

func httpGet(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	if err != nil {
		_ = resp.Body.Close()
		return err
	}
	return resp.Body.Close()
}
