package traces

import "context"

// SpanRef is the immutable, comparable identity of a span propagated to child
// spans and across process boundaries.
type SpanRef struct {
	// TraceID identifies the trace.
	TraceID TraceID
	// SpanID identifies the span within the trace.
	SpanID SpanID
	// Sampled reports whether the span is sampled.
	Sampled bool
}

// IsValid reports whether both [SpanRef.TraceID] and [SpanRef.SpanID] are
// valid.
func (r SpanRef) IsValid() bool {
	return r.TraceID.IsValid() && r.SpanID.IsValid()
}

type contextKey struct{}

// NewContext returns a copy of ctx carrying ref. It is intended for crossing
// API boundaries that cannot accept a parent [SpanRef] explicitly.
func NewContext(ctx context.Context, ref SpanRef) context.Context {
	return context.WithValue(ctx, contextKey{}, ref)
}

// FromContext returns the [SpanRef] stored in ctx by [NewContext], or the
// zero [SpanRef] if none is present.
func FromContext(ctx context.Context) SpanRef {
	ref, _ := ctx.Value(contextKey{}).(SpanRef)
	return ref
}
