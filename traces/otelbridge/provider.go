package otelbridge

import (
	"context"

	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/embedded"

	"go.pact.im/x/traces"
)

// Provider implements the [oteltrace.TracerProvider] interface backed by a
// [traces.Tracer].
type Provider struct {
	embedded.TracerProvider

	tracer *traces.Tracer
}

var _ oteltrace.TracerProvider = (*Provider)(nil)

// NewProvider returns a new [Provider] instance backed by tr.
func NewProvider(tr *traces.Tracer) *Provider {
	return &Provider{tracer: tr}
}

// Tracer implements the [oteltrace.TracerProvider] interface.
func (p *Provider) Tracer(name string, _ ...oteltrace.TracerOption) oteltrace.Tracer {
	return &tracer{
		provider: p,
		tracer:   p.tracer.WithScope(traces.Scope{Name: name}),
	}
}

type tracer struct {
	embedded.Tracer

	provider *Provider
	tracer   *traces.Tracer
}

// Start implements the [oteltrace.Tracer] interface.
func (t *tracer) Start(
	ctx context.Context,
	spanName string,
	opts ...oteltrace.SpanStartOption,
) (context.Context, oteltrace.Span) {
	cfg := oteltrace.NewSpanStartConfig(opts...)

	var parent traces.SpanRef
	if !cfg.NewRoot() {
		parent = parentFromContext(ctx)
	}

	attrs := convertAttrs(cfg.Attributes())
	sp := t.tracer.Start(
		ctx,
		parent,
		convertSpanKind(cfg.SpanKind()),
		spanName,
		attrs...,
	)
	if ts := cfg.Timestamp(); !ts.IsZero() {
		sp.SetStart(ts)
	}

	ctx = traces.NewContext(ctx, sp.Ref())
	s := &span{
		provider: t.provider,
		span:     sp,
		ctx:      ctx,
	}
	return oteltrace.ContextWithSpan(ctx, s), s
}
