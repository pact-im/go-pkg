package traces

import (
	"context"
	"slices"
	"time"
)

// Tracer creates spans and delivers finished [Record] values to a [Handler].
//
// A Tracer is immutable and safe for concurrent use; With* methods return a
// shallow copy with the updated setting (or the receiver if unchanged).
// Like [log/slog.Logger], a nil Tracer is invalid and panics on use.
// Pass [DiscardHandler] to [New] to disable tracing explicitly.
type Tracer struct {
	handler Handler
	scope   string
	attrs   []Attr
	sampler Sampler
	now     func() time.Time
	ids     IDSource
}

// New returns a new [Tracer] instance with the given non-nil [Handler].
// It defaults to [ParentBased] with [AlwaysSample], [time.Now], and
// [RandomIDs].
func New(h Handler) *Tracer {
	if h == nil {
		panic("traces: nil Handler")
	}
	return &Tracer{
		handler: h,
		sampler: ParentBased(AlwaysSample),
		now:     time.Now,
		ids:     RandomIDs(),
	}
}

// Handler returns the underlying [Handler].
func (t *Tracer) Handler() Handler {
	return t.handler
}

// WithScope returns a [Tracer] that attributes spans to the given
// instrumentation scope name. If name matches the current scope, it returns
// the receiver.
func (t *Tracer) WithScope(name string) *Tracer {
	if t.scope == name {
		return t
	}
	c := *t
	c.scope = name
	return &c
}

// WithAttrs returns a [Tracer] that includes attrs on every span it starts.
// If attrs is empty, it returns the receiver.
func (t *Tracer) WithAttrs(attrs ...Attr) *Tracer {
	if len(attrs) == 0 {
		return t
	}
	c := *t
	c.attrs = append(slices.Clip(t.attrs), attrs...)
	return &c
}

// WithSampler returns a [Tracer] using s for sampling decisions. If s is nil,
// it restores the default [ParentBased] sampler with [AlwaysSample].
func (t *Tracer) WithSampler(s Sampler) *Tracer {
	if s == nil {
		s = ParentBased(AlwaysSample)
	}
	c := *t
	c.sampler = s
	return &c
}

// WithTime returns a [Tracer] using now as its time source. If now is nil, it
// restores [time.Now].
func (t *Tracer) WithTime(now func() time.Time) *Tracer {
	if now == nil {
		now = time.Now
	}
	c := *t
	c.now = now
	return &c
}

// WithIDs returns a [Tracer] using ids to generate trace and span identifiers.
// If ids is nil, it restores a fresh [RandomIDs] generator.
func (t *Tracer) WithIDs(ids IDSource) *Tracer {
	if ids == nil {
		ids = RandomIDs()
	}
	c := *t
	c.ids = ids
	return &c
}

// Start begins a new span with the given explicit parent, kind, name, and
// start-time attributes.
//
// A zero parent starts a new trace; a valid parent continues that trace (for
// example from [FromContext] or [Span.Ref]). The context ctx is passed through
// to the [Sampler] and is never inspected for an implicit parent.
//
// Every returned [Span] should eventually be finished by calling [Span.End].
func (t *Tracer) Start(
	ctx context.Context,
	parent SpanRef,
	kind SpanKind,
	name string,
	attrs ...Attr,
) *Span {
	if t.handler == DiscardHandler() {
		return &Span{ref: parent}
	}

	ref := SpanRef{
		TraceID: parent.TraceID,
	}
	if !parent.IsValid() {
		ref.TraceID = t.ids.NewTraceID()
	}
	ref.SpanID = t.ids.NewSpanID()

	allAttrs := attrs
	if len(t.attrs) > 0 {
		allAttrs = make([]Attr, 0, len(t.attrs)+len(attrs))
		allAttrs = append(allAttrs, t.attrs...)
		allAttrs = append(allAttrs, attrs...)
	}

	sampled := t.sampler(ctx, SamplingParams{
		Parent:  parent,
		TraceID: ref.TraceID,
		Name:    name,
		Kind:    kind,
		Attrs:   allAttrs,
		Scope:   t.scope,
	})
	if !sampled {
		// Unsampled spans are non-recording but carry a fresh span ID with
		// Sampled == false so downstream peers honor the sampling decision.
		return &Span{ref: ref}
	}

	ref.Sampled = true
	state := newSpanState(Record{
		Ref:    ref,
		Parent: parent,
		Scope:  t.scope,
		Name:   name,
		Kind:   kind,
		Start:  t.now(),
		Attrs:  allAttrs,
	})

	return &Span{
		tracer: t,
		ref:    ref,
		state:  state,
	}
}
