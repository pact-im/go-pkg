package traces_test

import (
	"slices"
	"testing"
	"time"

	"go.pact.im/x/traces"
)

type captureEncoder struct {
	val any
}

func (c *captureEncoder) String(v string)   { c.val = v }
func (c *captureEncoder) Bool(v bool)       { c.val = v }
func (c *captureEncoder) Int64(v int64)     { c.val = v }
func (c *captureEncoder) Float64(v float64) { c.val = v }
func (c *captureEncoder) Bytes(v []byte)    { c.val = v }
func (c *captureEncoder) Array(f func(traces.Encoder)) {
	var xs []any
	f(&sliceAppender{dst: &xs})
	c.val = xs
}

func (c *captureEncoder) Map(f func(func(string) traces.Encoder)) {
	m := make(map[string]any)
	f(func(k string) traces.Encoder {
		return &mapSetter{m: m, k: k}
	})
	c.val = m
}

type sliceAppender struct{ dst *[]any }

func (s *sliceAppender) String(v string)   { *s.dst = append(*s.dst, v) }
func (s *sliceAppender) Bool(v bool)       { *s.dst = append(*s.dst, v) }
func (s *sliceAppender) Int64(v int64)     { *s.dst = append(*s.dst, v) }
func (s *sliceAppender) Float64(v float64) { *s.dst = append(*s.dst, v) }
func (s *sliceAppender) Bytes(v []byte)    { *s.dst = append(*s.dst, v) }
func (s *sliceAppender) Array(f func(traces.Encoder)) {
	var c captureEncoder
	c.Array(f)
	*s.dst = append(*s.dst, c.val)
}

func (s *sliceAppender) Map(f func(func(string) traces.Encoder)) {
	var c captureEncoder
	c.Map(f)
	*s.dst = append(*s.dst, c.val)
}

type mapSetter struct {
	m map[string]any
	k string
}

func (m *mapSetter) String(v string)   { m.m[m.k] = v }
func (m *mapSetter) Bool(v bool)       { m.m[m.k] = v }
func (m *mapSetter) Int64(v int64)     { m.m[m.k] = v }
func (m *mapSetter) Float64(v float64) { m.m[m.k] = v }
func (m *mapSetter) Bytes(v []byte)    { m.m[m.k] = v }
func (m *mapSetter) Array(f func(traces.Encoder)) {
	var c captureEncoder
	c.Array(f)
	m.m[m.k] = c.val
}

func (m *mapSetter) Map(f func(func(string) traces.Encoder)) {
	var c captureEncoder
	c.Map(f)
	m.m[m.k] = c.val
}

type countStringer struct{ calls int }

func (c *countStringer) String() string {
	c.calls++
	return "lazy"
}

func encode(a traces.Attr) any {
	var c captureEncoder
	a.Encode(&c)
	return c.val
}

func TestAttrsEncode(t *testing.T) {
	if got := encode(traces.String("k", "v")); got != "v" {
		t.Fatalf("String = %v", got)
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
		traces.Int("b", 2),
	)).(map[string]any)
	if gotMap["a"] != "1" || gotMap["b"] != int64(2) {
		t.Fatalf("Map = %v", gotMap)
	}

	cs := &countStringer{}
	a := traces.Stringer("s", cs)
	if cs.calls != 0 {
		t.Fatal("Stringer evaluated eagerly")
	}
	if got := encode(a); got != "lazy" || cs.calls != 1 {
		t.Fatalf("Stringer = %v (calls=%d)", got, cs.calls)
	}

	mCalls := 0
	ma := traces.Marshal("m", traces.MarshalerFunc(func(e traces.Encoder) {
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
	if got := encode(traces.StringsSeq("nil", nil)); got != nil {
		t.Fatalf("StringsSeq(nil) = %v, want nil", got)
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
	if got := encode(traces.MapSeq("nil", nil)); got != nil {
		t.Fatalf("MapSeq(nil) = %v, want nil", got)
	}
}
