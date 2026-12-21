package pgxtraces_test

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/multitracer"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/pgxtraces"
	"go.pact.im/x/traces/tracestest"
)

func TestPGXTracers(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)
	pgxTr := pgxtraces.New(tr).
		WithQueryText(pgxtraces.RawQueryText).
		WithQuerySummary(pgxtraces.SQLCQueryName)

	ctx := t.Context()
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "root")
	ctx = traces.NewContext(ctx, root.Ref())

	// Query
	qctx := pgxTr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{
		SQL:  "select * from users where id = $1",
		Args: []any{"secret-arg"},
	})
	if ref := traces.FromContext(qctx); !ref.IsValid() || ref == root.Ref() {
		t.Fatalf("TraceQueryStart did not propagate child SpanRef: %+v", ref)
	}
	pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{
		CommandTag: pgconn.NewCommandTag("SELECT 3"),
	})

	// Batch with child query
	b := &pgx.Batch{}
	b.Queue("INSERT INTO items VALUES ($1)", 1)
	bctx := pgxTr.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: b})
	if ref := traces.FromContext(bctx); !ref.IsValid() || ref == root.Ref() {
		t.Fatalf("TraceBatchStart did not propagate child SpanRef: %+v", ref)
	}
	pgxTr.TraceBatchQuery(bctx, nil, pgx.TraceBatchQueryData{
		SQL:           "INSERT INTO items VALUES ($1)",
		CommandTag:    pgconn.NewCommandTag("INSERT 0 1"),
		ReadStartTime: time.Now().Add(-time.Millisecond),
	})
	pgxTr.TraceBatchEnd(bctx, nil, pgx.TraceBatchEndData{})

	// CopyFrom
	cfctx := pgxTr.TraceCopyFromStart(ctx, nil, pgx.TraceCopyFromStartData{
		TableName: pgx.Identifier{"public", "events"},
	})
	if ref := traces.FromContext(cfctx); !ref.IsValid() || ref == root.Ref() {
		t.Fatalf("TraceCopyFromStart did not propagate child SpanRef: %+v", ref)
	}
	pgxTr.TraceCopyFromEnd(cfctx, nil, pgx.TraceCopyFromEndData{Err: errors.New("copy failed")})

	// Prepare with sqlc comment and table
	pctx := pgxTr.TracePrepareStart(ctx, nil, pgx.TracePrepareStartData{
		Name: "p1",
		SQL:  "-- name: GetUser :one\nSELECT * FROM users WHERE id = $1",
	})
	if ref := traces.FromContext(pctx); !ref.IsValid() || ref == root.Ref() {
		t.Fatalf("TracePrepareStart did not propagate child SpanRef: %+v", ref)
	}
	pgxTr.TracePrepareEnd(pctx, nil, pgx.TracePrepareEndData{})

	// Connect
	cfg, _ := pgx.ParseConfig("postgres://localhost:5432/mydb")
	cctx := pgxTr.TraceConnectStart(ctx, pgx.TraceConnectStartData{ConnConfig: cfg})
	if ref := traces.FromContext(cctx); !ref.IsValid() || ref == root.Ref() {
		t.Fatalf("TraceConnectStart did not propagate child SpanRef: %+v", ref)
	}
	pgxTr.TraceConnectEnd(cctx, pgx.TraceConnectEndData{})

	// Acquire
	actx := pgxTr.TraceAcquireStart(ctx, nil, pgxpool.TraceAcquireStartData{})
	if ref := traces.FromContext(actx); !ref.IsValid() || ref == root.Ref() {
		t.Fatalf("TraceAcquireStart did not propagate child SpanRef: %+v", ref)
	}
	pgxTr.TraceAcquireEnd(actx, nil, pgxpool.TraceAcquireEndData{})

	root.End(ctx)

	qRec, ok := rec.Find("SELECT users")
	if !ok {
		t.Fatalf("missing SELECT users span: %+v", rec.Records())
	}
	if v, _ := tracestest.Attr(qRec, "db.query.text"); v != "select * from users where id = $1" {
		t.Errorf("db.query.text = %v", v)
	}
	if v, _ := tracestest.Attr(qRec, "db.collection.name"); v != "users" {
		t.Errorf("db.collection.name = %v, want users", v)
	}
	if v, _ := tracestest.Attr(qRec, "db.response.returned_rows"); v != int64(3) {
		t.Errorf("returned_rows = %v", v)
	}

	batchRec, ok1 := rec.Find("BATCH")
	insRec, ok2 := rec.Find("INSERT items")
	if !ok1 || !ok2 || !tracestest.IsChild(batchRec, insRec) {
		t.Fatalf("batch child relationship broken: %+v", rec.Records())
	}
	if v, _ := tracestest.Attr(insRec, "db.collection.name"); v != "items" {
		t.Errorf("insert db.collection.name = %v, want items", v)
	}
	if _, ok := tracestest.Attr(insRec, "db.response.returned_rows"); ok {
		t.Errorf("insert should not set db.response.returned_rows")
	}
	if v, _ := tracestest.Attr(insRec, "pgx.rows_affected"); v != int64(1) {
		t.Errorf("insert pgx.rows_affected = %v, want 1", v)
	}

	copyRec, ok := rec.Find(`COPY "public"."events"`)
	if !ok {
		t.Fatalf("missing COPY span: %+v", rec.Records())
	}
	if copyRec.Err == nil {
		t.Errorf("copy err = nil, want non-nil")
	}
	if v, _ := tracestest.Attr(copyRec, "db.collection.name"); v != `"public"."events"` {
		t.Errorf("db.collection.name = %v", v)
	}

	prepRec, ok := rec.Find("PREPARE GetUser")
	if !ok {
		t.Fatalf("missing PREPARE GetUser span: %+v", rec.Records())
	}
	if v, _ := tracestest.Attr(prepRec, "db.collection.name"); v != "users" {
		t.Errorf("prepare db.collection.name = %v, want users", v)
	}
	if v, _ := tracestest.Attr(prepRec, "db.query.summary"); v != "GetUser" {
		t.Errorf("prepare db.query.summary = %v, want GetUser", v)
	}

	connRec, ok := rec.Find("CONNECT mydb")
	if !ok {
		t.Fatalf("missing CONNECT mydb span")
	}
	if v, _ := tracestest.Attr(connRec, "server.port"); v != int64(5432) {
		t.Errorf("server.port = %v", v)
	}
}

func TestTracer_WithQueryText(t *testing.T) {
	tests := []struct {
		name     string
		fn       func(context.Context, string) (string, bool)
		wantText any
		wantOK   bool
	}{
		{
			name:   "default omits SQL",
			fn:     nil,
			wantOK: false,
		},
		{
			name:     "RawQueryText records SQL",
			fn:       pgxtraces.RawQueryText,
			wantText: "SELECT 1",
			wantOK:   true,
		},
		{
			name:   "RawQueryText omits empty SQL",
			fn:     pgxtraces.RawQueryText,
			wantOK: false,
		},
		{
			name:     "redact SQL",
			fn:       func(context.Context, string) (string, bool) { return "REDACTED", true },
			wantText: "REDACTED",
			wantOK:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			pgxTr := pgxtraces.New(traces.New(rec)).WithQueryText(tt.fn).
				WithSpanInit(func(_ context.Context, s *traces.SpanInit) {
					s.SetAttrs(traces.String("pool", "primary"))
				})
			sql := "SELECT 1"
			wantName := "SELECT"
			if tt.name == "RawQueryText omits empty SQL" {
				sql = ""
				wantName = "postgresql"
			}
			qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: sql})
			pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})

			qRec, ok := rec.Find(wantName)
			if !ok {
				t.Fatalf("missing %s span: %+v", wantName, rec.Records())
			}
			v, has := tracestest.Attr(qRec, "db.query.text")
			if has != tt.wantOK || (tt.wantOK && v != tt.wantText) {
				t.Fatalf("db.query.text = (%v, %v), want (%v, %v)", v, has, tt.wantText, tt.wantOK)
			}
			if pv, _ := tracestest.Attr(qRec, "pool"); pv != "primary" {
				t.Fatalf("pool = %v, want primary", pv)
			}
		})
	}
}

func TestTracer_WithQuerySummaryAndSpanName(t *testing.T) {
	t.Run("SQLCQueryName sets db.query.summary and span name", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec)).WithQuerySummary(pgxtraces.SQLCQueryName)

		qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{
			SQL: "-- name: ActiveAuths :many\nSELECT id FROM vk_auths",
		})
		pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})

		sp := rec.Records()[0]
		if sp.Name != "ActiveAuths" {
			t.Fatalf("name = %q, want ActiveAuths", sp.Name)
		}
		if v, _ := tracestest.Attr(sp, "db.query.summary"); v != "ActiveAuths" {
			t.Fatalf("db.query.summary = %v, want ActiveAuths", v)
		}
	})

	t.Run("nil tracer panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil Tracer")
			}
		}()
		pgxtraces.New(nil)
	})

	t.Run("WithSpanName empty string falls back to default", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec)).
			WithSpanName(func(context.Context, pgxtraces.SpanNameInfo) string { return "" })
		qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{
			SQL: "SELECT * FROM users",
		})
		pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})
		if got := rec.Records()[0].Name; got != "SELECT users" {
			t.Fatalf("name = %q, want SELECT users", got)
		}
	})

	t.Run("custom WithSpanName receives ctx and SpanNameInfo", func(t *testing.T) {
		type ctxKey struct{}
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec)).
			WithSpanName(func(ctx context.Context, info pgxtraces.SpanNameInfo) string {
				prefix, _ := ctx.Value(ctxKey{}).(string)
				return prefix + ":" + info.Operation + ":" + info.Collection
			})

		ctx := context.WithValue(t.Context(), ctxKey{}, "tenant1")
		qctx := pgxTr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{
			SQL: "UPDATE jobs SET done = true",
		})
		pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})

		if got := rec.Records()[0].Name; got != "tenant1:UPDATE:jobs" {
			t.Fatalf("name = %q, want tenant1:UPDATE:jobs", got)
		}
	})
}

func TestTracer_WithFilter(t *testing.T) {
	rec := &tracestest.Recorder{}
	pgxTr := pgxtraces.New(traces.New(rec)).
		WithFilter(func(_ context.Context, op string) bool {
			return op != "ACQUIRE" && op != "CONNECT"
		})

	actx := pgxTr.TraceAcquireStart(t.Context(), nil, pgxpool.TraceAcquireStartData{})
	pgxTr.TraceAcquireEnd(actx, nil, pgxpool.TraceAcquireEndData{})

	cctx := pgxTr.TraceConnectStart(t.Context(), pgx.TraceConnectStartData{})
	pgxTr.TraceConnectEnd(cctx, pgx.TraceConnectEndData{})

	if len(rec.Records()) != 0 {
		t.Fatalf("expected filtered ops to produce no spans, got %+v", rec.Records())
	}

	qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{
		SQL: "SELECT 1",
	})
	pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})
	if len(rec.Records()) != 1 {
		t.Fatalf("expected 1 span, got %d", len(rec.Records()))
	}
}

func TestTracer_ErrorsAndErrorFilter(t *testing.T) {
	tests := []struct {
		name           string
		filter         func(context.Context, error) bool
		err            error
		wantError      bool
		wantStatusCode string
		wantErrorType  string
	}{
		{
			name:      "default ignores pgx.ErrNoRows",
			err:       pgx.ErrNoRows,
			wantError: false,
		},
		{
			name:           "PgError records SQLSTATE and error.type",
			err:            &pgconn.PgError{Code: "23505", Message: "duplicate key"},
			wantError:      true,
			wantStatusCode: "23505",
			wantErrorType:  "23505",
		},
		{
			name: "custom filter suppresses 23505 but preserves db.response.status_code",
			filter: func(_ context.Context, err error) bool {
				pgErr, ok := errors.AsType[*pgconn.PgError](err)
				return !ok || pgErr.Code != "23505"
			},
			err:            &pgconn.PgError{Code: "23505", Message: "duplicate key"},
			wantError:      false,
			wantStatusCode: "23505",
		},
		{
			name:          "non-PgError uses semconv error.type",
			err:           context.Canceled,
			wantError:     true,
			wantErrorType: "context.Canceled",
		},
		{
			name:          "typed-nil PgError does not panic",
			err:           (*pgconn.PgError)(nil),
			wantError:     true,
			wantErrorType: "github.com/jackc/pgx/v5/pgconn.PgError",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			pgxTr := pgxtraces.New(traces.New(rec)).WithErrorFilter(tt.filter)

			qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{
				SQL: "SELECT * FROM users WHERE id = $1",
			})
			pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{Err: tt.err})

			sp := rec.Records()[0]
			if (sp.Err != nil) != tt.wantError {
				t.Fatalf("err = %v, wantError = %v", sp.Err, tt.wantError)
			}
			if tt.wantStatusCode != "" {
				if v, _ := tracestest.Attr(sp, "db.response.status_code"); v != tt.wantStatusCode {
					t.Errorf("db.response.status_code = %v, want %q", v, tt.wantStatusCode)
				}
			}
			if tt.wantErrorType != "" {
				if v, _ := tracestest.Attr(sp, "error.type"); v != tt.wantErrorType {
					t.Errorf("error.type = %v, want %q", v, tt.wantErrorType)
				}
			} else if _, ok := tracestest.Attr(sp, "error.type"); ok {
				t.Errorf("expected no error.type attribute")
			}
		})
	}
}

func TestTracer_DiscardAndUnsampledFastPaths(t *testing.T) {
	t.Run("DiscardHandler returns ctx unchanged and skips filter", func(t *testing.T) {
		filterCalled := false
		pgxTr := pgxtraces.New(traces.New(traces.DiscardHandler())).
			WithFilter(func(context.Context, string) bool {
				filterCalled = true
				return true
			})
		ctx := t.Context()
		if got := pgxTr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"}); got != ctx {
			t.Fatal("DiscardHandler should return ctx unchanged")
		}
		if got := pgxTr.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{}); got != ctx {
			t.Fatal("DiscardHandler TraceBatchStart should return ctx unchanged")
		}
		pgxTr.TraceBatchQuery(ctx, nil, pgx.TraceBatchQueryData{SQL: "SELECT 1"})
		if got := pgxTr.TraceCopyFromStart(ctx, nil, pgx.TraceCopyFromStartData{}); got != ctx {
			t.Fatal("DiscardHandler TraceCopyFromStart should return ctx unchanged")
		}
		if got := pgxTr.TracePrepareStart(ctx, nil, pgx.TracePrepareStartData{SQL: "SELECT 1"}); got != ctx {
			t.Fatal("DiscardHandler TracePrepareStart should return ctx unchanged")
		}
		if got := pgxTr.TraceConnectStart(ctx, pgx.TraceConnectStartData{}); got != ctx {
			t.Fatal("DiscardHandler TraceConnectStart should return ctx unchanged")
		}
		if got := pgxTr.TraceAcquireStart(ctx, nil, pgxpool.TraceAcquireStartData{}); got != ctx {
			t.Fatal("DiscardHandler TraceAcquireStart should return ctx unchanged")
		}
		if filterCalled {
			t.Fatal("DiscardHandler should not invoke filter")
		}
	})

	t.Run("NeverSample propagates unsampled SpanRef without recording", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec).WithSampler(traces.NeverSample()))
		qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{
			SQL: "SELECT * FROM users",
		})
		ref := traces.FromContext(qctx)
		if !ref.IsValid() || ref.Sampled {
			t.Fatalf("ref = %+v, want valid unsampled SpanRef", ref)
		}
		pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})
		if len(rec.Records()) != 0 {
			t.Fatalf("recorded %d spans, want 0", len(rec.Records()))
		}
	})

	t.Run("wrapped context preserves span and SpanRef", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec))
		type outerKey struct{}
		base := context.WithValue(t.Context(), outerKey{}, "outer")
		qctx := pgxTr.TraceQueryStart(base, nil, pgx.TraceQueryStartData{
			SQL: "SELECT 1",
		})
		if got := qctx.Value(outerKey{}); got != "outer" {
			t.Fatalf("Value(outerKey) = %v, want outer", got)
		}
		type innerKey struct{}
		wrapped := context.WithValue(qctx, innerKey{}, "inner")
		if !traces.FromContext(wrapped).IsValid() {
			t.Fatal("FromContext(wrapped) returned invalid SpanRef")
		}
		pgxTr.TraceQueryEnd(wrapped, nil, pgx.TraceQueryEndData{})
		if len(rec.Records()) != 1 {
			t.Fatalf("recorded %d spans, want 1", len(rec.Records()))
		}
	})

	t.Run("multitracer isolates spans across distinct pgxtraces.Tracer instances", func(t *testing.T) {
		rec1 := &tracestest.Recorder{}
		rec2 := &tracestest.Recorder{}
		t1 := pgxtraces.New(traces.New(rec1))
		t2 := pgxtraces.New(traces.New(rec2))
		tFiltered := pgxtraces.New(traces.New(&tracestest.Recorder{})).
			WithFilter(func(context.Context, string) bool { return false })

		mt := multitracer.New(t1, t2, tFiltered)
		qctx := mt.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{
			SQL: "SELECT 1 FROM items",
		})
		mt.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{
			CommandTag: pgconn.NewCommandTag("SELECT 1"),
		})

		if len(rec1.Records()) != 1 {
			t.Fatalf("rec1 recorded %d spans, want 1", len(rec1.Records()))
		}
		if len(rec2.Records()) != 1 {
			t.Fatalf("rec2 recorded %d spans, want 1", len(rec2.Records()))
		}
		if rec1.Records()[0].Ref.SpanID == rec2.Records()[0].Ref.SpanID {
			t.Fatal("distinct Tracer instances collided on the same span")
		}
	})
}

func TestTracer_SemconvV143RowCountsAndUnixSocket(t *testing.T) {
	t.Run("row counts by command tag kind", func(t *testing.T) {
		tests := []struct {
			name         string
			sql          string
			tag          string
			err          error
			wantReturned *int64
			wantAffected *int64
		}{
			{
				name:         "SELECT records db.response.returned_rows",
				sql:          "SELECT * FROM users",
				tag:          "SELECT 5",
				wantReturned: new(int64(5)),
			},
			{
				name:         "SELECT with ErrNoRows records db.response.returned_rows=0",
				sql:          "SELECT * FROM users WHERE id = $1",
				tag:          "SELECT 0",
				err:          pgx.ErrNoRows,
				wantReturned: new(int64(0)),
			},
			{
				name:         "UPDATE records pgx.rows_affected only",
				sql:          "UPDATE users SET active = true",
				tag:          "UPDATE 2",
				wantAffected: new(int64(2)),
			},
			{
				name:         "DELETE records pgx.rows_affected only",
				sql:          "DELETE FROM sessions",
				tag:          "DELETE 4",
				wantAffected: new(int64(4)),
			},
			{
				name:         "MERGE records pgx.rows_affected only",
				sql:          "MERGE INTO accounts USING src ON accounts.id = src.id WHEN MATCHED THEN DO NOTHING",
				tag:          "MERGE 3",
				wantAffected: new(int64(3)),
			},
			{
				name: "DDL BEGIN records neither row count",
				sql:  "BEGIN",
				tag:  "BEGIN",
			},
			{
				name: "real error omits row count",
				sql:  "SELECT * FROM users",
				tag:  "SELECT 0",
				err:  context.Canceled,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := &tracestest.Recorder{}
				pgxTr := pgxtraces.New(traces.New(rec))
				qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: tt.sql})
				pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{
					CommandTag: pgconn.NewCommandTag(tt.tag),
					Err:        tt.err,
				})
				sp := rec.Records()[0]
				gotRet, hasRet := tracestest.Attr(sp, "db.response.returned_rows")
				if tt.wantReturned != nil {
					if !hasRet || gotRet != *tt.wantReturned {
						t.Errorf("db.response.returned_rows = (%v, %v), want %d", gotRet, hasRet, *tt.wantReturned)
					}
				} else if hasRet {
					t.Errorf("unexpected db.response.returned_rows = %v", gotRet)
				}
				gotAff, hasAff := tracestest.Attr(sp, "pgx.rows_affected")
				if tt.wantAffected != nil {
					if !hasAff || gotAff != *tt.wantAffected {
						t.Errorf("pgx.rows_affected = (%v, %v), want %d", gotAff, hasAff, *tt.wantAffected)
					}
				} else if hasAff {
					t.Errorf("unexpected pgx.rows_affected = %v", gotAff)
				}
			})
		}
	})

	t.Run("CopyFrom success records pgx.rows_affected and omits db.response.returned_rows", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec))
		cfctx := pgxTr.TraceCopyFromStart(t.Context(), nil, pgx.TraceCopyFromStartData{
			TableName: pgx.Identifier{"events"},
		})
		pgxTr.TraceCopyFromEnd(cfctx, nil, pgx.TraceCopyFromEndData{
			CommandTag: pgconn.NewCommandTag("COPY 42"),
		})
		sp := rec.Records()[0]
		if _, ok := tracestest.Attr(sp, "db.response.returned_rows"); ok {
			t.Fatal("CopyFrom should not record db.response.returned_rows")
		}
		if v, _ := tracestest.Attr(sp, "pgx.rows_affected"); v != int64(42) {
			t.Fatalf("pgx.rows_affected = %v, want 42", v)
		}
	})

	t.Run("Unix socket Host omits server.port", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec))
		cfg, err := pgx.ParseConfig("postgres:///mydb?host=/var/run/postgresql")
		if err != nil {
			t.Fatal(err)
		}
		cctx := pgxTr.TraceConnectStart(t.Context(), pgx.TraceConnectStartData{ConnConfig: cfg})
		pgxTr.TraceConnectEnd(cctx, pgx.TraceConnectEndData{})
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "server.address"); v != "/var/run/postgresql" {
			t.Errorf("server.address = %v, want /var/run/postgresql", v)
		}
		if v, ok := tracestest.Attr(sp, "server.port"); ok {
			t.Errorf("unexpected server.port = %v for Unix socket host", v)
		}
	})
}

// dialFakePGConn establishes a real *pgx.Conn over an in-memory net.Pipe()
// using a minimal PostgreSQL v3 startup handshake (AuthenticationOk +
// ReadyForQuery), avoiding real network sockets.
func dialFakePGConn(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.TLSConfig = nil
	cfg.LookupFunc = func(context.Context, string) ([]string, error) {
		return []string{"127.0.0.1"}, nil
	}
	var serverConns []net.Conn
	var wg sync.WaitGroup
	t.Cleanup(func() {
		for _, c := range serverConns {
			_ = c.Close()
		}
		wg.Wait()
	})
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		clientConn, serverConn := net.Pipe()
		serverConns = append(serverConns, serverConn)
		wg.Go(func() {
			defer func() { _ = serverConn.Close() }()
			var lenBuf [4]byte
			if _, err := io.ReadFull(serverConn, lenBuf[:]); err != nil {
				return
			}
			n := int(binary.BigEndian.Uint32(lenBuf[:]))
			if n > 4 {
				if _, err := io.CopyN(io.Discard, serverConn, int64(n-4)); err != nil {
					return
				}
			}
			// AuthenticationOk ('R', len=8, code=0) + ReadyForQuery ('Z', len=5, 'I').
			handshake := []byte{'R', 0, 0, 0, 8, 0, 0, 0, 0, 'Z', 0, 0, 0, 5, 'I'}
			if _, err := serverConn.Write(handshake); err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, serverConn)
		})
		return clientConn, nil
	}
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("ConnectConfig: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(t.Context())) })
	return conn
}

func TestTracer_RealConnCustomDataCacheAndPool(t *testing.T) {
	const dsn = "postgres://db.internal:5433/appdb"
	conn := dialFakePGConn(t, dsn)

	t.Run("caches connMeta in PgConn.CustomData across queries", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec)).
			WithSpanInit(func(_ context.Context, s *traces.SpanInit) {
				s.SetAttrs(traces.String("svc", "orders"))
			})

		// First query populates CustomData; second query hits the cache.
		for range 2 {
			qctx := pgxTr.TraceQueryStart(t.Context(), conn, pgx.TraceQueryStartData{
				SQL: "SELECT 1 FROM orders",
			})
			pgxTr.TraceQueryEnd(qctx, conn, pgx.TraceQueryEndData{
				CommandTag: pgconn.NewCommandTag("SELECT 1"),
			})
		}

		// Empty SQL on a known database falls back to the database name.
		qctx := pgxTr.TraceQueryStart(t.Context(), conn, pgx.TraceQueryStartData{SQL: ""})
		pgxTr.TraceQueryEnd(qctx, conn, pgx.TraceQueryEndData{})

		// Nil Batch and empty CopyFrom TableName with WithSpanInit.
		bctx := pgxTr.TraceBatchStart(t.Context(), conn, pgx.TraceBatchStartData{})
		pgxTr.TraceBatchEnd(bctx, conn, pgx.TraceBatchEndData{})

		cfctx := pgxTr.TraceCopyFromStart(t.Context(), conn, pgx.TraceCopyFromStartData{})
		pgxTr.TraceCopyFromEnd(cfctx, conn, pgx.TraceCopyFromEndData{})

		recs := rec.Records()
		if len(recs) != 5 {
			t.Fatalf("got %d spans, want 5", len(recs))
		}
		for i, sp := range recs[:2] {
			if v, _ := tracestest.Attr(sp, "db.namespace"); v != "appdb" {
				t.Errorf("span %d db.namespace = %v, want appdb", i, v)
			}
			if v, _ := tracestest.Attr(sp, "server.address"); v != "db.internal" {
				t.Errorf("span %d server.address = %v, want db.internal", i, v)
			}
			if v, _ := tracestest.Attr(sp, "server.port"); v != int64(5433) {
				t.Errorf("span %d server.port = %v, want 5433", i, v)
			}
			if v, _ := tracestest.Attr(sp, "svc"); v != "orders" {
				t.Errorf("span %d svc = %v, want orders", i, v)
			}
		}
		if recs[2].Name != "appdb" {
			t.Errorf("empty SQL span name = %q, want appdb", recs[2].Name)
		}
		if recs[3].Name != "BATCH appdb" {
			t.Errorf("batch span name = %q, want BATCH appdb", recs[3].Name)
		}
		if recs[4].Name != "COPY appdb" {
			t.Errorf("copy span name = %q, want COPY appdb", recs[4].Name)
		}
	})

	t.Run("TraceAcquireStart with real pgxpool.Pool and WithConnConfig", func(t *testing.T) {
		poolCfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		poolCfg.MinConns = 0
		pool, err := pgxpool.NewWithConfig(t.Context(), poolCfg)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()

		rec := &tracestest.Recorder{}
		tr := traces.New(rec)

		// Without WithConnConfig: resolves metadata from pool.Config().
		pgxTr := pgxtraces.New(tr)
		actx := pgxTr.TraceAcquireStart(t.Context(), pool, pgxpool.TraceAcquireStartData{})
		pgxTr.TraceAcquireEnd(actx, pool, pgxpool.TraceAcquireEndData{})

		// With WithConnConfig: uses precomputed connMeta for both Acquire and Query.
		staticTr := pgxTr.WithConnConfig(poolCfg.ConnConfig)
		actx2 := staticTr.TraceAcquireStart(t.Context(), pool, pgxpool.TraceAcquireStartData{})
		staticTr.TraceAcquireEnd(actx2, pool, pgxpool.TraceAcquireEndData{})
		qctx := staticTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
		staticTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})

		// WithConnConfig(nil) clears precomputed metadata.
		clearedTr := staticTr.WithConnConfig(nil)
		qctx2 := clearedTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
		clearedTr.TraceQueryEnd(qctx2, nil, pgx.TraceQueryEndData{})

		recs := rec.Records()
		if len(recs) != 4 {
			t.Fatalf("got %d spans, want 4", len(recs))
		}
		for i, wantName := range []string{"ACQUIRE appdb", "ACQUIRE appdb", "SELECT appdb", "SELECT"} {
			if recs[i].Name != wantName {
				t.Errorf("span %d name = %q, want %q", i, recs[i].Name, wantName)
			}
		}
		if v, _ := tracestest.Attr(recs[0], "server.port"); v != int64(5433) {
			t.Errorf("pool acquire server.port = %v, want 5433", v)
		}
		if _, ok := tracestest.Attr(recs[3], "db.namespace"); ok {
			t.Error("WithConnConfig(nil) should omit db.namespace when conn is nil")
		}

		// Empty Host with non-zero Port must omit server.port (server.port is conditional on server.address).
		rec.Reset()
		portOnlyTr := pgxTr.WithConnConfig(&pgx.ConnConfig{Database: "onlydb", Port: 5432})
		qctx3 := portOnlyTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
		portOnlyTr.TraceQueryEnd(qctx3, nil, pgx.TraceQueryEndData{})
		if _, ok := tracestest.Attr(rec.Records()[0], "server.port"); ok {
			t.Error("unexpected server.port when ConnConfig.Host is empty")
		}
	})

	t.Run("ParentBased with unsampled parent returns ctx unchanged", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		pgxTr := pgxtraces.New(traces.New(rec).WithSampler(traces.ParentBased(traces.AlwaysSample())))
		unsampled := traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{2}, Sampled: false}
		base := traces.NewContext(t.Context(), unsampled)
		if got := pgxTr.TraceQueryStart(base, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"}); got != base {
			t.Fatal("expected ctx unchanged when unsampled parent already in ctx")
		}
	})
}
