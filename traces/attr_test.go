package traces_test

import (
	"slices"
	"testing"
	"time"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/tracestest"
)

type countStringer struct{ calls int }

func (c *countStringer) String() string {
	c.calls++
	return "lazy"
}

type dualStringerMarshaler struct{}

func (dualStringerMarshaler) String() string { return "from-stringer" }

func (dualStringerMarshaler) MarshalTrace(e traces.ValueEncoder) { e.String("from-marshaler") }

func encode(a traces.Attr) any {
	v, _ := tracestest.Attr(traces.Record{Attrs: []traces.Attr{a}}, a.Key)
	return v
}

func TestAttrsEncode(t *testing.T) {
	if got := encode(traces.String("k", "v")); got != "v" {
		t.Fatalf("String = %v", got)
	}
	if got := encode(traces.String("k", "")); got != "" {
		t.Fatalf("empty String = %v", got)
	}
	if got := encode(traces.Bool("k", true)); got != true {
		t.Fatalf("Bool = %v", got)
	}
	if got := encode(traces.Int("k", -3)); got != int64(-3) {
		t.Fatalf("Int = %v", got)
	}
	if got := encode(traces.Duration("k", time.Millisecond)); got != int64(time.Millisecond) {
		t.Fatalf("Duration = %v", got)
	}
	if got := encode(traces.Float64("k", 1.5)); got != 1.5 {
		t.Fatalf("Float64 = %v", got)
	}
	if got := encode(traces.Bytes("k", []byte{1, 2})); len(got.([]byte)) != 2 {
		t.Fatalf("Bytes = %v", got)
	}
	gotStrings := encode(traces.Strings("k", "a", "b")).([]any)
	if len(gotStrings) != 2 || gotStrings[0] != "a" || gotStrings[1] != "b" {
		t.Fatalf("Strings = %v", gotStrings)
	}
	gotMap := encode(traces.Map(
		"k",
		traces.String("a", "1"),
		traces.Bool("flag", true),
		traces.Int("b", 2),
		traces.Float64("f", 1.5),
		traces.Bytes("raw", []byte{7, 8}),
		traces.Array("arr", func(elem traces.ValueEncoder) {
			elem.Int64(10)
			elem.Array(func(inner traces.ValueEncoder) {
				inner.String("nested")
			})
		}),
		traces.Stringer("empty", nil),
	)).(map[string]any)
	if gotMap["a"] != "1" || gotMap["flag"] != true || gotMap["b"] != int64(2) || gotMap["f"] != 1.5 {
		t.Fatalf("Map = %v", gotMap)
	}
	if raw, ok := gotMap["raw"].([]byte); !ok || len(raw) != 2 || raw[0] != 7 || raw[1] != 8 {
		t.Fatalf("Map[raw] = %#v", gotMap["raw"])
	}
	if arr, ok := gotMap["arr"].([]any); !ok || len(arr) != 2 || arr[0] != int64(10) {
		t.Fatalf("Map[arr] = %#v", gotMap["arr"])
	}
	if _, ok := gotMap["empty"]; ok {
		t.Fatalf("nil Stringer inside Map should be omitted, got %v", gotMap)
	}

	// Dual fmt.Stringer + traces.Marshaler respects constructor choice.
	if got := encode(traces.Stringer("k", dualStringerMarshaler{})); got != "from-stringer" {
		t.Fatalf("Stringer(dual) = %v, want from-stringer", got)
	}
	if got := encode(traces.Marshal("k", dualStringerMarshaler{})); got != "from-marshaler" {
		t.Fatalf("Marshal(dual) = %v, want from-marshaler", got)
	}

	// Nested ValueEncoder / MapEncoder methods.
	nested := encode(traces.Marshal("nested", traces.MarshalerFunc(func(e traces.ValueEncoder) {
		e.Map(func(m traces.MapEncoder) {
			m.String("s", "v")
			m.Bool("b", true)
			m.Int("i", 7)
			m.Int64("i64", 8)
			m.Float64("f", 2.5)
			m.Duration("d", time.Second)
			m.Bytes("raw", []byte{9})
			m.Array("arr", func(elem traces.ValueEncoder) {
				elem.Int(1)
				elem.Duration(time.Millisecond)
				elem.Bool(false)
				elem.Float64(0.5)
				elem.Bytes([]byte{3})
				elem.String("x")
			})
			m.Map("sub", func(sm traces.MapEncoder) {
				sm.String("k", "val")
			})
			m.Attr(traces.String("from_attr", "ok"))
		})
	}))).(map[string]any)
	if nested["s"] != "v" || nested["i"] != int64(7) || nested["d"] != int64(time.Second) || nested["from_attr"] != "ok" {
		t.Fatalf("nested map = %#v", nested)
	}
	if sub, _ := nested["sub"].(map[string]any); sub["k"] != "val" {
		t.Fatalf("nested sub = %#v", sub)
	}
	if arr, _ := nested["arr"].([]any); len(arr) != 6 || arr[0] != int64(1) || arr[5] != "x" {
		t.Fatalf("nested arr = %#v", arr)
	}

	// Zero ValueEncoder, zero MapEncoder, nil Encoder, and nil callbacks are safe no-ops.
	traces.String("k", "v").Encode(nil)
	var zeroVE traces.ValueEncoder
	zeroVE.String("x")
	zeroVE.Bool(true)
	zeroVE.Int(1)
	zeroVE.Int64(1)
	zeroVE.Float64(1)
	zeroVE.Duration(time.Second)
	zeroVE.Bytes(nil)
	zeroVE.Array(nil)
	zeroVE.Map(nil)
	var zeroME traces.MapEncoder
	zeroME.String("k", "v")
	zeroME.Bool("k", true)
	zeroME.Int("k", 1)
	zeroME.Int64("k", 1)
	zeroME.Float64("k", 1)
	zeroME.Duration("k", time.Second)
	zeroME.Bytes("k", nil)
	zeroME.Array("k", nil)
	zeroME.Map("k", nil)
	zeroME.Attr(traces.String("k", "v"))

	cs := &countStringer{}
	a := traces.Stringer("s", cs)
	if cs.calls != 0 {
		t.Fatal("Stringer evaluated eagerly")
	}
	if got := encode(a); got != "lazy" || cs.calls != 1 {
		t.Fatalf("Stringer = %v (calls=%d)", got, cs.calls)
	}

	mCalls := 0
	ma := traces.Marshal("m", traces.MarshalerFunc(func(e traces.ValueEncoder) {
		mCalls++
		e.Int64(42)
	}))
	if mCalls != 0 {
		t.Fatal("Marshal evaluated eagerly")
	}
	if got := encode(ma); got != int64(42) || mCalls != 1 {
		t.Fatalf("Marshal = %v (calls=%d)", got, mCalls)
	}

	sSeqCalls := 0
	sSeq := traces.StringsSeq("ss", func(yield func(string) bool) {
		sSeqCalls++
		for _, s := range []string{"x", "y"} {
			if !yield(s) {
				return
			}
		}
	})
	if sSeqCalls != 0 {
		t.Fatal("StringsSeq evaluated eagerly")
	}
	gotSSeq, _ := encode(sSeq).([]any)
	if len(gotSSeq) != 2 || gotSSeq[0] != "x" || gotSSeq[1] != "y" || sSeqCalls != 1 {
		t.Fatalf("StringsSeq = %v (calls=%d)", gotSSeq, sSeqCalls)
	}
	if got, ok := encode(traces.StringsSeq("nil", nil)).([]any); !ok || len(got) != 0 {
		t.Fatalf("StringsSeq(nil) = %#v, want empty []any", got)
	}

	mSeqCalls := 0
	mSeq := traces.MapSeq("ms", func(yield func(traces.Attr) bool) {
		mSeqCalls++
		for _, a := range []traces.Attr{traces.String("k", "v"), traces.Int("n", 7)} {
			if !yield(a) {
				return
			}
		}
	})
	if mSeqCalls != 0 {
		t.Fatal("MapSeq evaluated eagerly")
	}
	gotMSeq, _ := encode(mSeq).(map[string]any)
	if gotMSeq["k"] != "v" || gotMSeq["n"] != int64(7) || mSeqCalls != 1 {
		t.Fatalf("MapSeq = %v (calls=%d)", gotMSeq, mSeqCalls)
	}
	gotMSeq2, _ := encode(traces.MapSeq("ms2", slices.Values([]traces.Attr{
		traces.String("k", "v"),
		traces.Int("n", 7),
	}))).(map[string]any)
	if gotMSeq2["k"] != "v" || gotMSeq2["n"] != int64(7) {
		t.Fatalf("MapSeq(slices.Values) = %v", gotMSeq2)
	}
	if got, ok := encode(traces.MapSeq("nil", nil)).(map[string]any); !ok || len(got) != 0 {
		t.Fatalf("MapSeq(nil) = %#v, want empty map[string]any", got)
	}
	if got, ok := encode(traces.Array("nil", nil)).([]any); !ok || len(got) != 0 {
		t.Fatalf("Array(nil) = %#v, want empty []any", got)
	}
	if got := encode(traces.Marshal("nil", nil)); got != nil {
		t.Fatalf("Marshal(nil) = %v, want nil", got)
	}
	if got := encode(traces.Marshal("nilfn", traces.MarshalerFunc(nil))); got != nil {
		t.Fatalf("Marshal(MarshalerFunc(nil)) = %v, want nil", got)
	}
	// Empty/nil packed slice attributes still encode empty containers/bytes.
	if got, ok := encode(traces.Bytes("emptyBytes", nil)).([]byte); !ok || len(got) != 0 {
		t.Fatalf("Bytes(nil) = %#v, want empty []byte", got)
	}
	if got, ok := encode(traces.Strings("emptyStrings")).([]any); !ok || len(got) != 0 {
		t.Fatalf("Strings() = %#v, want empty []any", got)
	}
	if got, ok := encode(traces.Map("emptyMap")).(map[string]any); !ok || len(got) != 0 {
		t.Fatalf("Map() = %#v, want empty map[string]any", got)
	}
}

func TestAttrKindAndAccessors(t *testing.T) {
	raw := []byte{1, 2, 3}
	str := traces.String("s", "hello")
	bl := traces.Bool("b", true)
	i64 := traces.Int64("i", -42)
	dur := traces.Duration("d", time.Second)
	f64 := traces.Float64("f", 3.5)
	bs := traces.Bytes("bs", raw)
	empty := traces.Attr{Key: "empty"}
	other := traces.Strings("arr", "a", "b")
	m := traces.Map("m", traces.String("k", "v"))

	if str.Kind() != traces.AttrKindString || str.AsString() != "hello" || str.AsInt64() != 0 {
		t.Fatalf("String: kind=%v val=%q", str.Kind(), str.AsString())
	}
	if bl.Kind() != traces.AttrKindBool || !bl.AsBool() || bl.AsString() != "" {
		t.Fatalf("Bool: kind=%v val=%v", bl.Kind(), bl.AsBool())
	}
	if i64.Kind() != traces.AttrKindInt64 || i64.AsInt64() != -42 || i64.AsBool() {
		t.Fatalf("Int64: kind=%v val=%d", i64.Kind(), i64.AsInt64())
	}
	if dur.Kind() != traces.AttrKindInt64 || dur.AsInt64() != int64(time.Second) {
		t.Fatalf("Duration: kind=%v val=%d", dur.Kind(), dur.AsInt64())
	}
	if f64.Kind() != traces.AttrKindFloat64 || f64.AsFloat64() != 3.5 || f64.AsBytes() != nil {
		t.Fatalf("Float64: kind=%v val=%v", f64.Kind(), f64.AsFloat64())
	}
	if bs.Kind() != traces.AttrKindBytes || !slices.Equal(bs.AsBytes(), raw) || bs.AsFloat64() != 0 {
		t.Fatalf("Bytes: kind=%v val=%v", bs.Kind(), bs.AsBytes())
	}
	if empty.Kind() != traces.AttrKindEmpty || empty.AsString() != "" || empty.AsBytes() != nil {
		t.Fatalf("Empty: kind=%v", empty.Kind())
	}
	if other.Kind() != traces.AttrKindOther || m.Kind() != traces.AttrKindOther {
		t.Fatalf("Other: strings=%v map=%v", other.Kind(), m.Kind())
	}
	if traces.Stringer("st", dualStringerMarshaler{}).Kind() != traces.AttrKindOther {
		t.Fatal("Stringer should have AttrKindOther")
	}
	if traces.Marshal("ma", dualStringerMarshaler{}).Kind() != traces.AttrKindOther {
		t.Fatal("Marshal should have AttrKindOther")
	}
}
