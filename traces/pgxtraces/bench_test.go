package pgxtraces

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.pact.im/x/traces"
)

func dialBenchPGConn(b *testing.B, dsn string) *pgx.Conn {
	b.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		b.Fatal(err)
	}
	cfg.TLSConfig = nil
	cfg.LookupFunc = func(context.Context, string) ([]string, error) {
		return []string{"127.0.0.1"}, nil
	}
	var wg sync.WaitGroup
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		clientConn, serverConn := net.Pipe()
		b.Cleanup(func() {
			_ = serverConn.Close()
			wg.Wait()
		})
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
			handshake := []byte{'R', 0, 0, 0, 8, 0, 0, 0, 0, 'Z', 0, 0, 0, 5, 'I'}
			_, _ = serverConn.Write(handshake)
			_, _ = io.Copy(io.Discard, serverConn)
		})
		return clientConn, nil
	}
	conn, err := pgx.ConnectConfig(b.Context(), cfg)
	if err != nil {
		b.Fatalf("ConnectConfig: %v", err)
	}
	b.Cleanup(func() { _ = conn.Close(context.WithoutCancel(b.Context())) })
	return conn
}

func BenchmarkParseSQL(b *testing.B) {
	const (
		simpleSQL = "-- name: GetUser :one\nSELECT id, email FROM users WHERE id = $1"
		cteSQL    = `WITH RECURSIVE tree(id, parent_id) AS (
			SELECT id, parent_id FROM nodes WHERE parent_id IS NULL
			UNION ALL
			SELECT n.id, n.parent_id FROM nodes n JOIN tree t ON n.parent_id = t.id
		)
		UPDATE nodes SET active = true FROM tree WHERE nodes.id = tree.id`
		extractSQL = "SELECT EXTRACT(YEAR FROM created_at), TRIM(BOTH ' ' FROM name) FROM orders WHERE id = $1"
	)

	b.Run("Simple", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = parseSQL(simpleSQL)
		}
	})

	b.Run("CTE_Recursive", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = parseSQL(cteSQL)
		}
	})

	b.Run("ExtractFrom", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = parseSQL(extractSQL)
		}
	})

	ctx := b.Context()
	b.Run("SQLCQueryName", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = SQLCQueryName(ctx, simpleSQL)
		}
	})
}

func BenchmarkTraceQuery(b *testing.B) {
	const dsn = "postgres://db.internal:5432/appdb"
	ctx := b.Context()
	noop := traces.HandlerFunc(func(context.Context, traces.Record) error { return nil })
	startData := pgx.TraceQueryStartData{
		SQL: "-- name: GetUser :one\nSELECT id, email FROM users WHERE id = $1",
	}
	endData := pgx.TraceQueryEndData{
		CommandTag: pgconn.NewCommandTag("SELECT 1"),
	}

	b.Run("NilConn", func(b *testing.B) {
		pgxTr := New(traces.New(noop)).WithQuerySummary(SQLCQueryName)
		b.ReportAllocs()
		for b.Loop() {
			qctx := pgxTr.TraceQueryStart(ctx, nil, startData)
			pgxTr.TraceQueryEnd(qctx, nil, endData)
		}
	})

	b.Run("RealConn_CustomDataCache", func(b *testing.B) {
		conn := dialBenchPGConn(b, dsn)
		pgxTr := New(traces.New(noop)).WithQuerySummary(SQLCQueryName)
		// Warm the CustomData cache once.
		qctx := pgxTr.TraceQueryStart(ctx, conn, startData)
		pgxTr.TraceQueryEnd(qctx, conn, endData)
		b.ReportAllocs()
		for b.Loop() {
			qctx := pgxTr.TraceQueryStart(ctx, conn, startData)
			pgxTr.TraceQueryEnd(qctx, conn, endData)
		}
	})

	b.Run("RealConn_WithConnConfig", func(b *testing.B) {
		conn := dialBenchPGConn(b, dsn)
		pgxTr := New(traces.New(noop)).
			WithConnConfig(conn.Config()).
			WithQuerySummary(SQLCQueryName).
			WithSpanInit(func(_ context.Context, s *traces.SpanInit) {
				s.SetAttrs(traces.String("pool", "primary"))
			})
		b.ReportAllocs()
		for b.Loop() {
			qctx := pgxTr.TraceQueryStart(ctx, conn, startData)
			pgxTr.TraceQueryEnd(qctx, conn, endData)
		}
	})

	b.Run("Unsampled", func(b *testing.B) {
		unsampledCtx := traces.NewContext(ctx, traces.SpanRef{
			TraceID: traces.TraceID{15: 1},
			SpanID:  traces.SpanID{7: 2},
			Sampled: false,
		})
		pgxTr := New(traces.New(noop)).WithQuerySummary(SQLCQueryName).WithQueryText(RawQueryText)
		b.ReportAllocs()
		for b.Loop() {
			qctx := pgxTr.TraceQueryStart(unsampledCtx, nil, startData)
			pgxTr.TraceQueryEnd(qctx, nil, endData)
		}
	})

	b.Run("Discard", func(b *testing.B) {
		pgxTr := New(traces.New(traces.DiscardHandler()))
		b.ReportAllocs()
		for b.Loop() {
			qctx := pgxTr.TraceQueryStart(ctx, nil, startData)
			pgxTr.TraceQueryEnd(qctx, nil, endData)
		}
	})
}

func BenchmarkTraceAcquire(b *testing.B) {
	ctx := b.Context()
	noop := traces.HandlerFunc(func(context.Context, traces.Record) error { return nil })
	poolCfg, err := pgxpool.ParseConfig("postgres://db.internal:5432/appdb")
	if err != nil {
		b.Fatal(err)
	}
	poolCfg.MinConns = 0
	pool, err := pgxpool.NewWithConfig(b.Context(), poolCfg)
	if err != nil {
		b.Fatal(err)
	}
	defer pool.Close()

	b.Run("Default", func(b *testing.B) {
		pgxTr := New(traces.New(noop))
		b.ReportAllocs()
		for b.Loop() {
			actx := pgxTr.TraceAcquireStart(ctx, pool, pgxpool.TraceAcquireStartData{})
			pgxTr.TraceAcquireEnd(actx, pool, pgxpool.TraceAcquireEndData{})
		}
	})

	b.Run("WithConnConfig", func(b *testing.B) {
		pgxTr := New(traces.New(noop)).WithConnConfig(poolCfg.ConnConfig)
		b.ReportAllocs()
		for b.Loop() {
			actx := pgxTr.TraceAcquireStart(ctx, pool, pgxpool.TraceAcquireStartData{})
			pgxTr.TraceAcquireEnd(actx, pool, pgxpool.TraceAcquireEndData{})
		}
	})
}
