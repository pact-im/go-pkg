package traces

import (
	"context"
	"slices"
	"time"
)

// Tracer creates spans and delivers finished [Record] values to a [Handler].
//
// A Tracer is immutable and safe for concurrent use; With* methods return a
// derived Tracer with the updated setting. Like [log/slog.Logger], a nil Tracer
// is invalid and panics on use. Pass [DiscardHandler] to [New] to disable
// tracing explicitly.
type Tracer struct {
	handler Handler
	scope   Scope
	attrs   []Attr
	sampler Sampler
	now     func() time.Time // nil uses time.Now directly
	ids     IDSource         // nil uses random IDs directly
}

var defaultSampler Sampler = parentBasedSampler{root: alwaysSampler{}}

// New returns a new [Tracer] instance with the given non-nil [Handler].
// It defaults to [ParentBased] with [AlwaysSample], [time.Now], and
// [RandomIDs](nil). New panics if h is nil.
func New(h Handler) *Tracer {
	if h == nil {
		panic("traces: nil Handler")
	}
	return &Tracer{
		handler: h,
		sampler: defaultSampler,
	}
}

// Handler returns the underlying [Handler].
func (t *Tracer) Handler() Handler {
	return t.handler
}

// WithScope returns a [Tracer] that attributes spans to the given
// instrumentation [Scope].
func (t *Tracer) WithScope(scope Scope) *Tracer {
	if t.scope == scope {
		return t
	}
	c := *t
	c.scope = scope
	return &c
}

// WithAttrs returns a [Tracer] that includes attrs on every span it starts.
// Duplicate keys replace earlier values; span-level attributes override
// tracer-level attributes.
func (t *Tracer) WithAttrs(attrs ...Attr) *Tracer {
	if len(attrs) == 0 {
		return t
	}
	// Deduplicate tracer-level attributes once here so Start and StartFunc can
	// copy t.attrs directly without re-checking keys on every span.
	merged := make([]Attr, len(t.attrs), len(t.attrs)+len(attrs))
	copy(merged, t.attrs)
	merged = appendDedupAttrs(merged, attrs)
	c := *t
	c.attrs = slices.Clip(merged)
	return &c
}

// WithSampler returns a [Tracer] using s for sampling decisions. If s is nil,
// it restores the default [ParentBased] sampler with [AlwaysSample].
func (t *Tracer) WithSampler(s Sampler) *Tracer {
	c := *t
	if s == nil {
		c.sampler = defaultSampler
		return &c
	}
	c.sampler = s
	return &c
}

// WithTime returns a [Tracer] using now as its time source. If now is nil, it
// restores [time.Now].
func (t *Tracer) WithTime(now func() time.Time) *Tracer {
	c := *t
	c.now = now
	return &c
}

// WithIDs returns a [Tracer] using ids to generate trace and span identifiers.
// If ids is nil, it restores [RandomIDs](nil).
func (t *Tracer) WithIDs(ids IDSource) *Tracer {
	if _, ok := ids.(defaultRandomIDs); ok {
		ids = nil
	}
	c := *t
	c.ids = ids
	return &c
}

func (t *Tracer) nowTime() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

func (t *Tracer) newSpanID() SpanID {
	if t.ids != nil {
		return t.ids.NewSpanID()
	}
	return newRandomSpanID()
}

func (t *Tracer) newSpanRef(parent SpanRef) SpanRef {
	var ref SpanRef
	if parent.IsValid() {
		ref.TraceID = parent.TraceID
		ref.TraceState = parent.TraceState
	} else if t.ids != nil {
		ref.TraceID = t.ids.NewTraceID()
	} else {
		ref.TraceID = newRandomTraceID()
	}
	ref.SpanID = t.newSpanID()
	return ref
}

func evalBuiltinSampler(s Sampler, parent SpanRef, traceID TraceID) (sampled, handled bool) {
	if pb, ok := s.(parentBasedSampler); ok {
		if parent.IsValid() {
			return parent.Sampled, true
		}
		s = pb.root
	}
	switch s := s.(type) {
	case alwaysSampler:
		return true, true
	case neverSampler:
		return false, true
	case ratioSampler:
		return s.sampleTraceID(traceID), true
	default:
		return false, false
	}
}

// prepareStart normalizes invalid parent refs to zero and handles the
// DiscardHandler fast-path, ID generation, and built-in sampler evaluation
// shared by Start and StartFunc.
// When sp is non-nil, it is the final non-recording Span to return directly.
// Otherwise normParent is the normalized parent (valid or zero) and handled
// reports whether a built-in sampler already decided to sample the span (true)
// or a custom sampler must be evaluated (false).
func (t *Tracer) prepareStart(parent SpanRef) (sp *Span, ref, normParent SpanRef, handled bool) {
	validParent := parent.IsValid()
	if !validParent {
		parent = SpanRef{}
	}
	if t.handler == DiscardHandler() {
		if !validParent {
			return noopSpan, SpanRef{}, SpanRef{}, true
		}
		return &Span{ref: parent}, SpanRef{}, SpanRef{}, true
	}

	if validParent {
		// Parent already supplies TraceID; evaluate built-in samplers before
		// generating a SpanID so unsampled child spans (W3C pass-through) avoid
		// calling the ID source altogether.
		sampled, ok := evalBuiltinSampler(t.sampler, parent, parent.TraceID)
		if ok && !sampled {
			if !parent.Sampled {
				return &Span{ref: parent}, SpanRef{}, SpanRef{}, true
			}
			// Parent was sampled but sampler dropped this span: generate a
			// fresh unsampled SpanID so downstream peers honor Sampled == false.
			return &Span{ref: t.newSpanRef(parent)}, SpanRef{}, SpanRef{}, true
		}
		if !ok && !parent.Sampled {
			// Custom sampler with an unsampled parent: defer SpanID generation
			// until ShouldSample returns true so rejected child spans pass
			// parent through without calling the ID source.
			return nil, SpanRef{TraceID: parent.TraceID, TraceState: parent.TraceState}, parent, false
		}
		return nil, t.newSpanRef(parent), parent, ok
	}

	ref = t.newSpanRef(SpanRef{})
	sampled, ok := evalBuiltinSampler(t.sampler, SpanRef{}, ref.TraceID)
	if ok && !sampled {
		// Unsampled root spans carry a fresh trace/span ID with Sampled == false
		// so downstream peers honor the sampling decision.
		return &Span{ref: ref}, SpanRef{}, SpanRef{}, true
	}
	return nil, ref, SpanRef{}, ok
}

// Start begins a new span with the given explicit parent, kind, name, and
// start-time attributes.
//
// A zero or invalid parent starts a new trace; a valid parent continues that
// trace (for example from [FromContext] or [Span.Ref]). The context ctx is
// passed to the [Sampler] and is never inspected for an implicit parent.
//
// Every returned [Span] should eventually be finished by calling [Span.End].
func (t *Tracer) Start(
	ctx context.Context,
	parent SpanRef,
	kind SpanKind,
	name string,
	attrs ...Attr,
) *Span {
	sp, ref, parent, handled := t.prepareStart(parent)
	if sp != nil {
		return sp
	}
	if !handled {
		if !t.sampleCustom(ctx, parent, ref.TraceID, kind, name, attrs) {
			if parent.IsValid() && !parent.Sampled {
				return &Span{ref: parent}
			}
			return &Span{ref: ref}
		}
		if !ref.SpanID.IsValid() {
			ref.SpanID = t.newSpanID()
		}
	}

	ref.Sampled = true
	rs := &recordingSpan{
		Span:          Span{ref: ref},
		tracer:        t,
		parentSpanID:  parent.SpanID,
		parentSampled: parent.Sampled,
		parentRemote:  parent.Remote,
		kind:          kind,
		data: spanData{
			name:  name,
			start: t.nowTime(),
		},
	}
	rs.Span.rec = rs
	if len(t.attrs) > 0 {
		rs.data.initTracerAttrs(t.attrs, len(attrs))
	}
	if len(attrs) > 0 {
		rs.data.setAttrs(attrs)
	}
	return &rs.Span
}

// StartFunc begins a new span like [Tracer.Start], invoking init (if non-nil)
// to configure the span’s initial name, start time, and attributes only when
// needed for sampling or recording.
func (t *Tracer) StartFunc(
	ctx context.Context,
	parent SpanRef,
	kind SpanKind,
	init func(*SpanInit),
) *Span {
	sp, ref, parent, handled := t.prepareStart(parent)
	if sp != nil {
		return sp
	}
	if !handled {
		return t.startFuncCustom(ctx, parent, ref, kind, init)
	}

	ref.Sampled = true
	rs := &recordingSpan{
		Span:          Span{ref: ref},
		tracer:        t,
		parentSpanID:  parent.SpanID,
		parentSampled: parent.Sampled,
		parentRemote:  parent.Remote,
		kind:          kind,
	}
	rs.Span.rec = rs
	if len(t.attrs) > 0 {
		rs.data.initTracerAttrs(t.attrs, 0)
	}
	if init != nil {
		rs.init.data = &rs.data
		init(&rs.init)
		rs.init.data = nil
	}
	if rs.data.start.IsZero() {
		rs.data.start = t.nowTime()
	}
	return &rs.Span
}

func (t *Tracer) sampleCustom(
	ctx context.Context,
	parent SpanRef,
	traceID TraceID,
	kind SpanKind,
	name string,
	attrs []Attr,
) bool {
	var sampleAttrs []Attr
	if n := len(t.attrs) + len(attrs); n > 0 {
		sampleAttrs = make([]Attr, 0, n)
		sampleAttrs = append(sampleAttrs, t.attrs...)
		sampleAttrs = appendDedupAttrs(sampleAttrs, attrs)
	}
	return t.sampler.ShouldSample(ctx, SamplingParams{
		Parent:  parent,
		TraceID: traceID,
		Name:    name,
		Kind:    kind,
		Attrs:   sampleAttrs,
		Scope:   t.scope,
	})
}

func (t *Tracer) startFuncCustom(
	ctx context.Context,
	parent SpanRef,
	ref SpanRef,
	kind SpanKind,
	init func(*SpanInit),
) *Span {
	rs := &recordingSpan{
		tracer:        t,
		parentSpanID:  parent.SpanID,
		parentSampled: parent.Sampled,
		parentRemote:  parent.Remote,
		kind:          kind,
	}
	if len(t.attrs) > 0 {
		rs.data.initTracerAttrs(t.attrs, 0)
	}
	if init != nil {
		rs.init.data = &rs.data
		init(&rs.init)
		rs.init.data = nil
	}
	sampled := t.sampler.ShouldSample(ctx, SamplingParams{
		Parent:  parent,
		TraceID: ref.TraceID,
		Name:    rs.data.name,
		Kind:    kind,
		Attrs:   slices.Clone(rs.data.attrs),
		Scope:   t.scope,
	})
	if !sampled {
		if parent.IsValid() && !parent.Sampled {
			return &Span{ref: parent}
		}
		return &Span{ref: ref}
	}
	if !ref.SpanID.IsValid() {
		ref.SpanID = t.newSpanID()
	}

	ref.Sampled = true
	rs.Span = Span{ref: ref, rec: rs}
	if rs.data.start.IsZero() {
		rs.data.start = t.nowTime()
	}
	return &rs.Span
}
