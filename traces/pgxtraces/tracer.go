package pgxtraces

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/semconv"
	"go.pact.im/x/traces/internal/spanctx"
)

const scopeName = "go.pact.im/x/traces/pgxtraces"

// connMetaKey is the key under which *connMeta is cached inside
// pgconn.PgConn.CustomData() so per-query tracing avoids calling conn.Config()
// (which deep-copies TLSConfig, RuntimeParams, and Fallbacks on every call).
const connMetaKey = "go.pact.im/x/traces/pgxtraces.connMeta"

// attrPGXRowsAffected is a non-standard pgxtraces attribute recording the
// affected row count for DML and COPY commands (INSERT, UPDATE, DELETE, MERGE,
// COPY). OpenTelemetry database semantic conventions reserve
// db.response.returned_rows strictly for SELECT queries.
const attrPGXRowsAffected = "pgx.rows_affected"

const (
	opBatch   = "BATCH"
	opCopy    = "COPY"
	opPrepare = "PREPARE"
	opConnect = "CONNECT"
	opAcquire = "ACQUIRE"
)

// SpanNameInfo contains the parsed context passed to [Tracer.WithSpanName] to
// compute a span’s name.
type SpanNameInfo struct {
	// Operation is the uppercased SQL verb (such as "SELECT") or one of
	// "BATCH", "COPY", "PREPARE", "CONNECT", or "ACQUIRE".
	Operation string
	// Collection is the target table name (db.collection.name), if recognized.
	Collection string
	// Database is the database name (db.namespace), if available.
	Database string
	// Summary is the query summary (db.query.summary), if extracted via
	// [Tracer.WithQuerySummary].
	Summary string
	// SQL is the raw SQL statement, when applicable.
	SQL string
}

// Tracer traces pgx v5 operations using [traces.Tracer]. It implements
// [pgx.QueryTracer], [pgx.BatchTracer], [pgx.CopyFromTracer],
// [pgx.PrepareTracer], [pgx.ConnectTracer], and [pgxpool.AcquireTracer].
// Construct one with [New]; it is immutable and safe for concurrent use.
//
// When composing with [github.com/jackc/pgx/v5/multitracer.New], place
// pgxtraces first so downstream tracers observe the active [traces.SpanRef].
// Alongside OpenTelemetry database attributes (including
// db.response.returned_rows for SELECT), Tracer records pgx.rows_affected for
// INSERT, UPDATE, DELETE, MERGE, and COPY commands.
type Tracer struct {
	tracer       *traces.Tracer
	connMeta     *connMeta
	filter       func(ctx context.Context, op string) bool
	queryText    func(ctx context.Context, sql string) (string, bool)
	querySummary func(ctx context.Context, sql string) string
	spanName     func(ctx context.Context, info SpanNameInfo) string
	isError      func(ctx context.Context, err error) bool
	spanInit     func(ctx context.Context, s *traces.SpanInit)
	// Per-instance non-zero-sized context keys isolate spans across distinct
	// Tracer instances (e.g. via multitracer.New) while boxing as a single
	// pointer with zero allocations.
	keys [spanKindCount]spanKey
}

var (
	_ pgx.QueryTracer       = (*Tracer)(nil)
	_ pgx.BatchTracer       = (*Tracer)(nil)
	_ pgx.CopyFromTracer    = (*Tracer)(nil)
	_ pgx.PrepareTracer     = (*Tracer)(nil)
	_ pgx.ConnectTracer     = (*Tracer)(nil)
	_ pgxpool.AcquireTracer = (*Tracer)(nil)
)

// New returns a new [Tracer] instance using tr. It panics if tr is nil.
func New(tr *traces.Tracer) *Tracer {
	if tr == nil {
		panic("pgxtraces: nil Tracer")
	}
	return &Tracer{
		tracer: tr.WithScope(traces.Scope{Name: scopeName, SchemaURL: semconv.SchemaURL}),
	}
}

// WithConnConfig returns a [Tracer] using precomputed connection metadata from
// cfg for query, batch, copy, prepare, and acquire spans (recommended with
// [pgxpool.Config.ConnConfig]). [Tracer.TraceConnectStart] still reads
// data.ConnConfig; pass nil if BeforeConnect varies host, port, or database
// dynamically.
func (t *Tracer) WithConnConfig(cfg *pgx.ConnConfig) *Tracer {
	c := *t
	if cfg == nil {
		c.connMeta = nil
	} else {
		m := makeConnMeta(cfg)
		c.connMeta = &m
	}
	return &c
}

// WithFilter returns a [Tracer] that only traces operations for which f returns
// true. The op argument is the uppercased SQL verb (such as "SELECT"), "" for
// SQL statements without a recognized leading verb, or one of "BATCH", "COPY",
// "PREPARE", "CONNECT", or "ACQUIRE". f is not called when the underlying
// [traces.Tracer] uses [traces.DiscardHandler]. If f is nil, all operations
// are traced.
func (t *Tracer) WithFilter(f func(ctx context.Context, op string) bool) *Tracer {
	c := *t
	c.filter = f
	return &c
}

// WithQueryText returns a [Tracer] using f to transform or filter SQL text
// before recording it in db.query.text. Returning ok == false (or passing a nil
// f) omits db.query.text. Pass [RawQueryText] to record non-empty SQL as-is.
func (t *Tracer) WithQueryText(f func(ctx context.Context, sql string) (text string, ok bool)) *Tracer {
	c := *t
	c.queryText = f
	return &c
}

// RawQueryText is a [Tracer.WithQueryText] function that records non-empty SQL
// statements verbatim in db.query.text.
func RawQueryText(_ context.Context, sql string) (string, bool) {
	return sql, sql != ""
}

// WithQuerySummary returns a [Tracer] using f to extract db.query.summary from
// SQL statements (for example [SQLCQueryName]). If f is nil, db.query.summary
// is not recorded.
func (t *Tracer) WithQuerySummary(f func(ctx context.Context, sql string) string) *Tracer {
	c := *t
	c.querySummary = f
	return &c
}

// WithSpanName returns a [Tracer] using f to compute the span name from
// [SpanNameInfo]. If f is nil or returns "", the default OpenTelemetry
// Database Semantic Conventions fallback order is used:
//
//   - "{Summary}" (or "PREPARE {Summary}" for prepare spans)
//   - "{Operation} {Collection}" or "{Operation} {Database}"
//   - "{Operation}"
//   - "{Collection}" or "{Database}"
//   - "postgresql"
func (t *Tracer) WithSpanName(f func(ctx context.Context, info SpanNameInfo) string) *Tracer {
	c := *t
	c.spanName = f
	return &c
}

// WithErrorFilter returns a [Tracer] using f to decide whether a non-nil error
// marks a span as errored. Note that f replaces the default predicate
// completely (including ignoring [pgx.ErrNoRows]), and [*pgconn.PgError]
// SQLSTATE codes are still recorded in db.response.status_code even when f
// returns false. If f is nil, it restores ignoring [pgx.ErrNoRows].
func (t *Tracer) WithErrorFilter(f func(ctx context.Context, err error) bool) *Tracer {
	c := *t
	c.isError = f
	return &c
}

// WithSpanInit returns a [Tracer] calling f during span initialization when
// needed for sampling or recording, after default start attributes are set.
func (t *Tracer) WithSpanInit(f func(ctx context.Context, s *traces.SpanInit)) *Tracer {
	c := *t
	c.spanInit = f
	return &c
}

// connMeta holds the immutable connection-level attributes derived from a
// pgx.ConnConfig.
type connMeta struct {
	database string
	attrs    [4]traces.Attr
	nAttrs   uint8
}

var defaultConnMeta = makeConnMeta(nil)

func makeConnMeta(cfg *pgx.ConnConfig) connMeta {
	m := connMeta{
		attrs:  [4]traces.Attr{traces.String(semconv.AttrDBSystemName, semconv.DBSystemPostgreSQL)},
		nAttrs: 1,
	}
	if cfg == nil {
		return m
	}
	m.database = cfg.Database
	if cfg.Database != "" {
		m.attrs[m.nAttrs] = traces.String(semconv.AttrDBNamespace, cfg.Database)
		m.nAttrs++
	}
	if cfg.Host != "" {
		m.attrs[m.nAttrs] = traces.String(semconv.AttrServerAddress, cfg.Host)
		m.nAttrs++
		// Omit server.port for Unix domain socket paths (pgx still fills the
		// default TCP port 5432 in ConnConfig.Port).
		if cfg.Port != 0 && !strings.HasPrefix(cfg.Host, "/") {
			m.attrs[m.nAttrs] = traces.Int(semconv.AttrServerPort, int(cfg.Port))
			m.nAttrs++
		}
	}
	return m
}

func (t *Tracer) connMetaForConn(conn *pgx.Conn) *connMeta {
	if t.connMeta != nil {
		return t.connMeta
	}
	if conn == nil {
		return &defaultConnMeta
	}
	// pgconn.ConnectConfig initializes CustomData on every live connection,
	// and *pgx.Conn is single-goroutine by contract, so caching *connMeta in
	// CustomData avoids conn.Config()'s deep copy on every subsequent query.
	cd := conn.PgConn().CustomData()
	if m, ok := cd[connMetaKey].(*connMeta); ok {
		return m
	}
	m := makeConnMeta(conn.Config())
	if cd != nil {
		cd[connMetaKey] = &m
	}
	return &m
}

func (t *Tracer) connMetaForPool(pool *pgxpool.Pool) *connMeta {
	if t.connMeta != nil {
		return t.connMeta
	}
	if pool != nil {
		m := makeConnMeta(pool.Config().ConnConfig)
		return &m
	}
	return &defaultConnMeta
}

func appendConnMetaAttrs(dst []traces.Attr, m *connMeta, op string) []traces.Attr {
	dst = append(dst, m.attrs[:m.nAttrs]...)
	if op != "" {
		dst = append(dst, traces.String(semconv.AttrDBOperationName, op))
	}
	return dst
}

func (t *Tracer) setConnAttrs(
	ctx context.Context,
	s *traces.SpanInit,
	m *connMeta,
	op string,
	extra ...traces.Attr,
) {
	var buf [6]traces.Attr
	attrs := appendConnMetaAttrs(buf[:0], m, op)
	attrs = append(attrs, extra...)
	s.SetAttrs(attrs...)
	if t.spanInit != nil {
		t.spanInit(ctx, s)
	}
}

func (t *Tracer) initSQLSpan(
	ctx context.Context,
	s *traces.SpanInit,
	conn *pgx.Conn,
	op, col, sql string,
) {
	m := t.connMetaForConn(conn)
	var buf [8]traces.Attr
	attrs := appendConnMetaAttrs(buf[:0], m, op)
	if col != "" {
		attrs = append(attrs, traces.String(semconv.AttrDBCollectionName, col))
	}
	var summary string
	if t.querySummary != nil {
		summary = t.querySummary(ctx, sql)
		if summary != "" {
			attrs = append(attrs, traces.String(semconv.AttrDBQuerySummary, summary))
		}
	}
	if t.queryText != nil {
		if text, ok := t.queryText(ctx, sql); ok {
			attrs = append(attrs, traces.String(semconv.AttrDBQueryText, text))
		}
	}
	s.SetName(t.resolveSpanName(ctx, SpanNameInfo{
		Operation:  op,
		Collection: col,
		Database:   m.database,
		Summary:    summary,
		SQL:        sql,
	}))
	s.SetAttrs(attrs...)
	if t.spanInit != nil {
		t.spanInit(ctx, s)
	}
}

func (t *Tracer) startSQLSpan(
	ctx context.Context,
	conn *pgx.Conn,
	sql string,
	startTime time.Time,
) (parent traces.SpanRef, sp *traces.Span, ok bool) {
	if t.tracer.Handler() == traces.DiscardHandler() {
		return traces.SpanRef{}, nil, false
	}
	var parsedOp, parsedCol string
	var parsed bool
	if t.filter != nil {
		parsedOp, parsedCol = parseSQL(sql)
		parsed = true
		if !t.filter(ctx, parsedOp) {
			return traces.SpanRef{}, nil, false
		}
	}
	parent = traces.FromContext(ctx)
	sp = t.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		op, col := parsedOp, parsedCol
		if !parsed {
			op, col = parseSQL(sql)
		}
		if !startTime.IsZero() {
			s.SetStart(startTime)
		}
		t.initSQLSpan(ctx, s, conn, op, col, sql)
	})
	return parent, sp, true
}

func (t *Tracer) endSpan(ctx context.Context, kind spanKind, err error) {
	sp, ok := spanctx.Span[*traces.Span](ctx, &t.keys[kind])
	if !ok || sp == nil {
		return
	}
	t.setError(ctx, sp, err)
	sp.End(ctx)
}

func (t *Tracer) finishSpanWithTag(ctx context.Context, sp *traces.Span, tag pgconn.CommandTag, err error) {
	if !t.setError(ctx, sp, err) {
		switch {
		case tag.Select():
			sp.SetAttrs(traces.Int64(semconv.AttrDBResponseReturnedRows, tag.RowsAffected()))
		case isAffectedRowsTag(tag):
			sp.SetAttrs(traces.Int64(attrPGXRowsAffected, tag.RowsAffected()))
		}
	}
	sp.End(ctx)
}

func isAffectedRowsTag(tag pgconn.CommandTag) bool {
	if tag.Insert() || tag.Update() || tag.Delete() {
		return true
	}
	s := tag.String()
	return strings.HasPrefix(s, "MERGE ") || strings.HasPrefix(s, "COPY ")
}

func (t *Tracer) endSpanWithTag(ctx context.Context, kind spanKind, tag pgconn.CommandTag, err error) {
	sp, ok := spanctx.Span[*traces.Span](ctx, &t.keys[kind])
	if !ok || sp == nil {
		return
	}
	t.finishSpanWithTag(ctx, sp, tag, err)
}

func (t *Tracer) resolveSpanName(ctx context.Context, info SpanNameInfo) string {
	if t.spanName != nil {
		if n := t.spanName(ctx, info); n != "" {
			return n
		}
	}
	return defaultSpanName(info)
}

func defaultSpanName(info SpanNameInfo) string {
	if info.Summary != "" {
		if info.Operation == opPrepare {
			return opPrepare + " " + info.Summary
		}
		return info.Summary
	}
	target := cmp.Or(info.Collection, info.Database)
	switch {
	case info.Operation != "" && target != "":
		return info.Operation + " " + target
	case info.Operation != "":
		return info.Operation
	case target != "":
		return target
	default:
		return semconv.DBSystemPostgreSQL
	}
}

func (t *Tracer) checkError(ctx context.Context, err error) bool {
	if t.isError != nil {
		return t.isError(ctx, err)
	}
	return !errors.Is(err, pgx.ErrNoRows)
}

func (t *Tracer) allow(ctx context.Context, op string) bool {
	return t.filter == nil || t.filter(ctx, op)
}

type (
	spanKey  struct{ _ byte }
	spanKind uint8
)

const (
	spanQuery spanKind = iota
	spanBatch
	spanCopyFrom
	spanPrepare
	spanConnect
	spanAcquire
	spanKindCount
)

func (t *Tracer) attachSpan(
	ctx context.Context,
	kind spanKind,
	parent traces.SpanRef,
	sp *traces.Span,
) context.Context {
	// Only store the *traces.Span for End hooks when recording; non-recording
	// (unsampled) spans still propagate their SpanRef in ctx for downstream calls.
	if sp.IsRecording() {
		return spanctx.WithSpan(ctx, &t.keys[kind], sp)
	}
	if ref := sp.Ref(); ref != parent {
		return traces.NewContext(ctx, ref)
	}
	return ctx
}

func (t *Tracer) setError(ctx context.Context, sp *traces.Span, err error) bool {
	if err == nil {
		return false
	}
	pgErr, isPgErr := errors.AsType[*pgconn.PgError](err)
	hasPgCode := isPgErr && pgErr != nil && pgErr.Code != ""
	if !t.checkError(ctx, err) {
		if hasPgCode {
			sp.SetAttrs(traces.String(semconv.AttrDBResponseStatusCode, pgErr.Code))
		}
		return false
	}
	if hasPgCode {
		sp.SetAttrs(
			traces.String(semconv.AttrDBResponseStatusCode, pgErr.Code),
			traces.String(semconv.AttrErrorType, pgErr.Code),
		)
	} else {
		sp.SetAttrs(traces.String(semconv.AttrErrorType, semconv.ErrorType(err)))
	}
	sp.SetError(err)
	return true
}
