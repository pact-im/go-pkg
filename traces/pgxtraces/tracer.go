package pgxtraces

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.pact.im/x/traces"
)

const scopeName = "go.pact.im/x/traces/pgxtraces"

const (
	attrDBSystemName         = "db.system.name"
	attrDBNamespace          = "db.namespace"
	attrDBOperationName      = "db.operation.name"
	attrDBQueryText          = "db.query.text"
	attrDBCollectionName     = "db.collection.name"
	attrDBBatchSize          = "db.operation.batch.size"
	attrDBReturnedRows       = "db.response.returned_rows"
	attrDBResponseStatusCode = "db.response.status_code"
	attrServerAddress        = "server.address"
	attrServerPort           = "server.port"
	attrErrorType            = "error.type"
	dbSystemPostgreSQL       = "postgresql"
)

const (
	opBatch   = "BATCH"
	opCopy    = "COPY"
	opPrepare = "PREPARE"
	opConnect = "CONNECT"
	opAcquire = "ACQUIRE"
)

// Tracer traces pgx v5 operations using [traces.Tracer]. It implements
// [pgx.QueryTracer], [pgx.BatchTracer], [pgx.CopyFromTracer],
// [pgx.PrepareTracer], [pgx.ConnectTracer], and [pgxpool.AcquireTracer].
//
// Assign a Tracer to [pgx.ConnConfig.Tracer] (or pgxpool.Config.ConnConfig.Tracer).
// Query arguments are never recorded; SQL text is recorded in db.query.text by
// default and can be redacted or omitted via [Tracer.WithQueryText].
// [pgx.ErrNoRows] is not marked as a span error.
type Tracer struct {
	tracer    *traces.Tracer
	filter    func(ctx context.Context, op string) bool
	queryText func(sql string) (string, bool)
	spanName  func(op, db string) string
	attrs     func(ctx context.Context) []traces.Attr
}

var (
	_ pgx.QueryTracer       = (*Tracer)(nil)
	_ pgx.BatchTracer       = (*Tracer)(nil)
	_ pgx.CopyFromTracer    = (*Tracer)(nil)
	_ pgx.PrepareTracer     = (*Tracer)(nil)
	_ pgx.ConnectTracer     = (*Tracer)(nil)
	_ pgxpool.AcquireTracer = (*Tracer)(nil)
)

// New returns a new [Tracer] instance using tr.
func New(tr *traces.Tracer) *Tracer {
	return &Tracer{
		tracer:    tr.WithScope(traces.Scope{Name: scopeName}),
		queryText: defaultQueryText,
		spanName:  defaultSpanName,
	}
}

// WithFilter returns a [Tracer] that only traces operations for which f returns
// true. The op argument is the uppercased SQL verb (such as "SELECT") or one of
// "BATCH", "COPY", "PREPARE", "CONNECT", or "ACQUIRE". If f is nil, all
// operations are traced.
func (t *Tracer) WithFilter(f func(ctx context.Context, op string) bool) *Tracer {
	c := *t
	c.filter = f
	return &c
}

// WithQueryText returns a [Tracer] using f to transform or filter SQL text
// before recording it in db.query.text. Returning ok == false omits
// db.query.text. If f is nil, it restores recording the SQL string as-is.
func (t *Tracer) WithQueryText(f func(sql string) (text string, ok bool)) *Tracer {
	if f == nil {
		f = defaultQueryText
	}
	c := *t
	c.queryText = f
	return &c
}

// WithSpanName returns a [Tracer] using f to compute the span name from the
// operation and database namespace. If f is nil, it restores the default
// "{op} {db}" naming.
func (t *Tracer) WithSpanName(f func(op, db string) string) *Tracer {
	if f == nil {
		f = defaultSpanName
	}
	c := *t
	c.spanName = f
	return &c
}

// WithAttrs returns a [Tracer] using f to attach additional start-time
// attributes for each operation. If f is nil, only default attributes are
// added.
func (t *Tracer) WithAttrs(f func(ctx context.Context) []traces.Attr) *Tracer {
	c := *t
	c.attrs = f
	return &c
}

func (t *Tracer) connAttrs(
	ctx context.Context,
	cfg *pgx.ConnConfig,
	op string,
) []traces.Attr {
	attrs := []traces.Attr{
		traces.String(attrDBSystemName, dbSystemPostgreSQL),
	}
	if op != "" {
		attrs = append(attrs, traces.String(attrDBOperationName, op))
	}
	if cfg != nil {
		if cfg.Database != "" {
			attrs = append(attrs, traces.String(attrDBNamespace, cfg.Database))
		}
		if cfg.Host != "" {
			attrs = append(attrs, traces.String(attrServerAddress, cfg.Host))
		}
		if cfg.Port != 0 {
			attrs = append(attrs, traces.Int(attrServerPort, int(cfg.Port)))
		}
	}
	if t.attrs != nil {
		attrs = append(attrs, t.attrs(ctx)...)
	}
	return attrs
}

func defaultQueryText(sql string) (string, bool) {
	if sql == "" {
		return "", false
	}
	return sql, true
}

func defaultSpanName(op, db string) string {
	switch {
	case op != "" && db != "":
		return op + " " + db
	case op != "":
		return op
	case db != "":
		return db
	default:
		return dbSystemPostgreSQL
	}
}

func dbName(cfg *pgx.ConnConfig) string {
	if cfg == nil {
		return ""
	}
	return cfg.Database
}

func (t *Tracer) allow(ctx context.Context, op string) bool {
	return t.filter == nil || t.filter(ctx, op)
}

func setError(sp *traces.Span, err error) {
	if err == nil || errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code != "" {
		sp.SetAttrs(
			traces.String(attrDBResponseStatusCode, pgErr.Code),
			traces.String(attrErrorType, pgErr.Code),
		)
	} else {
		sp.SetAttrs(traces.String(attrErrorType, fmt.Sprintf("%T", err)))
	}
	sp.SetError(err)
}

func sqlOperation(sql string) string {
	sql = skipSQLComments(sql)
	if i := strings.IndexAny(sql, " \t\n\r("); i > 0 {
		sql = sql[:i]
	}
	return strings.ToUpper(sql)
}

// sqlCollection extracts the target table name for common single-target SQL
// statements (SELECT/DELETE ... FROM <table>, INSERT INTO <table>,
// UPDATE <table>, TRUNCATE [TABLE] <table>). It returns "" for subqueries,
// CTEs, or unrecognized syntax.
func sqlCollection(op, sql string) string {
	s := skipSQLComments(sql)
	if s == "" {
		return ""
	}
	var rest string
	switch op {
	case "SELECT", "DELETE":
		rest = afterSQLKeyword(s, "FROM")
	case "INSERT":
		rest = afterSQLKeyword(s, "INTO")
	case "UPDATE":
		_, rest = nextSQLToken(s)
	case "TRUNCATE":
		_, rest = nextSQLToken(s)
		if tok, after := nextSQLToken(rest); strings.EqualFold(tok, "TABLE") {
			rest = after
		}
	default:
		return ""
	}
	if rest == "" {
		return ""
	}
	tok, after := nextSQLToken(rest)
	if strings.EqualFold(tok, "ONLY") {
		tok, _ = nextSQLToken(after)
	}
	if tok == "" || strings.HasPrefix(tok, "(") {
		return ""
	}
	return strings.TrimRight(tok, ",;(")
}

func afterSQLKeyword(s, kw string) string {
	for s != "" {
		tok, rest := nextSQLToken(s)
		if tok == "" {
			return ""
		}
		if strings.EqualFold(tok, kw) {
			return rest
		}
		s = rest
	}
	return ""
}

func nextSQLToken(s string) (tok, rest string) {
	s = skipSQLComments(s)
	if s == "" {
		return "", ""
	}
	i := 0
	inQuote := false
	for i < len(s) {
		c := s[i]
		if c == '"' {
			inQuote = !inQuote
			i++
			continue
		}
		if !inQuote && (c == ' ' || c == '\t' || c == '\n' || c == '\r') {
			break
		}
		i++
	}
	return s[:i], s[i:]
}

func skipSQLComments(s string) string {
	for {
		s = strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(s, "--"):
			_, rest, ok := strings.Cut(s, "\n")
			if !ok {
				return ""
			}
			s = rest
		case strings.HasPrefix(s, "/*"):
			depth := 1
			i := 2
			for i < len(s) && depth > 0 {
				if i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
					depth++
					i += 2
					continue
				}
				if i+1 < len(s) && s[i] == '*' && s[i+1] == '/' {
					depth--
					i += 2
					continue
				}
				i++
			}
			if depth > 0 {
				return ""
			}
			s = s[i:]
		default:
			return s
		}
	}
}
