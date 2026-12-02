package pgxtraces_test

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/tracelog"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/pgxtraces"
)

func ExampleNew() {
	tr := traces.New(traces.DiscardHandler())

	cfg, _ := pgx.ParseConfig("postgres://localhost:5432/app")
	cfg.Tracer = multitracer.New(
		pgxtraces.New(tr),
		&tracelog.TraceLog{
			Logger:   tracelog.LoggerFunc(func(context.Context, tracelog.LogLevel, string, map[string]any) {}),
			LogLevel: tracelog.LogLevelWarn,
		},
	)
	_ = cfg
}
