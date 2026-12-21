package tracestest_test

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"testing"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/tracestest"
)

func TestRecorder(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	sp1 := tr.Start(t.Context(), traces.SpanRef{}, traces.SpanKindServer, "first")
	sp2 := tr.Start(t.Context(), sp1.Ref(), traces.SpanKindInternal, "second")
	sp3 := tr.Start(t.Context(), sp1.Ref(), traces.SpanKindInternal, "second")
	sp1.End(t.Context())
	sp2.End(t.Context())
	sp3.End(t.Context())

	recs := rec.Records()
	if len(recs) != 3 || recs[0].Name != "first" || recs[1].Name != "second" {
		t.Fatalf("Records = %+v", recs)
	}
	// Mutating snapshot must not affect Recorder state.
	recs[0].Name = "mutated"
	if got := rec.Records(); got[0].Name != "first" {
		t.Fatalf("Records snapshot mutated internal state: %q", got[0].Name)
	}

	// All iterates in order and supports early break.
	var seen []string
	for r := range rec.All() {
		seen = append(seen, r.Name)
		if len(seen) == 2 {
			break
		}
	}
	if !slices.Equal(seen, []string{"first", "second"}) {
		t.Fatalf("All early break = %v", seen)
	}

	// Find returns first matching span and false on miss.
	found, ok := rec.Find("second")
	if !ok || found.Ref.SpanID != sp2.Ref().SpanID {
		t.Fatalf("Find(second) = (%+v, %v), want sp2", found, ok)
	}
	if _, ok := rec.Find("missing"); ok {
		t.Fatal("Find(missing) returned true")
	}

	// Reset clears recorded spans.
	rec.Reset()
	if got := rec.Records(); len(got) != 0 {
		t.Fatalf("after Reset len = %d, want 0", len(got))
	}

	// Concurrent Handle calls are safe and record every span.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_ = rec.Handle(context.Background(), traces.Record{Name: "conc"})
		})
	}
	wg.Wait()
	if got := rec.Records(); len(got) != 4 {
		t.Fatalf("concurrent Handle len = %d, want 4", len(got))
	}
}

func TestAttr(t *testing.T) {
	rec := traces.Record{
		Attrs: []traces.Attr{
			traces.Attr{Key: "empty"},
			traces.String("str", "hello"),
			traces.Bool("bool", true),
			traces.Int64("i64", -42),
			traces.Float64("f64", 3.5),
			traces.Bytes("raw", []byte{1, 2}),
			traces.Strings("arr", "a", "b"),
			traces.Strings("empty_arr"),
			traces.Array("reused_bytes", func(elem traces.ValueEncoder) {
				buf := []byte{1, 2}
				elem.Bytes(buf)
				buf[0] = 9
				elem.Bytes(buf)
			}),
			traces.Marshal("nested", traces.MarshalerFunc(func(e traces.ValueEncoder) {
				e.Map(func(m traces.MapEncoder) {
					m.String("s", "v")
					m.Bool("b", false)
					m.Int64("i", 9)
					m.Float64("f", 1.25)
					m.Bytes("raw", []byte{3})
					m.Array("items", func(elem traces.ValueEncoder) {
						elem.String("x")
						// Misbehaving Marshaler calling outer MapEncoder.Key inside array
						// must be ignored safely.
						m.String("ignored_in_arr", "nope")
					})
					// Misbehaving Marshaler writing two values for one key ignores the second.
					m.Attr(traces.Marshal("dup", traces.MarshalerFunc(func(ve traces.ValueEncoder) {
						ve.Int64(1)
						ve.Int64(2)
					})))
				})
			})),
			traces.Marshal("noop", traces.MarshalerFunc(nil)),
		},
	}

	if v, ok := tracestest.Attr(rec, "missing"); ok || v != nil {
		t.Fatalf("missing = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "empty"); !ok || v != nil {
		t.Fatalf("empty = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "noop"); !ok || v != nil {
		t.Fatalf("noop = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "str"); !ok || v != "hello" {
		t.Fatalf("str = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "bool"); !ok || v != true {
		t.Fatalf("bool = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "i64"); !ok || v != int64(-42) {
		t.Fatalf("i64 = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "f64"); !ok || v != 3.5 {
		t.Fatalf("f64 = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "raw"); !ok || !bytes.Equal(v.([]byte), []byte{1, 2}) {
		t.Fatalf("raw = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "arr"); !ok || len(v.([]any)) != 2 {
		t.Fatalf("arr = (%v, %v)", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "empty_arr"); !ok || v.([]any) == nil || len(v.([]any)) != 0 {
		t.Fatalf("empty_arr = (%#v, %v), want non-nil empty []any{}", v, ok)
	}
	if v, ok := tracestest.Attr(rec, "reused_bytes"); !ok {
		t.Fatal("missing reused_bytes")
	} else {
		elems := v.([]any)
		if len(elems) != 2 || !bytes.Equal(elems[0].([]byte), []byte{1, 2}) || !bytes.Equal(elems[1].([]byte), []byte{9, 2}) {
			t.Fatalf("reused_bytes aliased scratch buffer: %#v", elems)
		}
	}
	nested, ok := tracestest.Attr(rec, "nested")
	if !ok {
		t.Fatal("missing nested")
	}
	nm := nested.(map[string]any)
	if nm["s"] != "v" || nm["b"] != false || nm["i"] != int64(9) || nm["f"] != 1.25 || nm["dup"] != int64(1) {
		t.Fatalf("nested = %#v", nm)
	}
	if items := nm["items"].([]any); len(items) != 2 || items[0] != "x" || items[1] != "nope" {
		t.Fatalf("items = %#v", items)
	}
}

func TestIsChild(t *testing.T) {
	if tracestest.IsChild(traces.Record{}, traces.Record{}) {
		t.Fatal("IsChild returned true for zero records")
	}

	parentRef := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 1},
		Sampled: true,
	}
	childRef := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 2},
		Sampled: true,
	}
	parent := traces.Record{Ref: parentRef}
	child := traces.Record{Ref: childRef, Parent: parentRef}
	if !tracestest.IsChild(parent, child) {
		t.Fatal("IsChild returned false for direct child")
	}
	if tracestest.IsChild(child, parent) {
		t.Fatal("IsChild returned true for reversed parent/child")
	}
	if tracestest.IsChild(parent, traces.Record{Ref: parentRef, Parent: parentRef}) {
		t.Fatal("IsChild returned true for self-parent")
	}
	if tracestest.IsChild(parent, traces.Record{Ref: traces.SpanRef{TraceID: parentRef.TraceID}, Parent: parentRef}) {
		t.Fatal("IsChild returned true for invalid child SpanID")
	}
	otherTraceParent := parentRef
	otherTraceParent.TraceID = traces.TraceID{15: 9}
	if tracestest.IsChild(parent, traces.Record{Ref: childRef, Parent: otherTraceParent}) {
		t.Fatal("IsChild returned true for mismatched child.Parent.TraceID")
	}
}
