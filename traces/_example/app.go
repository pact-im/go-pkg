package main

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/examples/helloworld/helloworld"

	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/tracelog"

	"go.pact.im/x/clock"
	"go.pact.im/x/flaky"
	"go.pact.im/x/grpcprocess"
	"go.pact.im/x/httpprocess"
	"go.pact.im/x/logs"
	"go.pact.im/x/pgxprocess"
	"go.pact.im/x/pgxslog"
	"go.pact.im/x/process"
	"go.pact.im/x/traces"
	"go.pact.im/x/traces/batchtraces"
	"go.pact.im/x/traces/grpctraces"
	"go.pact.im/x/traces/httptraces"
	"go.pact.im/x/traces/otlptraces"
	"go.pact.im/x/traces/pgxtraces"
)

func build(cfg Config, logger *logs.Logger) (process.Runner, error) {
	c := clock.System()

	tr, traceRunner := provideTracer(cfg.Tracing, logger, c)
	pool, err := provideStorage(cfg.DatabaseDSN, logger, c, tr)
	if err != nil {
		return nil, err
	}

	httpTransport := httptraces.NewTransport(tr, nil).
		WithInject(httptraces.InjectTraceContext)

	svc := &GreeterService{
		tracer: tr.WithScope(traces.Scope{Name: "example.com/greeter"}),
		logger: logger.WithGroup("greeter"),
		pool:   pool,
		client: &http.Client{
			Timeout:   5 * time.Second,
			Transport: httpTransport,
		},
		auditURL: cfg.AuditURL,
	}

	httpRunner := provideHTTPServer(cfg.HTTPAddress, tr, svc)
	grpcRunner := provideGRPCServer(cfg.GRPCAddress, tr, svc)

	// Start tracer and DB before servers; drain remaining spans after servers stop.
	return process.Chain(
		traceRunner,
		pool,
		process.Parallel(httpRunner, grpcRunner),
	), nil
}

func provideTracer(
	cfg TracingConfig,
	logger *logs.Logger,
	c *clock.Clock,
) (*traces.Tracer, process.Runner) {
	if cfg.Endpoint == "" {
		return traces.New(traces.DiscardHandler()), process.Nop()
	}

	headers := make(http.Header, len(cfg.Headers))
	for k, v := range cfg.Headers {
		headers.Set(k, v)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	resource := otlptraces.DefaultResource()
	if cfg.ServiceName != "" {
		resource = append(resource, traces.String("service.name", cfg.ServiceName))
	}
	rawExp := &otlptraces.Exporter{
		Client:    &http.Client{Timeout: timeout},
		Endpoint:  cfg.Endpoint,
		Header:    headers,
		Resource:  resource,
		SchemaURL: otlptraces.SchemaURL,
	}

	// Compose retries around the stateless exporter using flaky.
	const maxRetryAfter = 30 * time.Second
	baseBackoff := flaky.RandomJitter(rand.Int64N).Backoff(
		flaky.Limit(3, flaky.Exp2(100*time.Millisecond)),
		flaky.JitterInterval{L: 50 * time.Millisecond, Q: 2},
	)
	exp := batchtraces.ExporterFunc(func(ctx context.Context, batch []traces.Record) (int, error) {
		var exported int
		var retryAfter time.Duration
		backoff := flaky.Backoff(func(n uint) (time.Duration, bool) {
			d, ok := baseBackoff(n)
			if !ok {
				return 0, false
			}
			return max(d, min(retryAfter, maxRetryAfter)), true
		})
		err := flaky.Retry(backoff).WithClock(c).Execute(ctx, func(ctx context.Context) error {
			retryAfter = 0
			var err error
			exported, err = rawExp.Export(ctx, batch)
			if err == nil {
				return nil
			}
			if exported > 0 {
				return flaky.Internal(err)
			}
			if _, ok := errors.AsType[*otlptraces.PartialSuccessError](err); ok {
				return flaky.Internal(err)
			}
			if herr, ok := errors.AsType[*otlptraces.HTTPError](err); ok {
				if !herr.Retryable() {
					return flaky.Internal(err)
				}
				retryAfter = herr.RetryAfter(c.Now())
			}
			return err
		})
		return exported, err
	})

	batcherLogger := logger.WithGroup("traces")
	batcher := batchtraces.NewBatcher(exp, batchtraces.Options{
		Clock:         c,
		FlushInterval: cfg.FlushInterval,
		MaxBatch:      cfg.MaxBatch,
		MaxExports:    cfg.MaxExports,
		OnError: func(ctx context.Context, err error) {
			batcherLogger.Log(ctx, slog.LevelWarn,
				"failed to export traces",
				slog.Any("error", err),
			)
		},
	})

	tr := traces.New(batcher).WithSampler(
		traces.ParentBased(traces.Ratio(cfg.SampleRatio)),
	)
	return tr, batcher
}

func provideStorage(
	dsn string,
	logger *logs.Logger,
	c *clock.Clock,
	tr *traces.Tracer,
) (*pgxprocess.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}

	poolCfg.ConnConfig.Tracer = multitracer.New(
		pgxtraces.New(tr).WithConnConfig(poolCfg.ConnConfig),
		&tracelog.TraceLog{
			Logger:   pgxslog.NewLogger(logger.WithGroup("pgx").Handler(), c.Now),
			LogLevel: tracelog.LogLevelWarn,
		},
	)
	return &pgxprocess.Pool{Config: poolCfg}, nil
}

func provideHTTPServer(
	addr string,
	tr *traces.Tracer,
	svc *GreeterService,
) process.Runner {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /greet/{name}", svc.handleGreet)

	srv := &http.Server{
		Handler:           httptraces.NewHandler(tr, mux).WithExtract(httptraces.ExtractTraceContext),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return process.RunnerFunc(func(ctx context.Context, callback process.Callback) error {
		var lc net.ListenConfig
		lis, err := lc.Listen(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		return httpprocess.Server(srv, lis).Run(ctx, callback)
	})
}

func provideGRPCServer(
	addr string,
	tr *traces.Tracer,
	svc *GreeterService,
) process.Runner {
	srv := grpc.NewServer(
		grpc.StatsHandler(grpctraces.NewServerHandler(tr).WithExtract(grpctraces.ExtractTraceContext)),
	)
	helloworld.RegisterGreeterServer(srv, svc)

	return process.RunnerFunc(func(ctx context.Context, callback process.Callback) error {
		var lc net.ListenConfig
		lis, err := lc.Listen(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		return grpcprocess.Server(srv, lis).Run(ctx, callback)
	})
}
