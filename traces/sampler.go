package traces

import (
	"context"
	"encoding/binary"
)

// SamplingParams contains the start-time inputs to a [Sampler].
type SamplingParams struct {
	// Parent is the valid parent span reference, or zero for root spans
	// (invalid non-zero parents are normalized to zero).
	Parent SpanRef
	// TraceID is the trace identifier assigned to the new span.
	TraceID TraceID
	// Name is the initial span name.
	Name string
	// Kind is the span kind.
	Kind SpanKind
	// Attrs holds the merged, deduplicated tracer-level and span-level start
	// attributes (span attributes override tracer attributes).
	Attrs []Attr
	// Scope is the instrumentation scope of the [Tracer].
	Scope Scope
}

// Sampler decides at span start whether a span should be recorded and marked
// sampled. Implementations must be safe for concurrent use.
//
// A Sampler is not invoked when the [Tracer] uses [DiscardHandler].
type Sampler interface {
	// ShouldSample reports whether a span with parameters p should be sampled.
	ShouldSample(ctx context.Context, p SamplingParams) bool
}

// SamplerFunc is a function that implements the [Sampler] interface.
type SamplerFunc func(ctx context.Context, p SamplingParams) bool

// ShouldSample implements the [Sampler] interface.
func (f SamplerFunc) ShouldSample(ctx context.Context, p SamplingParams) bool {
	return f(ctx, p)
}

type alwaysSampler struct{}

func (alwaysSampler) ShouldSample(context.Context, SamplingParams) bool {
	return true
}

// AlwaysSample returns a [Sampler] that samples every span.
func AlwaysSample() Sampler {
	return alwaysSampler{}
}

type neverSampler struct{}

func (neverSampler) ShouldSample(context.Context, SamplingParams) bool {
	return false
}

// NeverSample returns a [Sampler] that samples no spans.
func NeverSample() Sampler {
	return neverSampler{}
}

type parentBasedSampler struct {
	root Sampler
}

func (s parentBasedSampler) ShouldSample(ctx context.Context, p SamplingParams) bool {
	if p.Parent.IsValid() {
		return p.Parent.Sampled
	}
	return s.root.ShouldSample(ctx, p)
}

// ParentBased returns a [Sampler] that follows the parent’s Sampled flag when
// a valid parent is present, and delegates to root for root spans. If root is
// nil, it defaults to [AlwaysSample].
func ParentBased(root Sampler) Sampler {
	if root == nil {
		return defaultSampler
	}
	if pb, ok := root.(parentBasedSampler); ok {
		return pb
	}
	return parentBasedSampler{root: root}
}

const ratioMaxVal = 1 << 56

type ratioSampler struct {
	threshold uint64
}

func (s ratioSampler) sampleTraceID(id TraceID) bool {
	return binary.BigEndian.Uint64(id[8:])&(ratioMaxVal-1) < s.threshold
}

func (s ratioSampler) ShouldSample(_ context.Context, p SamplingParams) bool {
	return s.sampleTraceID(p.TraceID)
}

// Ratio returns a [Sampler] that deterministically samples fraction (in [0, 1])
// of traces based on the rightmost 56 bits of the trace ID.
//
// Values <= 0 or NaN behave like [NeverSample]; values >= 1 behave like
// [AlwaysSample]. Wrap Ratio with [ParentBased] to respect upstream sampling
// decisions while sampling root traces at fraction.
func Ratio(fraction float64) Sampler {
	if !(fraction > 0) {
		return neverSampler{}
	}
	if fraction >= 1 {
		return alwaysSampler{}
	}
	return ratioSampler{threshold: uint64(fraction * ratioMaxVal)}
}
