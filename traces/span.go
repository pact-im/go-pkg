package traces

import (
	"context"
	"sync"
	"time"
)

// noopSpan is a shared immutable non-recording Span returned when tracing is
// disabled via [DiscardHandler] and no parent [SpanRef] needs to be preserved.
// Because rec is nil, all mutation methods and End are lock-free no-ops.
var noopSpan = &Span{}

const inlineAttrsCap = 13

// Span represents an in-flight span created by [Tracer.Start] or
// [Tracer.StartFunc].
//
// All methods are safe for concurrent use. A zero Span is a valid
// non-recording span whose mutation methods and [Span.End] are no-ops; a nil
// *Span is invalid and panics on use.
type Span struct {
	// ref is populated at span creation and never modified afterwards, so
	// reading it without a lock is race-free. Non-recording spans allocate only
	// this 56-byte header (64 B size class) instead of the full recordingSpan.
	ref SpanRef
	rec *recordingSpan // nil for non-recording spans
}

// spanData holds the start-time and mutable attributes/name/start fields shared
// between recordingSpan and SpanInit.
type spanData struct {
	name        string
	start       time.Time
	attrs       []Attr
	inlineAttrs [inlineAttrsCap]Attr
}

func (d *spanData) initTracerAttrs(attrs []Attr, extra int) {
	n := len(attrs) + extra
	if n <= len(d.inlineAttrs) {
		d.attrs = d.inlineAttrs[:0]
	} else {
		d.attrs = make([]Attr, 0, n)
	}
	d.attrs = append(d.attrs, attrs...)
}

func appendDedupAttrs(dst, attrs []Attr) []Attr {
outer:
	for i := range attrs {
		a := &attrs[i]
		for j := range dst {
			if dst[j].Key == a.Key {
				dst[j] = *a
				continue outer
			}
		}
		dst = append(dst, *a)
	}
	return dst
}

func (d *spanData) setAttrs(attrs []Attr) {
	dst := d.attrs
	if dst == nil {
		if len(attrs) <= len(d.inlineAttrs) {
			dst = d.inlineAttrs[:0]
		} else {
			dst = make([]Attr, 0, len(attrs))
		}
	}
	d.attrs = appendDedupAttrs(dst, attrs)
}

// recordingSpan embeds Span so recording spans with up to inlineAttrsCap
// attributes require only a single heap allocation (&rs.Span). Fields already
// stored immutably on Span (ref) or Tracer (scope), as well as End time and
// the full parent SpanRef (sharing TraceID and TraceState with ref), are
// assembled into Record inside End to avoid duplicating them per span.
// Storing only parentSpanID plus two flags (in the existing padding after
// kind/ended) saves 40 bytes, fitting inlineAttrsCap = 13 + init (8 B) cleanly
// inside the 704 B size class (696 B actual).
type recordingSpan struct {
	Span
	tracer        *Tracer
	mu            sync.Mutex
	parentSpanID  SpanID
	err           error
	kind          SpanKind
	ended         bool
	parentSampled bool
	parentRemote  bool
	init          SpanInit
	data          spanData
}

// SpanInit configures a span’s initial name, start time, and attributes inside
// the callback passed to [Tracer.StartFunc].
//
// SpanInit is not safe for concurrent use and is only valid until the
// [Tracer.StartFunc] callback returns. Calling methods on a nil, zero, or
// expired SpanInit is a no-op.
type SpanInit struct {
	data *spanData
}

// SetName sets the span’s initial name.
func (s *SpanInit) SetName(name string) {
	if s == nil || s.data == nil {
		return
	}
	s.data.name = name
}

// SetStart sets the span’s start timestamp. If not called or set to the zero
// time, the tracer’s clock is used.
func (s *SpanInit) SetStart(t time.Time) {
	if s == nil || s.data == nil {
		return
	}
	s.data.start = t
}

// SetAttrs sets initial attributes on the span, replacing any existing
// attribute with the same key.
func (s *SpanInit) SetAttrs(attrs ...Attr) {
	if s == nil || s.data == nil || len(attrs) == 0 {
		return
	}
	s.data.setAttrs(attrs)
}

// Ref returns the span’s immutable [SpanRef] for use as a parent or for
// propagation across process boundaries.
func (s *Span) Ref() SpanRef {
	return s.ref
}

// IsRecording reports whether span data is being recorded. It remains true
// after [Span.End]; subsequent mutation and End calls are ignored.
func (s *Span) IsRecording() bool {
	return s.rec != nil
}

// SetName updates the span’s name (for example once an HTTP route pattern is
// known). It has no effect after [Span.End].
func (s *Span) SetName(name string) {
	if r := s.rec; r != nil {
		r.setName(name)
	}
}

func (r *recordingSpan) setName(name string) {
	r.mu.Lock()
	if !r.ended {
		r.data.name = name
	}
	r.mu.Unlock()
}

// SetStart overrides the span’s start timestamp. A zero time is ignored. It
// has no effect after [Span.End].
func (s *Span) SetStart(t time.Time) {
	if r := s.rec; r != nil && !t.IsZero() {
		r.setStart(t)
	}
}

func (r *recordingSpan) setStart(t time.Time) {
	r.mu.Lock()
	if !r.ended {
		r.data.start = t
	}
	r.mu.Unlock()
}

// SetAttrs sets attributes on the span, replacing any existing attribute with
// the same key. It has no effect after [Span.End].
func (s *Span) SetAttrs(attrs ...Attr) {
	if r := s.rec; r != nil && len(attrs) > 0 {
		r.setAttrs(attrs)
	}
}

func (r *recordingSpan) setAttrs(attrs []Attr) {
	r.mu.Lock()
	if !r.ended {
		r.data.setAttrs(attrs)
	}
	r.mu.Unlock()
}

// SetError records an error on the span. A nil error is ignored. It has no
// effect after [Span.End].
func (s *Span) SetError(err error) {
	if r := s.rec; r != nil && err != nil {
		r.setError(err)
	}
}

func (r *recordingSpan) setError(err error) {
	r.mu.Lock()
	if !r.ended {
		r.err = err
	}
	r.mu.Unlock()
}

// End finishes the span and passes its [Record] to the tracer’s [Handler] with
// ctx, ignoring any error returned by Handle. Concurrent or repeated calls to
// End deliver the [Record] at most once.
func (s *Span) End(ctx context.Context) {
	if r := s.rec; r != nil {
		r.end(ctx, nil)
	}
}

func (r *recordingSpan) end(ctx context.Context, err error) {
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	if err != nil {
		r.err = err
	}
	r.ended = true
	var parent SpanRef
	if r.parentSpanID.IsValid() {
		parent = SpanRef{
			TraceID:    r.ref.TraceID,
			SpanID:     r.parentSpanID,
			Sampled:    r.parentSampled,
			Remote:     r.parentRemote,
			TraceState: r.ref.TraceState,
		}
	}
	rec := Record{
		Ref:    r.ref,
		Parent: parent,
		Scope:  r.tracer.scope,
		Name:   r.data.name,
		Kind:   r.kind,
		Start:  r.data.start,
		Attrs:  r.data.attrs,
		Err:    r.err,
	}
	r.mu.Unlock()

	rec.End = r.tracer.nowTime()
	_ = r.tracer.handler.Handle(ctx, rec)
}

// EndError is a defer helper that records *errp (when errp and *errp are
// non-nil) and ends sp atomically:
//
//	func doWork(ctx context.Context, tr *traces.Tracer) (err error) {
//		sp := tr.Start(ctx, traces.FromContext(ctx), traces.SpanKindInternal, "doWork")
//		defer traces.EndError(ctx, sp, &err)
//		...
//	}
//
// sp must be non-nil. If errp is nil or points to a nil error, sp is ended
// without recording an error.
func EndError(ctx context.Context, sp *Span, errp *error) {
	if r := sp.rec; r != nil {
		var err error
		if errp != nil {
			err = *errp
		}
		r.end(ctx, err)
	}
}
