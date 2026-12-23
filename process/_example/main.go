// Command example demonstrates managing dynamic keyed workers over HTTP with
// [go.pact.im/x/process.Table] and graceful shutdown via [go.pact.im/x/process].
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"time"

	"go.pact.im/x/httpprocess"
	"go.pact.im/x/process"
)

const (
	defaultAddr     = ":8080"
	shutdownTimeout = 30 * time.Second
)

func main() {
	if err := run(); err != nil {
		slog.Error("exit", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()

	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", defaultAddr)
	if err != nil {
		return err
	}

	mgr := NewManager(new(MemoryStore))
	srv := &http.Server{
		Handler: NewHandler(mgr),
	}

	// Start Manager before the HTTP server and stop HTTP before draining Manager.
	app := process.Chain(mgr, httpprocess.Server(srv, lis))
	p := process.New(ctx, app)
	if err := p.Start(ctx); err != nil {
		return err
	}
	slog.Info("listening", "addr", lis.Addr().String())

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt)
	defer signal.Stop(quit)

	select {
	case <-quit:
		stopCtx, cancel := context.WithTimeout(ctx, shutdownTimeout)
		defer cancel()
		return p.Stop(stopCtx)
	case <-p.Done():
		return p.Err()
	}
}
