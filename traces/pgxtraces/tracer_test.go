package pgxtraces_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/pgxtraces"
	"go.pact.im/x/traces/tracestest"
)

func TestPGXTracers(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)
	pgxTr := pgxtraces.New(tr)

	ctx := t.Context()
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "root")
	ctx = traces.NewContext(ctx, root.Ref())

	// Query
	qctx := pgxTr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{
		SQL:  "select * from users where id = $1",
		Args: []any{"secret-arg"},
	})
	pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{
		CommandTag: pgconn.NewCommandTag("SELECT 3"),
	})

	// Batch with child query
	b := &pgx.Batch{}
	b.Queue("INSERT INTO items VALUES ($1)", 1)
	bctx := pgxTr.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: b})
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
	pgxTr.TraceCopyFromEnd(cfctx, nil, pgx.TraceCopyFromEndData{Err: errors.New("copy failed")})

	// Prepare
	pctx := pgxTr.TracePrepareStart(ctx, nil, pgx.TracePrepareStartData{Name: "p1", SQL: "SELECT 1"})
	pgxTr.TracePrepareEnd(pctx, nil, pgx.TracePrepareEndData{})

	// Connect
	cfg, _ := pgx.ParseConfig("postgres://localhost:5432/mydb")
	cctx := pgxTr.TraceConnectStart(ctx, pgx.TraceConnectStartData{ConnConfig: cfg})
	pgxTr.TraceConnectEnd(cctx, pgx.TraceConnectEndData{})

	// Acquire
	actx := pgxTr.TraceAcquireStart(ctx, nil, pgxpool.TraceAcquireStartData{})
	pgxTr.TraceAcquireEnd(actx, nil, pgxpool.TraceAcquireEndData{})

	root.End(ctx)

	qRec, ok := rec.Find("SELECT")
	if !ok {
		t.Fatalf("missing SELECT span: %+v", rec.Records())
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
	insRec, ok2 := rec.Find("INSERT")
	if !ok1 || !ok2 || !tracestest.IsChild(batchRec, insRec) {
		t.Fatalf("batch child relationship broken")
	}
	if v, _ := tracestest.Attr(insRec, "db.collection.name"); v != "items" {
		t.Errorf("insert db.collection.name = %v, want items", v)
	}

	copyRec, _ := rec.Find("COPY")
	if copyRec.Err == nil {
		t.Errorf("copy err = nil, want non-nil")
	}
	if v, _ := tracestest.Attr(copyRec, "db.collection.name"); v != `"public"."events"` {
		t.Errorf("db.collection.name = %v", v)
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
		fn       func(string) (string, bool)
		wantText any
		wantOK   bool
	}{
		{
			name:     "default records SQL",
			fn:       nil,
			wantText: "SELECT 1",
			wantOK:   true,
		},
		{
			name:     "redact SQL",
			fn:       func(string) (string, bool) { return "REDACTED", true },
			wantText: "REDACTED",
			wantOK:   true,
		},
		{
			name:   "omit SQL",
			fn:     func(string) (string, bool) { return "", false },
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			pgxTr := pgxtraces.New(traces.New(rec)).WithQueryText(tt.fn)
			qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
			pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})

			qRec, ok := rec.Find("SELECT")
			if !ok {
				t.Fatal("missing SELECT span")
			}
			v, has := tracestest.Attr(qRec, "db.query.text")
			if has != tt.wantOK || (tt.wantOK && v != tt.wantText) {
				t.Fatalf("db.query.text = (%v, %v), want (%v, %v)", v, has, tt.wantText, tt.wantOK)
			}
		})
	}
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

func TestTracer_ErrorsAndSQLComments(t *testing.T) {
	tests := []struct {
		name           string
		sql            string
		err            error
		wantSpanName   string
		wantError      bool
		wantStatusCode string
	}{
		{
			name:         "line comment before SELECT",
			sql:          "-- fetch user\nSELECT * FROM users",
			wantSpanName: "SELECT",
		},
		{
			name:         "nested block comment before DELETE",
			sql:          "/* outer /* inner */ */ DELETE FROM users",
			wantSpanName: "DELETE",
		},
		{
			name:         "pgx.ErrNoRows is not a span error",
			sql:          "SELECT * FROM users WHERE id = $1",
			err:          pgx.ErrNoRows,
			wantSpanName: "SELECT",
			wantError:    false,
		},
		{
			name:           "PgError records SQLSTATE",
			sql:            "INSERT INTO users VALUES ($1)",
			err:            &pgconn.PgError{Code: "23505", Message: "duplicate key"},
			wantSpanName:   "INSERT",
			wantError:      true,
			wantStatusCode: "23505",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			pgxTr := pgxtraces.New(traces.New(rec))

			qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{
				SQL: tt.sql,
			})
			pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{
				Err: tt.err,
			})

			recs := rec.Records()
			if len(recs) != 1 {
				t.Fatalf("expected 1 span, got %d", len(recs))
			}
			sp := recs[0]
			if sp.Name != tt.wantSpanName {
				t.Errorf("name = %q, want %q", sp.Name, tt.wantSpanName)
			}
			if (sp.Err != nil) != tt.wantError {
				t.Errorf("err = %v, wantError = %v", sp.Err, tt.wantError)
			}
			if tt.wantStatusCode != "" {
				if v, _ := tracestest.Attr(sp, "db.response.status_code"); v != tt.wantStatusCode {
					t.Errorf("db.response.status_code = %v, want %q", v, tt.wantStatusCode)
				}
				if v, _ := tracestest.Attr(sp, "error.type"); v != tt.wantStatusCode {
					t.Errorf("error.type = %v, want %q", v, tt.wantStatusCode)
				}
			}
		})
	}
}

func TestTracer_CollectionExtraction(t *testing.T) {
	tests := []struct {
		sql      string
		wantCol  string
		wantHave bool
	}{
		{sql: "SELECT id FROM public.orders WHERE id = $1", wantCol: "public.orders", wantHave: true},
		{sql: `INSERT INTO "public"."users" (id) VALUES ($1)`, wantCol: `"public"."users"`, wantHave: true},
		{sql: "UPDATE ONLY accounts SET balance = $1", wantCol: "accounts", wantHave: true},
		{sql: "DELETE FROM sessions WHERE expired < now()", wantCol: "sessions", wantHave: true},
		{sql: "TRUNCATE TABLE audit_log;", wantCol: "audit_log", wantHave: true},
		{sql: "SELECT 1", wantHave: false},
		{sql: "SELECT * FROM (SELECT 1) t", wantHave: false},
	}

	for _, tt := range tests {
		t.Run(tt.sql, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			pgxTr := pgxtraces.New(traces.New(rec))
			qctx := pgxTr.TraceQueryStart(t.Context(), nil, pgx.TraceQueryStartData{SQL: tt.sql})
			pgxTr.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})

			sp := rec.Records()[0]
			got, ok := tracestest.Attr(sp, "db.collection.name")
			if ok != tt.wantHave || (tt.wantHave && got != tt.wantCol) {
				t.Fatalf("db.collection.name = (%v, %v), want (%q, %v)", got, ok, tt.wantCol, tt.wantHave)
			}
		})
	}
}
