package traces

import (
	"context"
	"encoding/binary"
)

// SamplingParams contains the start-time inputs to a [Sampler].
type SamplingParams struct {
	// Parent is the parent span reference, or zero for root spans.
	Parent SpanRef
	// TraceID is the trace identifier assigned to the new span.
	TraceID TraceID
	// Name is the initial span name.
	Name string
	// Kind is the span kind.
	Kind SpanKind
	// Attrs holds the start-time attributes on the span.
	Attrs []Attr
	// Scope is the instrumentation scope of the [Tracer].
	Scope string
}

// Sampler decides at span start whether a span should be recorded and marked
// sampled.
type Sampler func(ctx context.Context, p SamplingParams) bool

// AlwaysSample is a [Sampler] that samples every span.
func AlwaysSample(context.Context, SamplingParams) bool {
	return true
}

// NeverSample is a [Sampler] that samples no spans.
func NeverSample(context.Context, SamplingParams) bool {
	return false
}

// ParentBased returns a [Sampler] that follows the parent’s Sampled flag when
// a valid parent is present, and delegates to root for root spans.
func ParentBased(root Sampler) Sampler {
	return func(ctx context.Context, p SamplingParams) bool {
		if p.Parent.IsValid() {
			return p.Parent.Sampled
		}
		return root(ctx, p)
	}
}

// Ratio returns a [Sampler] that deterministically samples fraction (in [0, 1])
// of traces based on the rightmost 56 bits of the trace ID.
func Ratio(fraction float64) Sampler {
	const maxVal = 1 << 56
	if fraction <= 0 {
		return NeverSample
	}
	if fraction >= 1 {
		return AlwaysSample
	}
	threshold := uint64(fraction * maxVal)
	return func(_ context.Context, p SamplingParams) bool {
		return binary.BigEndian.Uint64(p.TraceID[8:])&(maxVal-1) < threshold
	}
}
