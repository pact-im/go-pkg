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
// inspection in tests. The zero Recorder is ready to use and safe for
// concurrent use.
type Recorder struct {
	mu   sync.Mutex
	recs []traces.Record
}

var _ traces.Handler = (*Recorder)(nil)

// Handle implements the [traces.Handler] interface. It appends rec and always
// returns nil.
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

// Find returns the first recorded span with the given name in end order, or
// (traces.Record{}, false) if none matches.
func (r *Recorder) Find(name string) (traces.Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.recs {
		if rec.Name == name {
			return rec, true
		}
	}
	return traces.Record{}, false
}

// Attr returns the encoded Go value of the attribute with the given key on rec
// (string, bool, int64, float64, []byte, []any, map[string]any, or nil for an
// empty attribute or no-op [traces.Marshaler]), or (nil, false) if key is
// absent.
//
// For [traces.AttrKindBytes], the returned []byte aliases the underlying
// attribute slice and must not be modified.
func Attr(rec traces.Record, key string) (any, bool) {
	for _, a := range rec.Attrs {
		if a.Key != key {
			continue
		}
		switch a.Kind() {
		case traces.AttrKindEmpty:
			return nil, true
		case traces.AttrKindString:
			return a.AsString(), true
		case traces.AttrKindBool:
			return a.AsBool(), true
		case traces.AttrKindInt64:
			return a.AsInt64(), true
		case traces.AttrKindFloat64:
			return a.AsFloat64(), true
		case traces.AttrKindBytes:
			return a.AsBytes(), true
		default:
			var enc valueEncoder
			a.Encode(&enc)
			return enc.val, true
		}
	}
	return nil, false
}

// IsChild reports whether child is a direct child of parent within the same
// trace.
func IsChild(parent, child traces.Record) bool {
	return parent.Ref.IsValid() &&
		child.Ref.IsValid() &&
		child.Ref.TraceID == parent.Ref.TraceID &&
		child.Ref.SpanID != parent.Ref.SpanID &&
		child.Parent.TraceID == parent.Ref.TraceID &&
		child.Parent.SpanID == parent.Ref.SpanID
}

type valueFrame struct {
	isMap      bool
	hasKey     bool
	pendingKey string
	arr        []any
	m          map[string]any
}

type valueEncoder struct {
	val   any
	stack []valueFrame
}

func (e *valueEncoder) pushVal(v any) {
	if len(e.stack) == 0 {
		e.val = v
		return
	}
	top := &e.stack[len(e.stack)-1]
	if top.isMap {
		if top.hasKey {
			top.m[top.pendingKey] = v
			top.hasKey = false
		}
		return
	}
	top.arr = append(top.arr, v)
}

func (e *valueEncoder) String(v string)   { e.pushVal(v) }
func (e *valueEncoder) Bool(v bool)       { e.pushVal(v) }
func (e *valueEncoder) Int64(v int64)     { e.pushVal(v) }
func (e *valueEncoder) Float64(v float64) { e.pushVal(v) }
func (e *valueEncoder) Bytes(v []byte)    { e.pushVal(slices.Clone(v)) }

func (e *valueEncoder) BeginArray() {
	e.stack = append(e.stack, valueFrame{arr: []any{}})
}

func (e *valueEncoder) EndArray() {
	n := len(e.stack) - 1
	arr := e.stack[n].arr
	e.stack = e.stack[:n]
	e.pushVal(arr)
}

func (e *valueEncoder) BeginMap() {
	e.stack = append(e.stack, valueFrame{isMap: true, m: make(map[string]any)})
}

func (e *valueEncoder) Key(k string) {
	n := len(e.stack)
	if n == 0 || !e.stack[n-1].isMap {
		return
	}
	e.stack[n-1].pendingKey = k
	e.stack[n-1].hasKey = true
}

func (e *valueEncoder) EndMap() {
	n := len(e.stack) - 1
	m := e.stack[n].m
	e.stack = e.stack[:n]
	e.pushVal(m)
}
