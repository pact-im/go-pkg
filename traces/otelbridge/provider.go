package otelbridge

import (
	"context"

	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/embedded"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/spanctx"
)

// Provider implements [go.opentelemetry.io/otel/trace.TracerProvider] backed
// by a [traces.Tracer]. Construct one with [NewProvider]; it is immutable and
// safe for concurrent use.
//
// Behavioral differences from OpenTelemetry’s full span model:
//
//   - Events and links (AddEvent, AddLink, WithLinks) and scope attributes are
//     no-ops.
//   - RecordError sets the span error via [traces.Span.SetError] (ignoring
//     event options).
//   - SetStatus only records [go.opentelemetry.io/otel/codes.Error] (codes.Ok
//     does not clear an earlier error; an empty description preserves a prior
//     RecordError error, while a non-empty description replaces it).
//   - End uses the tracer’s clock (ignoring custom timestamps), and
//     IsRecording stays true after End (subsequent mutations are ignored).
//   - [go.opentelemetry.io/otel/trace.SpanKindUnspecified] maps directly to
//     [traces.SpanKindUnspecified].
type Provider struct {
	embedded.TracerProvider

	tracer   *traces.Tracer
	noopSpan *nonRecordingSpan
}

var _ oteltrace.TracerProvider = (*Provider)(nil)

// NewProvider returns a new [Provider] instance backed by tr. It panics if tr
// is nil.
func NewProvider(tr *traces.Tracer) *Provider {
	if tr == nil {
		panic("otelbridge: nil Tracer")
	}
	p := &Provider{tracer: tr}
	p.noopSpan = &nonRecordingSpan{provider: p}
	return p
}

// Tracer implements [go.opentelemetry.io/otel/trace.TracerProvider].
func (p *Provider) Tracer(name string, opts ...oteltrace.TracerOption) oteltrace.Tracer {
	scope := traces.Scope{Name: name}
	if len(opts) > 0 {
		cfg := oteltrace.NewTracerConfig(opts...)
		scope.Version = cfg.InstrumentationVersion()
		scope.SchemaURL = cfg.SchemaURL()
	}
	return &tracer{
		provider: p,
		tracer:   p.tracer.WithScope(scope),
	}
}

type tracer struct {
	embedded.Tracer

	provider *Provider
	tracer   *traces.Tracer
}

// Start implements [go.opentelemetry.io/otel/trace.Tracer].
func (t *tracer) Start(
	ctx context.Context,
	spanName string,
	opts ...oteltrace.SpanStartOption,
) (context.Context, oteltrace.Span) {
	var cfg oteltrace.SpanConfig
	if len(opts) > 0 {
		cfg = oteltrace.NewSpanStartConfig(opts...)
	}

	tracesRef := traces.FromContext(ctx)
	var parent traces.SpanRef
	if !cfg.NewRoot() {
		// Prefer native traces.FromContext over OTel SpanContextFromContext:
		// spans started via otelbridge update both, while native traces child
		// spans inside an OTel span update only traces.FromContext.
		if tracesRef.IsValid() {
			parent = tracesRef
		} else {
			parent = otelParentFromContext(ctx)
		}
	}

	if t.tracer.Handler() == traces.DiscardHandler() {
		return t.returnNonRecording(ctx, tracesRef, parent)
	}

	sp := t.tracer.StartFunc(
		ctx,
		parent,
		convertSpanKind(cfg.SpanKind()),
		func(s *traces.SpanInit) {
			s.SetName(spanName)
			if ts := cfg.Timestamp(); !ts.IsZero() {
				s.SetStart(ts)
			}
			if kvs := cfg.Attributes(); len(kvs) > 0 {
				var attrBuf [8]traces.Attr
				if attrs := appendConvertedAttrs(attrBuf[:0], kvs); len(attrs) > 0 {
					s.SetAttrs(attrs...)
				}
			}
		},
	)

	if !sp.IsRecording() {
		return t.returnNonRecording(ctx, tracesRef, sp.Ref())
	}
	// Co-locate the otelbridge span wrapper and the traces.FromContext carrier
	// in a single heap allocation.
	ctx, s := spanctx.WithEmbeddedSpan[span](ctx, sp)
	s.provider = t.provider
	s.span = sp
	ctx = oteltrace.ContextWithSpan(ctx, s)
	s.ctx = ctx
	return ctx, s
}

func (t *tracer) returnNonRecording(
	ctx context.Context,
	tracesRef traces.SpanRef,
	ref traces.SpanRef,
) (context.Context, oteltrace.Span) {
	if ref != tracesRef {
		ctx = traces.NewContext(ctx, ref)
	}
	if !ref.IsValid() {
		if oteltrace.SpanFromContext(ctx) == t.provider.noopSpan {
			return ctx, t.provider.noopSpan
		}
		return oteltrace.ContextWithSpan(ctx, t.provider.noopSpan), t.provider.noopSpan
	}
	if existing, ok := oteltrace.SpanFromContext(ctx).(*nonRecordingSpan); ok &&
		existing.provider == t.provider && existing.ref == ref {
		return ctx, existing
	}
	s := &nonRecordingSpan{
		provider: t.provider,
		ref:      ref,
	}
	return oteltrace.ContextWithSpan(ctx, s), s
}
