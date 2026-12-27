// Command example demonstrates managing a shared AMQP 0-9-1 connection with
// independent publisher ([amqpprocess.Channel]) and consumer
// ([amqpprocess.Session] + [amqpprocess.Consumer]) channels alongside an HTTP
// API and graceful shutdown via [go.pact.im/x/process].
package main

import (
	"cmp"
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"go.pact.im/x/amqpprocess"
	"go.pact.im/x/flaky"
	"go.pact.im/x/httpprocess"
	"go.pact.im/x/process"
)

const (
	defaultAddr     = ":8080"
	defaultAMQPURL  = "amqp://guest:guest@[::1]:5672/"
	exchangeName    = "events"
	queueName       = "events.worker"
	routingKey      = "events.#"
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

	addr := cmp.Or(os.Getenv("ADDR"), defaultAddr)
	amqpURL := cmp.Or(os.Getenv("AMQP_URL"), defaultAMQPURL)

	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}

	retry := flaky.Retry(flaky.Exp2(time.Second))

	conn := &amqpprocess.Connection{
		Connector: newConnector(amqpURL),
		Executor:  retry,
		OnError: func(_ context.Context, err error) {
			slog.Warn("amqp connection error", "err", err)
		},
		OnBlocked: func(_ context.Context, b amqp.Blocking) {
			slog.Warn("amqp connection flow control", "active", b.Active, "reason", b.Reason)
		},
	}

	pub := NewPublisher(conn, retry)
	events := new(EventLog)
	sub := NewConsumerSession(conn, retry, events)

	srv := &http.Server{
		Handler: NewHandler(pub, events),
	}

	// Non-blocking startup: Connection, Publisher, Consumer, and HTTP start
	// immediately and converge in the background. On graceful shutdown, HTTP
	// stops first, then Publisher and Consumer drain in-flight operations while
	// Connection is still open, and Connection closes last.
	app := process.Chain(
		conn,
		process.Parallel(pub, sub),
		httpprocess.Server(srv, lis),
	)
	p := process.New(ctx, app)
	if err := p.Start(ctx); err != nil {
		return err
	}
	slog.Info("listening", "addr", lis.Addr().String(), "amqp", amqpURL)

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

func newConnector(raw string) amqpprocess.Connector {
	var connectors []amqpprocess.Connector
	for s := range strings.SplitSeq(raw, ",") {
		if u := strings.TrimSpace(s); u != "" {
			connectors = append(connectors, &amqpprocess.Dialer{Address: u})
		}
	}
	return &amqpprocess.Failover{Connectors: connectors}
}
