package pgxtraces

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/semconv"
)

// TraceQueryStart implements the [pgx.QueryTracer] interface.
func (t *Tracer) TraceQueryStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceQueryStartData,
) context.Context {
	parent, sp, ok := t.startSQLSpan(ctx, conn, data.SQL, time.Time{})
	if !ok {
		return ctx
	}
	return t.attachSpan(ctx, spanQuery, parent, sp)
}

// TraceQueryEnd implements the [pgx.QueryTracer] interface.
func (t *Tracer) TraceQueryEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceQueryEndData,
) {
	t.endSpanWithTag(ctx, spanQuery, data.CommandTag, data.Err)
}

// TraceBatchStart implements the [pgx.BatchTracer] interface.
func (t *Tracer) TraceBatchStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceBatchStartData,
) context.Context {
	if t.tracer.Handler() == traces.DiscardHandler() || !t.allow(ctx, opBatch) {
		return ctx
	}
	parent := traces.FromContext(ctx)
	sp := t.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		m := t.connMetaForConn(conn)
		s.SetName(t.resolveSpanName(ctx, SpanNameInfo{
			Operation: opBatch,
			Database:  m.database,
		}))
		if data.Batch != nil {
			t.setConnAttrs(ctx, s, m, opBatch, traces.Int(semconv.AttrDBOperationBatchSize, data.Batch.Len()))
		} else {
			t.setConnAttrs(ctx, s, m, opBatch)
		}
	})
	return t.attachSpan(ctx, spanBatch, parent, sp)
}

// TraceBatchQuery implements the [pgx.BatchTracer] interface. It records a
// child span under the active batch span using data.ReadStartTime when
// available.
func (t *Tracer) TraceBatchQuery(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceBatchQueryData,
) {
	_, sp, ok := t.startSQLSpan(ctx, conn, data.SQL, data.ReadStartTime)
	if !ok || !sp.IsRecording() {
		return
	}
	t.finishSpanWithTag(ctx, sp, data.CommandTag, data.Err)
}

// TraceBatchEnd implements the [pgx.BatchTracer] interface.
func (t *Tracer) TraceBatchEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceBatchEndData,
) {
	t.endSpan(ctx, spanBatch, data.Err)
}

// TraceCopyFromStart implements the [pgx.CopyFromTracer] interface.
func (t *Tracer) TraceCopyFromStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceCopyFromStartData,
) context.Context {
	if t.tracer.Handler() == traces.DiscardHandler() || !t.allow(ctx, opCopy) {
		return ctx
	}
	parent := traces.FromContext(ctx)
	sp := t.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		m := t.connMetaForConn(conn)
		var col string
		if len(data.TableName) > 0 {
			col = data.TableName.Sanitize()
		}
		s.SetName(t.resolveSpanName(ctx, SpanNameInfo{
			Operation:  opCopy,
			Collection: col,
			Database:   m.database,
		}))
		if col != "" {
			t.setConnAttrs(ctx, s, m, opCopy, traces.String(semconv.AttrDBCollectionName, col))
		} else {
			t.setConnAttrs(ctx, s, m, opCopy)
		}
	})
	return t.attachSpan(ctx, spanCopyFrom, parent, sp)
}

// TraceCopyFromEnd implements the [pgx.CopyFromTracer] interface.
func (t *Tracer) TraceCopyFromEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceCopyFromEndData,
) {
	t.endSpanWithTag(ctx, spanCopyFrom, data.CommandTag, data.Err)
}

// TracePrepareStart implements the [pgx.PrepareTracer] interface.
func (t *Tracer) TracePrepareStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TracePrepareStartData,
) context.Context {
	if t.tracer.Handler() == traces.DiscardHandler() || !t.allow(ctx, opPrepare) {
		return ctx
	}
	parent := traces.FromContext(ctx)
	sp := t.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		_, col := parseSQL(data.SQL)
		t.initSQLSpan(ctx, s, conn, opPrepare, col, data.SQL)
	})
	return t.attachSpan(ctx, spanPrepare, parent, sp)
}

// TracePrepareEnd implements the [pgx.PrepareTracer] interface.
func (t *Tracer) TracePrepareEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TracePrepareEndData,
) {
	t.endSpan(ctx, spanPrepare, data.Err)
}
