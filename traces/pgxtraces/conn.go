package pgxtraces

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"go.pact.im/x/traces"
)

// TraceConnectStart implements the [pgx.ConnectTracer] interface.
func (t *Tracer) TraceConnectStart(
	ctx context.Context,
	data pgx.TraceConnectStartData,
) context.Context {
	if t.tracer.Handler() == traces.DiscardHandler() || !t.allow(ctx, opConnect) {
		return ctx
	}
	parent := traces.FromContext(ctx)
	sp := t.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		m := makeConnMeta(data.ConnConfig)
		s.SetName(t.resolveSpanName(ctx, SpanNameInfo{
			Operation: opConnect,
			Database:  m.database,
		}))
		t.setConnAttrs(ctx, s, &m, opConnect)
	})
	return t.attachSpan(ctx, spanConnect, parent, sp)
}

// TraceConnectEnd implements the [pgx.ConnectTracer] interface.
func (t *Tracer) TraceConnectEnd(ctx context.Context, data pgx.TraceConnectEndData) {
	t.endSpan(ctx, spanConnect, data.Err)
}

// TraceAcquireStart implements the [pgxpool.AcquireTracer] interface.
func (t *Tracer) TraceAcquireStart(
	ctx context.Context,
	pool *pgxpool.Pool,
	_ pgxpool.TraceAcquireStartData,
) context.Context {
	if t.tracer.Handler() == traces.DiscardHandler() || !t.allow(ctx, opAcquire) {
		return ctx
	}
	parent := traces.FromContext(ctx)
	sp := t.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		m := t.connMetaForPool(pool)
		s.SetName(t.resolveSpanName(ctx, SpanNameInfo{
			Operation: opAcquire,
			Database:  m.database,
		}))
		t.setConnAttrs(ctx, s, m, opAcquire)
	})
	return t.attachSpan(ctx, spanAcquire, parent, sp)
}

// TraceAcquireEnd implements the [pgxpool.AcquireTracer] interface.
func (t *Tracer) TraceAcquireEnd(
	ctx context.Context,
	_ *pgxpool.Pool,
	data pgxpool.TraceAcquireEndData,
) {
	t.endSpan(ctx, spanAcquire, data.Err)
}
