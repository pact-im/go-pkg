// Package tracestest provides an in-memory [traces.Handler] and assertion
// helpers for tests.
package tracestest

import (
	"context"
	"iter"
	"slices"
	"sync"

	"go.pact.im/x/traces"
)

// Recorder is an in-memory [traces.Handler] that records finished spans for
// inspection in tests. It is safe for concurrent use.
type Recorder struct {
	mu   sync.Mutex
	recs []traces.Record
}

var _ traces.Handler = (*Recorder)(nil)

// Handle implements the [traces.Handler] interface.
func (r *Recorder) Handle(_ context.Context, rec traces.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recs = append(r.recs, rec)
	return nil
}

// Records returns a copy of all recorded spans in end order.
func (r *Recorder) Records() []traces.Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.recs)
}

// All returns an iterator over a snapshot of all recorded spans in end order.
func (r *Recorder) All() iter.Seq[traces.Record] {
	return slices.Values(r.Records())
}

// Reset clears all recorded spans.
func (r *Recorder) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.recs = nil
}

// Find returns the first recorded span with the given name.
func (r *Recorder) Find(name string) (traces.Record, bool) {
	for rec := range r.All() {
		if rec.Name == name {
			return rec, true
		}
	}
	return traces.Record{}, false
}

// Attr returns the encoded Go value of the attribute with the given key on rec
// (string, bool, int64, float64, []byte, []any, or map[string]any).
func Attr(rec traces.Record, key string) (any, bool) {
	for _, a := range rec.Attrs {
		if a.Key == key {
			var v any
			a.Encode(valueEncoder{set: func(x any) { v = x }})
			return v, true
		}
	}
	return nil, false
}

// IsChild reports whether child is a direct child of parent within the same
// trace.
func IsChild(parent, child traces.Record) bool {
	return child.Parent.SpanID == parent.Ref.SpanID &&
		child.Ref.TraceID == parent.Ref.TraceID
}

type valueEncoder struct {
	set func(any)
}

func (e valueEncoder) String(v string)   { e.set(v) }
func (e valueEncoder) Bool(v bool)       { e.set(v) }
func (e valueEncoder) Int64(v int64)     { e.set(v) }
func (e valueEncoder) Float64(v float64) { e.set(v) }
func (e valueEncoder) Bytes(v []byte)    { e.set(v) }

func (e valueEncoder) Array(f func(traces.Encoder)) {
	var xs []any
	f(valueEncoder{set: func(v any) { xs = append(xs, v) }})
	e.set(xs)
}

func (e valueEncoder) Map(f func(func(string) traces.Encoder)) {
	m := make(map[string]any)
	f(func(k string) traces.Encoder {
		return valueEncoder{set: func(v any) { m[k] = v }}
	})
	e.set(m)
}
