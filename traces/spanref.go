package traces

import (
	"context"

	"go.pact.im/x/traces/internal/spanctx"
)

// SpanRef is the immutable, comparable identity of a span propagated to child
// spans and across process boundaries.
type SpanRef struct {
	// TraceID identifies the trace.
	TraceID TraceID
	// SpanID identifies the span within the trace.
	SpanID SpanID
	// Sampled reports whether the span is sampled.
	Sampled bool
	// Remote reports whether the span reference originated outside this process.
	Remote bool
	// TraceState carries vendor-specific W3C tracestate entries.
	TraceState TraceState
}

// IsValid reports whether both [SpanRef.TraceID] and [SpanRef.SpanID] are
// valid.
func (r SpanRef) IsValid() bool {
	return r.TraceID.IsValid() && r.SpanID.IsValid()
}

// NewContext returns a copy of ctx carrying ref. It is intended for crossing
// API boundaries that cannot accept a parent [SpanRef] explicitly.
//
// Storing a zero [SpanRef] shadows any enclosing [SpanRef] in ctx. NewContext
// panics if ctx is nil, matching [context.WithValue].
func NewContext(ctx context.Context, ref SpanRef) context.Context {
	return spanctx.WithRef(ctx, ref)
}

// FromContext returns the [SpanRef] stored in ctx by [NewContext] or an
// instrumentation package, or the zero [SpanRef] if ctx is nil or none is
// present.
func FromContext(ctx context.Context) SpanRef {
	if ctx == nil {
		return SpanRef{}
	}
	if ref, ok := spanctx.Ref[SpanRef](ctx); ok {
		return ref
	}
	return fromContextSlow(ctx)
}

func fromContextSlow(ctx context.Context) SpanRef {
	switch v := spanctx.Lookup(ctx).(type) {
	case *SpanRef:
		if v != nil {
			return *v
		}
	case *Span:
		if v != nil {
			return v.ref
		}
	}
	return SpanRef{}
}
