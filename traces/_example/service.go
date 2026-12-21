package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"google.golang.org/grpc/examples/helloworld/helloworld"

	"go.pact.im/x/httpclient"
	"go.pact.im/x/logs"
	"go.pact.im/x/pgxprocess"
	"go.pact.im/x/traces"
)

// GreeterService serves greetings over both HTTP and gRPC, reading greeting
// templates from PostgreSQL and reporting greetings to an audit HTTP endpoint.
type GreeterService struct {
	helloworld.UnimplementedGreeterServer

	tracer   *traces.Tracer
	logger   *logs.Logger
	pool     *pgxprocess.Pool
	client   httpclient.Client
	auditURL string
}

// SayHello implements [helloworld.GreeterServer].
func (s *GreeterService) SayHello(
	ctx context.Context,
	req *helloworld.HelloRequest,
) (*helloworld.HelloReply, error) {
	msg, err := s.greet(ctx, traces.FromContext(ctx), req.GetName())
	if err != nil {
		return nil, err
	}
	return &helloworld.HelloReply{Message: msg}, nil
}

func (s *GreeterService) handleGreet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	msg, err := s.greet(ctx, traces.FromContext(ctx), r.PathValue("name"))
	if err != nil {
		s.logger.Log(ctx, slog.LevelError, "failed to greet", slog.Any("error", err))
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	_, _ = io.WriteString(w, msg)
}

func (s *GreeterService) greet(
	ctx context.Context,
	parent traces.SpanRef,
	name string,
) (msg string, err error) {
	sp := s.tracer.Start(ctx, parent, traces.SpanKindInternal, "greet",
		traces.String("greeter.name", name),
	)
	defer traces.EndError(ctx, sp, &err)

	// Attach sp.Ref() to ctx so pgxtraces, httptraces, and slogtraces see it.
	ctx = traces.NewContext(ctx, sp.Ref())

	var greeting string
	row := s.pool.QueryRow(
		ctx,
		"SELECT greeting FROM greetings WHERE name = $1",
		name,
	)
	if err := row.Scan(&greeting); err != nil {
		return "", fmt.Errorf("load greeting: %w", err)
	}
	msg = greeting + ", " + name

	if err := s.recordAudit(ctx, sp.Ref(), name); err != nil {
		s.logger.Log(ctx, slog.LevelWarn,
			"failed to send audit event",
			slog.String("name", name),
			slog.Any("error", err),
		)
	}
	return msg, nil
}

func (s *GreeterService) recordAudit(
	ctx context.Context,
	parent traces.SpanRef,
	name string,
) (err error) {
	sp := s.tracer.Start(ctx, parent, traces.SpanKindInternal, "recordAudit",
		traces.String("greeter.name", name),
	)
	defer traces.EndError(ctx, sp, &err)

	ctx = traces.NewContext(ctx, sp.Ref())
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		s.auditURL,
		strings.NewReader(name),
	)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= http.StatusBadRequest {
		return fmt.Errorf("audit HTTP %d", resp.StatusCode)
	}
	return nil
}
