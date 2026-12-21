package pgxtraces_test

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/pgxtraces"
	"go.pact.im/x/traces/tracestest"
)

func ExampleNew() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	cfg, err := pgx.ParseConfig("postgres://db.internal:5432/app")
	if err != nil {
		panic(err)
	}
	pgxTr := pgxtraces.New(tr).
		WithConnConfig(cfg).
		WithQuerySummary(pgxtraces.SQLCQueryName).
		WithSpanInit(func(_ context.Context, s *traces.SpanInit) {
			s.SetAttrs(traces.String("pool", "primary"))
		})

	ctx := pgxTr.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{
		SQL: "-- name: GetUser :one\nSELECT id FROM users WHERE id = $1",
	})
	pgxTr.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{
		CommandTag: pgconn.NewCommandTag("SELECT 1"),
	})

	sp := rec.Records()[0]
	db, _ := tracestest.Attr(sp, "db.namespace")
	rows, _ := tracestest.Attr(sp, "db.response.returned_rows")
	fmt.Println(sp.Name, db, rows)
	// Output:
	// GetUser app 1
}

func ExampleSQLCQueryName() {
	const query = "-- name: ActiveAuths :many\nSELECT id FROM auths WHERE active = true"
	fmt.Println(pgxtraces.SQLCQueryName(context.Background(), query))
	// Output: ActiveAuths
}
