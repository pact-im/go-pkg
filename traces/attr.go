package traces

import (
	"fmt"
	"iter"
	"math"
	"time"
)

// Encoder encodes a single attribute value into a backend-specific
// representation.
type Encoder interface {
	// String encodes a string value.
	String(v string)
	// Bool encodes a bool value.
	Bool(v bool)
	// Int64 encodes an int64 value.
	Int64(v int64)
	// Float64 encodes a float64 value.
	Float64(v float64)
	// Bytes encodes a byte slice value.
	Bytes(v []byte)
	// Array encodes a sequence of values by invoking f with an element
	// [Encoder]. Each method call on elem appends one element to the array.
	Array(f func(elem Encoder))
	// Map encodes a key-value map by invoking f with a field constructor.
	// Calling field(key) returns an [Encoder] for that entry’s value.
	Map(f func(field func(key string) Encoder))
}

// Marshaler encodes itself into an [Encoder]. It is invoked lazily by
// consumers (such as exporters or test recorders) and is never called for
// unsampled or discarded spans. Implementations must remain safe to read until
// export completes.
type Marshaler interface {
	// MarshalTrace encodes the value into e.
	MarshalTrace(e Encoder)
}

// MarshalerFunc is a function that implements the [Marshaler] interface.
type MarshalerFunc func(e Encoder)

// MarshalTrace implements the [Marshaler] interface.
func (f MarshalerFunc) MarshalTrace(e Encoder) {
	f(e)
}

type attrKind uint8

const (
	kindEmpty attrKind = iota
	kindString
	kindBool
	kindInt64
	kindFloat64
	kindStringer
	kindMarshaler
)

// Attr is a key-value attribute attached to a span or resource.
// Scalar and string values are stored inline without heap allocations.
type Attr struct {
	// Key is the attribute name.
	Key string

	kind attrKind
	num  uint64
	str  string
	val  any
}

// Encode writes the attribute’s value into e.
func (a Attr) Encode(e Encoder) {
	switch a.kind {
	case kindString:
		e.String(a.str)
	case kindBool:
		e.Bool(a.num != 0)
	case kindInt64:
		e.Int64(int64(a.num))
	case kindFloat64:
		e.Float64(math.Float64frombits(a.num))
	case kindStringer:
		e.String(a.val.(fmt.Stringer).String())
	case kindMarshaler:
		a.val.(Marshaler).MarshalTrace(e)
	}
}

// String returns a string [Attr].
func String(k, v string) Attr {
	return Attr{Key: k, kind: kindString, str: v}
}

// Bool returns a bool [Attr].
func Bool(k string, v bool) Attr {
	var n uint64
	if v {
		n = 1
	}
	return Attr{Key: k, kind: kindBool, num: n}
}

// Int returns an int64 [Attr] from an int.
func Int(k string, v int) Attr {
	return Attr{Key: k, kind: kindInt64, num: uint64(int64(v))}
}

// Int64 returns an int64 [Attr].
func Int64(k string, v int64) Attr {
	return Attr{Key: k, kind: kindInt64, num: uint64(v)}
}

// Float64 returns a float64 [Attr].
func Float64(k string, v float64) Attr {
	return Attr{Key: k, kind: kindFloat64, num: math.Float64bits(v)}
}

// Duration returns an int64 nanoseconds [Attr].
func Duration(k string, d time.Duration) Attr {
	return Attr{Key: k, kind: kindInt64, num: uint64(int64(d))}
}

// Bytes returns a byte slice [Attr]. The caller must not modify b afterwards.
func Bytes(k string, b []byte) Attr {
	return Marshal(k, bytesMarshaler(b))
}

// Strings returns a string array [Attr]. The caller must not modify vs
// afterwards.
func Strings(k string, vs ...string) Attr {
	return Marshal(k, stringsMarshaler(vs))
}

// StringsSeq returns a string array [Attr] whose elements are yielded lazily
// from seq during [Attr.Encode]. If seq is nil, the attribute encodes nothing.
func StringsSeq(k string, seq iter.Seq[string]) Attr {
	if seq == nil {
		return Attr{Key: k}
	}
	return Marshal(k, stringsSeqMarshaler(seq))
}

// Array returns an array [Attr] whose elements are encoded lazily by f.
func Array(k string, f func(elem Encoder)) Attr {
	if f == nil {
		return Attr{Key: k}
	}
	return Marshal(k, arrayMarshaler(f))
}

// Map returns a nested key-value map [Attr]. The caller must not modify attrs
// afterwards.
func Map(k string, attrs ...Attr) Attr {
	return Marshal(k, mapMarshaler(attrs))
}

// MapSeq returns a nested key-value map [Attr] whose entries are yielded lazily
// from seq during [Attr.Encode]. If seq is nil, the attribute encodes nothing.
func MapSeq(k string, seq iter.Seq[Attr]) Attr {
	if seq == nil {
		return Attr{Key: k}
	}
	return Marshal(k, mapSeqMarshaler(seq))
}

// Stringer returns a string [Attr] whose value is computed lazily via v.String
// during [Attr.Encode]. If v is nil, the attribute encodes nothing.
func Stringer(k string, v fmt.Stringer) Attr {
	if v == nil {
		return Attr{Key: k}
	}
	return Attr{Key: k, kind: kindStringer, val: v}
}

// Marshal returns an [Attr] encoded lazily via m. If m is nil, the attribute
// encodes nothing.
func Marshal(k string, m Marshaler) Attr {
	if m == nil {
		return Attr{Key: k}
	}
	return Attr{Key: k, kind: kindMarshaler, val: m}
}

type bytesMarshaler []byte

func (b bytesMarshaler) MarshalTrace(e Encoder) {
	e.Bytes(b)
}

type stringsMarshaler []string

func (vs stringsMarshaler) MarshalTrace(e Encoder) {
	e.Array(func(elem Encoder) {
		for _, s := range vs {
			elem.String(s)
		}
	})
}

type stringsSeqMarshaler iter.Seq[string]

func (seq stringsSeqMarshaler) MarshalTrace(e Encoder) {
	e.Array(func(elem Encoder) {
		for s := range seq {
			elem.String(s)
		}
	})
}

type arrayMarshaler func(elem Encoder)

func (f arrayMarshaler) MarshalTrace(e Encoder) {
	e.Array(f)
}

type mapMarshaler []Attr

func (attrs mapMarshaler) MarshalTrace(e Encoder) {
	e.Map(func(field func(key string) Encoder) {
		for _, child := range attrs {
			child.Encode(field(child.Key))
		}
	})
}

type mapSeqMarshaler iter.Seq[Attr]

func (seq mapSeqMarshaler) MarshalTrace(e Encoder) {
	e.Map(func(field func(key string) Encoder) {
		for child := range seq {
			child.Encode(field(child.Key))
		}
	})
}
