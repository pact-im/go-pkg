package pgxtraces

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.pact.im/x/traces"
)

type (
	connectSpanKey struct{}
	acquireSpanKey struct{}
)

// TraceConnectStart implements the [pgx.ConnectTracer] interface.
func (t *Tracer) TraceConnectStart(
	ctx context.Context,
	data pgx.TraceConnectStartData,
) context.Context {
	if !t.allow(ctx, opConnect) {
		return ctx
	}
	attrs := t.connAttrs(ctx, data.ConnConfig, opConnect)
	sp := t.tracer.Start(
		ctx,
		traces.FromContext(ctx),
		traces.SpanKindClient,
		t.spanName(opConnect, dbName(data.ConnConfig)),
		attrs...,
	)
	return context.WithValue(ctx, connectSpanKey{}, sp)
}

// TraceConnectEnd implements the [pgx.ConnectTracer] interface.
func (t *Tracer) TraceConnectEnd(ctx context.Context, data pgx.TraceConnectEndData) {
	sp, _ := ctx.Value(connectSpanKey{}).(*traces.Span)
	if sp == nil {
		return
	}
	setError(sp, data.Err)
	sp.End(ctx)
}

// TraceAcquireStart implements the [pgxpool.AcquireTracer] interface.
func (t *Tracer) TraceAcquireStart(
	ctx context.Context,
	pool *pgxpool.Pool,
	_ pgxpool.TraceAcquireStartData,
) context.Context {
	if !t.allow(ctx, opAcquire) {
		return ctx
	}
	var cfg *pgx.ConnConfig
	if pool != nil {
		if pcfg := pool.Config(); pcfg != nil {
			cfg = pcfg.ConnConfig
		}
	}
	attrs := t.connAttrs(ctx, cfg, opAcquire)
	sp := t.tracer.Start(
		ctx,
		traces.FromContext(ctx),
		traces.SpanKindClient,
		t.spanName(opAcquire, dbName(cfg)),
		attrs...,
	)
	ctx = context.WithValue(ctx, acquireSpanKey{}, sp)
	return traces.NewContext(ctx, sp.Ref())
}

// TraceAcquireEnd implements the [pgxpool.AcquireTracer] interface.
func (t *Tracer) TraceAcquireEnd(
	ctx context.Context,
	_ *pgxpool.Pool,
	data pgxpool.TraceAcquireEndData,
) {
	sp, _ := ctx.Value(acquireSpanKey{}).(*traces.Span)
	if sp == nil {
		return
	}
	setError(sp, data.Err)
	sp.End(ctx)
}
