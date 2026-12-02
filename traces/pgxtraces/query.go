package pgxtraces

import (
	"context"

	"github.com/jackc/pgx/v5"

	"go.pact.im/x/traces"
)

type (
	querySpanKey    struct{}
	batchSpanKey    struct{}
	copyFromSpanKey struct{}
	prepareSpanKey  struct{}
)

// TraceQueryStart implements the [pgx.QueryTracer] interface.
func (t *Tracer) TraceQueryStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceQueryStartData,
) context.Context {
	op := sqlOperation(data.SQL)
	if !t.allow(ctx, op) {
		return ctx
	}
	var cfg *pgx.ConnConfig
	if conn != nil {
		cfg = conn.Config()
	}
	attrs := t.connAttrs(ctx, cfg, op)
	if col := sqlCollection(op, data.SQL); col != "" {
		attrs = append(attrs, traces.String(attrDBCollectionName, col))
	}
	if text, ok := t.queryText(data.SQL); ok {
		attrs = append(attrs, traces.String(attrDBQueryText, text))
	}
	sp := t.tracer.Start(
		ctx,
		traces.FromContext(ctx),
		traces.SpanKindClient,
		t.spanName(op, dbName(cfg)),
		attrs...,
	)
	return context.WithValue(ctx, querySpanKey{}, sp)
}

// TraceQueryEnd implements the [pgx.QueryTracer] interface.
func (t *Tracer) TraceQueryEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceQueryEndData,
) {
	sp, _ := ctx.Value(querySpanKey{}).(*traces.Span)
	if sp == nil {
		return
	}
	if data.Err != nil {
		setError(sp, data.Err)
	} else {
		sp.SetAttrs(traces.Int64(attrDBReturnedRows, data.CommandTag.RowsAffected()))
	}
	sp.End(ctx)
}

// TraceBatchStart implements the [pgx.BatchTracer] interface.
func (t *Tracer) TraceBatchStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceBatchStartData,
) context.Context {
	if !t.allow(ctx, opBatch) {
		return ctx
	}
	var cfg *pgx.ConnConfig
	if conn != nil {
		cfg = conn.Config()
	}
	attrs := t.connAttrs(ctx, cfg, opBatch)
	if data.Batch != nil {
		attrs = append(attrs, traces.Int(attrDBBatchSize, data.Batch.Len()))
	}
	sp := t.tracer.Start(
		ctx,
		traces.FromContext(ctx),
		traces.SpanKindClient,
		t.spanName(opBatch, dbName(cfg)),
		attrs...,
	)
	return context.WithValue(ctx, batchSpanKey{}, sp)
}

// TraceBatchQuery implements the [pgx.BatchTracer] interface. It records a
// child span under the active batch span using data.ReadStartTime when
// available.
func (t *Tracer) TraceBatchQuery(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceBatchQueryData,
) {
	op := sqlOperation(data.SQL)
	if !t.allow(ctx, op) {
		return
	}
	parent := traces.FromContext(ctx)
	if batchSp, ok := ctx.Value(batchSpanKey{}).(*traces.Span); ok && batchSp != nil {
		parent = batchSp.Ref()
	}
	var cfg *pgx.ConnConfig
	if conn != nil {
		cfg = conn.Config()
	}
	attrs := t.connAttrs(ctx, cfg, op)
	if col := sqlCollection(op, data.SQL); col != "" {
		attrs = append(attrs, traces.String(attrDBCollectionName, col))
	}
	if text, ok := t.queryText(data.SQL); ok {
		attrs = append(attrs, traces.String(attrDBQueryText, text))
	}
	sp := t.tracer.Start(
		ctx,
		parent,
		traces.SpanKindClient,
		t.spanName(op, dbName(cfg)),
		attrs...,
	)
	if !data.ReadStartTime.IsZero() {
		sp.SetStart(data.ReadStartTime)
	}
	if data.Err != nil {
		setError(sp, data.Err)
	} else {
		sp.SetAttrs(traces.Int64(attrDBReturnedRows, data.CommandTag.RowsAffected()))
	}
	sp.End(ctx)
}

// TraceBatchEnd implements the [pgx.BatchTracer] interface.
func (t *Tracer) TraceBatchEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceBatchEndData,
) {
	sp, _ := ctx.Value(batchSpanKey{}).(*traces.Span)
	if sp == nil {
		return
	}
	setError(sp, data.Err)
	sp.End(ctx)
}

// TraceCopyFromStart implements the [pgx.CopyFromTracer] interface.
func (t *Tracer) TraceCopyFromStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TraceCopyFromStartData,
) context.Context {
	if !t.allow(ctx, opCopy) {
		return ctx
	}
	var cfg *pgx.ConnConfig
	if conn != nil {
		cfg = conn.Config()
	}
	attrs := t.connAttrs(ctx, cfg, opCopy)
	if len(data.TableName) > 0 {
		attrs = append(attrs, traces.String(attrDBCollectionName, data.TableName.Sanitize()))
	}
	sp := t.tracer.Start(
		ctx,
		traces.FromContext(ctx),
		traces.SpanKindClient,
		t.spanName(opCopy, dbName(cfg)),
		attrs...,
	)
	return context.WithValue(ctx, copyFromSpanKey{}, sp)
}

// TraceCopyFromEnd implements the [pgx.CopyFromTracer] interface.
func (t *Tracer) TraceCopyFromEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TraceCopyFromEndData,
) {
	sp, _ := ctx.Value(copyFromSpanKey{}).(*traces.Span)
	if sp == nil {
		return
	}
	if data.Err != nil {
		setError(sp, data.Err)
	} else {
		sp.SetAttrs(traces.Int64(attrDBReturnedRows, data.CommandTag.RowsAffected()))
	}
	sp.End(ctx)
}

// TracePrepareStart implements the [pgx.PrepareTracer] interface.
func (t *Tracer) TracePrepareStart(
	ctx context.Context,
	conn *pgx.Conn,
	data pgx.TracePrepareStartData,
) context.Context {
	if !t.allow(ctx, opPrepare) {
		return ctx
	}
	var cfg *pgx.ConnConfig
	if conn != nil {
		cfg = conn.Config()
	}
	attrs := t.connAttrs(ctx, cfg, opPrepare)
	if text, ok := t.queryText(data.SQL); ok {
		attrs = append(attrs, traces.String(attrDBQueryText, text))
	}
	sp := t.tracer.Start(
		ctx,
		traces.FromContext(ctx),
		traces.SpanKindClient,
		t.spanName(opPrepare, dbName(cfg)),
		attrs...,
	)
	return context.WithValue(ctx, prepareSpanKey{}, sp)
}

// TracePrepareEnd implements the [pgx.PrepareTracer] interface.
func (t *Tracer) TracePrepareEnd(
	ctx context.Context,
	_ *pgx.Conn,
	data pgx.TracePrepareEndData,
) {
	sp, _ := ctx.Value(prepareSpanKey{}).(*traces.Span)
	if sp == nil {
		return
	}
	setError(sp, data.Err)
	sp.End(ctx)
}
