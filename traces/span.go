package traces

import (
	"context"
	"sync"
	"time"
)

// Span represents an in-flight span created by [Tracer.Start].
//
// All methods are safe for concurrent use. On a non-recording span, mutation
// methods and [Span.End] are no-ops.
type Span struct {
	tracer *Tracer
	ref    SpanRef
	state  *spanState
}

// Ref returns the span’s immutable [SpanRef] for use as a parent or for
// propagation across process boundaries.
func (s *Span) Ref() SpanRef {
	return s.ref
}

// IsRecording reports whether span data is being recorded.
func (s *Span) IsRecording() bool {
	return s.state != nil
}

// SetName updates the span’s name (for example once an HTTP route pattern is
// known). It has no effect after [Span.End].
func (s *Span) SetName(name string) {
	if s.state != nil {
		s.state.setName(name)
	}
}

// SetStart overrides the span’s start timestamp. It has no effect after
// [Span.End].
func (s *Span) SetStart(t time.Time) {
	if s.state != nil {
		s.state.setStart(t)
	}
}

// SetAttrs sets attributes on the span, replacing any existing attribute with
// the same key. It has no effect after [Span.End].
func (s *Span) SetAttrs(attrs ...Attr) {
	if s.state != nil {
		s.state.setAttrs(attrs...)
	}
}

// SetError records an error on the span. A nil error is ignored. It has no
// effect after [Span.End].
func (s *Span) SetError(err error) {
	if s.state != nil && err != nil {
		s.state.setError(err)
	}
}

// End finishes the span and passes its [Record] to the tracer’s [Handler] with
// ctx. Subsequent calls to End are no-ops.
func (s *Span) End(ctx context.Context) {
	if s.state == nil {
		return
	}
	if rec, ok := s.state.finish(s.tracer.now()); ok {
		_ = s.tracer.handler.Handle(ctx, rec)
	}
}

// EndError is a defer helper that calls [Span.SetError] when errp points to a
// non-nil error, and then calls [Span.End]:
//
//	func doWork(ctx context.Context, tr *traces.Tracer) (err error) {
//		sp := tr.Start(ctx, traces.FromContext(ctx), "doWork")
//		defer traces.EndError(ctx, sp, &err)
//		...
//	}
func EndError(ctx context.Context, sp *Span, errp *error) {
	if errp != nil && *errp != nil {
		sp.SetError(*errp)
	}
	sp.End(ctx)
}

type spanState struct {
	mu    sync.Mutex
	rec   Record
	ended bool
}

func newSpanState(rec Record) *spanState {
	attrs := rec.Attrs
	rec.Attrs = nil
	s := &spanState{rec: rec}
	s.setAttrs(attrs...)
	return s
}

func (s *spanState) setName(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.rec.Name = name
	}
}

func (s *spanState) setStart(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.rec.Start = t
	}
}

func (s *spanState) setAttrs(attrs ...Attr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
outer:
	for _, a := range attrs {
		for i := range s.rec.Attrs {
			if s.rec.Attrs[i].Key == a.Key {
				s.rec.Attrs[i] = a
				continue outer
			}
		}
		s.rec.Attrs = append(s.rec.Attrs, a)
	}
}

func (s *spanState) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ended {
		s.rec.Err = err
	}
}

func (s *spanState) finish(end time.Time) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return Record{}, false
	}
	s.ended = true
	s.rec.End = end
	return s.rec, true
}
