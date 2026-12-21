package traces

import (
	"fmt"
	"iter"
	"math"
	"time"
	"unsafe"
)

// Encoder receives a stream of attribute value tokens from [Attr.Encode].
// Exporters and test recorders implement this interface to consume attribute
// values directly.
type Encoder interface {
	// String encodes a string value.
	String(v string)
	// Bool encodes a bool value.
	Bool(v bool)
	// Int64 encodes an int64 value.
	Int64(v int64)
	// Float64 encodes a float64 value.
	Float64(v float64)
	// Bytes encodes a byte slice value. Implementations must copy v if they
	// keep it after Bytes returns.
	Bytes(v []byte)
	// BeginArray opens an array value. Subsequent values belong to the array
	// until the matching [Encoder.EndArray] call.
	BeginArray()
	// EndArray closes the current array value.
	EndArray()
	// BeginMap opens a key-value map value. Each entry consists of [Encoder.Key]
	// followed by a value (or no value if an entry is omitted), terminated by
	// [Encoder.EndMap].
	BeginMap()
	// Key sets the key for the next entry in the current map. If another Key or
	// [Encoder.EndMap] is called before any value is encoded, the empty entry is
	// omitted.
	Key(k string)
	// EndMap closes the current map value.
	EndMap()
}

// ValueEncoder encodes attribute values into an [Encoder]. Values are obtained
// via [Marshaler.MarshalTrace], [Array], [ValueEncoder.Array], or
// [MapEncoder.Array].
//
// Inside [Marshaler.MarshalTrace], callers must invoke at most one method on e
// (invoking none omits the attribute). Inside array callbacks, callers may
// invoke methods zero or more times, once per element. Methods on the zero
// ValueEncoder are no-ops.
type ValueEncoder struct {
	enc Encoder
}

// String encodes a string value.
func (e ValueEncoder) String(v string) {
	if e.enc != nil {
		e.enc.String(v)
	}
}

// Bool encodes a bool value.
func (e ValueEncoder) Bool(v bool) {
	if e.enc != nil {
		e.enc.Bool(v)
	}
}

// Int encodes an int as an int64 value.
func (e ValueEncoder) Int(v int) {
	if e.enc != nil {
		e.enc.Int64(int64(v))
	}
}

// Int64 encodes an int64 value.
func (e ValueEncoder) Int64(v int64) {
	if e.enc != nil {
		e.enc.Int64(v)
	}
}

// Float64 encodes a float64 value.
func (e ValueEncoder) Float64(v float64) {
	if e.enc != nil {
		e.enc.Float64(v)
	}
}

// Duration encodes d as an int64 nanoseconds value.
func (e ValueEncoder) Duration(d time.Duration) {
	if e.enc != nil {
		e.enc.Int64(int64(d))
	}
}

// Bytes encodes a byte slice value.
func (e ValueEncoder) Bytes(v []byte) {
	if e.enc != nil {
		e.enc.Bytes(v)
	}
}

// Array encodes a sequence of values by invoking f with an element
// [ValueEncoder]. A nil f encodes an empty array.
func (e ValueEncoder) Array(f func(elem ValueEncoder)) {
	if e.enc == nil {
		return
	}
	e.enc.BeginArray()
	if f != nil {
		f(e)
	}
	e.enc.EndArray()
}

// Map encodes a key-value map by invoking f with a [MapEncoder]. A nil f
// encodes an empty map.
func (e ValueEncoder) Map(f func(m MapEncoder)) {
	if e.enc == nil {
		return
	}
	e.enc.BeginMap()
	if f != nil {
		f(MapEncoder{enc: e.enc})
	}
	e.enc.EndMap()
}

// MapEncoder encodes key-value entries of a map attribute into an [Encoder].
// Values are obtained via [ValueEncoder.Map] or [MapEncoder.Map]. Methods on
// the zero MapEncoder are no-ops.
type MapEncoder struct {
	enc Encoder
}

// String encodes a string entry under key k.
func (m MapEncoder) String(k, v string) {
	if m.enc != nil {
		m.enc.Key(k)
		m.enc.String(v)
	}
}

// Bool encodes a bool entry under key k.
func (m MapEncoder) Bool(k string, v bool) {
	if m.enc != nil {
		m.enc.Key(k)
		m.enc.Bool(v)
	}
}

// Int encodes an int entry under key k as an int64 value.
func (m MapEncoder) Int(k string, v int) {
	if m.enc != nil {
		m.enc.Key(k)
		m.enc.Int64(int64(v))
	}
}

// Int64 encodes an int64 entry under key k.
func (m MapEncoder) Int64(k string, v int64) {
	if m.enc != nil {
		m.enc.Key(k)
		m.enc.Int64(v)
	}
}

// Float64 encodes a float64 entry under key k.
func (m MapEncoder) Float64(k string, v float64) {
	if m.enc != nil {
		m.enc.Key(k)
		m.enc.Float64(v)
	}
}

// Duration encodes d under key k as an int64 nanoseconds value.
func (m MapEncoder) Duration(k string, d time.Duration) {
	if m.enc != nil {
		m.enc.Key(k)
		m.enc.Int64(int64(d))
	}
}

// Bytes encodes a byte slice entry under key k.
func (m MapEncoder) Bytes(k string, v []byte) {
	if m.enc != nil {
		m.enc.Key(k)
		m.enc.Bytes(v)
	}
}

// Array encodes a nested array entry under key k. A nil f encodes an empty
// array.
func (m MapEncoder) Array(k string, f func(elem ValueEncoder)) {
	if m.enc == nil {
		return
	}
	m.enc.Key(k)
	m.enc.BeginArray()
	if f != nil {
		f(ValueEncoder{enc: m.enc})
	}
	m.enc.EndArray()
}

// Map encodes a nested map entry under key k. A nil f encodes an empty map.
func (m MapEncoder) Map(k string, f func(m MapEncoder)) {
	if m.enc == nil {
		return
	}
	m.enc.Key(k)
	m.enc.BeginMap()
	if f != nil {
		f(m)
	}
	m.enc.EndMap()
}

// Attr encodes a under a.Key. If a has no value (such as the zero [Attr] or a
// nil [fmt.Stringer] or [Marshaler]), the entry is omitted.
func (m MapEncoder) Attr(a Attr) {
	if m.enc != nil {
		m.enc.Key(a.Key)
		a.Encode(m.enc)
	}
}

// Marshaler encodes itself into a [ValueEncoder]. It is invoked lazily by
// consumers (such as exporters or test recorders) and is never called for
// unsampled or discarded spans.
//
// MarshalTrace must invoke at most one method on e; invoking none omits the
// attribute. It may be called after [Span.End], concurrently, or more than
// once if multiple consumers inspect the [Record], so captured state must
// remain safe to read until export completes.
type Marshaler interface {
	// MarshalTrace encodes the value into e.
	MarshalTrace(e ValueEncoder)
}

// MarshalerFunc is a function that implements the [Marshaler] interface.
// A nil MarshalerFunc is a no-op that omits the attribute.
type MarshalerFunc func(e ValueEncoder)

// MarshalTrace implements the [Marshaler] interface.
func (f MarshalerFunc) MarshalTrace(e ValueEncoder) {
	if f != nil {
		f(e)
	}
}

type (
	stringptr  *byte
	bytesptr   *byte
	stringsptr *string
	attrsptr   *Attr
)

type attrKind uint8

const (
	kindBool attrKind = iota + 1
	kindInt64
	kindFloat64
)

// AttrKind describes the kind of value stored in an [Attr].
type AttrKind uint8

// Attribute value kinds.
const (
	// AttrKindEmpty represents an attribute with no value (such as the zero
	// [Attr] or a nil [fmt.Stringer] or [Marshaler]).
	AttrKindEmpty AttrKind = iota
	// AttrKindString represents a string value created by [String].
	AttrKindString
	// AttrKindBool represents a bool value created by [Bool].
	AttrKindBool
	// AttrKindInt64 represents an int64 value created by [Int], [Int64], or
	// [Duration].
	AttrKindInt64
	// AttrKindFloat64 represents a float64 value created by [Float64].
	AttrKindFloat64
	// AttrKindBytes represents a byte slice value created by [Bytes].
	AttrKindBytes
	// AttrKindOther represents a compound or lazily encoded value (such as
	// [Strings], [Array], [Map], [Stringer], or [Marshal]); inspect it via
	// [Attr.Encode].
	AttrKindOther
)

// Attr is a key-value attribute attached to a span or resource.
//
// The zero Attr has kind [AttrKindEmpty] and encodes nothing. Attr values must
// not be compared with ==. Slice-backed attributes ([Bytes], [Strings], [Map])
// alias the caller’s slice without copying; callers must not modify it
// afterwards.
type Attr struct {
	// Key is the attribute name.
	Key string

	// Packed into 40 bytes using the same unsafe.StringData / unsafe.SliceData
	// layout as log/slog.Value: num holds scalar bits (or length for packed
	// strings and slices), and val holds the kind marker, typed pointer,
	// fmt.Stringer, or Marshaler.
	num uint64
	val any
}

// Kind returns the [AttrKind] of a’s value.
func (a Attr) Kind() AttrKind {
	switch v := a.val.(type) {
	case nil:
		return AttrKindEmpty
	case stringptr:
		return AttrKindString
	case bytesptr:
		return AttrKindBytes
	case attrKind:
		switch v {
		case kindBool:
			return AttrKindBool
		case kindInt64:
			return AttrKindInt64
		case kindFloat64:
			return AttrKindFloat64
		}
	}
	return AttrKindOther
}

// AsString returns a’s string value if a.Kind() == [AttrKindString], or ""
// otherwise.
func (a Attr) AsString() string {
	if p, ok := a.val.(stringptr); ok {
		return unsafe.String(p, a.num)
	}
	return ""
}

// AsBool returns a’s bool value if a.Kind() == [AttrKindBool], or false
// otherwise.
func (a Attr) AsBool() bool {
	if v, ok := a.val.(attrKind); ok && v == kindBool {
		return a.num != 0
	}
	return false
}

// AsInt64 returns a’s int64 value if a.Kind() == [AttrKindInt64], or 0
// otherwise.
func (a Attr) AsInt64() int64 {
	if v, ok := a.val.(attrKind); ok && v == kindInt64 {
		return int64(a.num)
	}
	return 0
}

// AsFloat64 returns a’s float64 value if a.Kind() == [AttrKindFloat64], or 0
// otherwise.
func (a Attr) AsFloat64() float64 {
	if v, ok := a.val.(attrKind); ok && v == kindFloat64 {
		return math.Float64frombits(a.num)
	}
	return 0
}

// AsBytes returns a’s byte slice value if a.Kind() == [AttrKindBytes], or nil
// otherwise. Callers must not modify the returned slice.
func (a Attr) AsBytes() []byte {
	if p, ok := a.val.(bytesptr); ok {
		return unsafe.Slice(p, a.num)
	}
	return nil
}

// Encode writes the attribute’s value into e. If e is nil or a has kind
// [AttrKindEmpty], Encode is a no-op.
func (a Attr) Encode(e Encoder) {
	if e == nil {
		return
	}
	switch v := a.val.(type) {
	case nil:
		return
	case stringptr:
		e.String(unsafe.String(v, a.num))
	case bytesptr:
		e.Bytes(unsafe.Slice(v, a.num))
	case stringsptr:
		e.BeginArray()
		for _, s := range unsafe.Slice(v, a.num) {
			e.String(s)
		}
		e.EndArray()
	case attrsptr:
		e.BeginMap()
		children := unsafe.Slice(v, a.num)
		for i := range children {
			e.Key(children[i].Key)
			children[i].Encode(e)
		}
		e.EndMap()
	case attrKind:
		switch v {
		case kindBool:
			e.Bool(a.num != 0)
		case kindInt64:
			e.Int64(int64(a.num))
		case kindFloat64:
			e.Float64(math.Float64frombits(a.num))
		}
	default:
		if a.num == 1 {
			v.(Marshaler).MarshalTrace(ValueEncoder{enc: e})
		} else {
			e.String(v.(fmt.Stringer).String())
		}
	}
}

// String returns a string [Attr].
func String(k, v string) Attr {
	return Attr{Key: k, num: uint64(len(v)), val: stringptr(unsafe.StringData(v))}
}

// Bool returns a bool [Attr].
func Bool(k string, v bool) Attr {
	var n uint64
	if v {
		n = 1
	}
	return Attr{Key: k, num: n, val: kindBool}
}

// Int returns an int64 [Attr] from an int.
func Int(k string, v int) Attr {
	return Attr{Key: k, num: uint64(int64(v)), val: kindInt64}
}

// Int64 returns an int64 [Attr].
func Int64(k string, v int64) Attr {
	return Attr{Key: k, num: uint64(v), val: kindInt64}
}

// Float64 returns a float64 [Attr].
func Float64(k string, v float64) Attr {
	return Attr{Key: k, num: math.Float64bits(v), val: kindFloat64}
}

// Duration returns an int64 nanoseconds [Attr].
func Duration(k string, d time.Duration) Attr {
	return Attr{Key: k, num: uint64(int64(d)), val: kindInt64}
}

// Bytes returns a byte slice [Attr]. The caller must not modify b afterwards.
func Bytes(k string, b []byte) Attr {
	return Attr{Key: k, num: uint64(len(b)), val: bytesptr(unsafe.SliceData(b))}
}

// Strings returns a string array [Attr]. The caller must not modify vs
// afterwards.
func Strings(k string, vs ...string) Attr {
	return Attr{Key: k, num: uint64(len(vs)), val: stringsptr(unsafe.SliceData(vs))}
}

// StringsSeq returns a string array [Attr] evaluated lazily like [Marshal].
// A nil seq encodes an empty array.
func StringsSeq(k string, seq iter.Seq[string]) Attr {
	if seq == nil {
		return Strings(k)
	}
	return Marshal(k, stringsSeqMarshaler(seq))
}

// Array returns an array [Attr] evaluated lazily like [Marshal]. A nil f
// encodes an empty array.
func Array(k string, f func(elem ValueEncoder)) Attr {
	if f == nil {
		return Strings(k)
	}
	return Marshal(k, arrayMarshaler(f))
}

// Map returns a nested key-value map [Attr]. The caller must not modify attrs
// afterwards.
func Map(k string, attrs ...Attr) Attr {
	return Attr{Key: k, num: uint64(len(attrs)), val: attrsptr(unsafe.SliceData(attrs))}
}

// MapSeq returns a nested key-value map [Attr] evaluated lazily like [Marshal].
// A nil seq encodes an empty map.
func MapSeq(k string, seq iter.Seq[Attr]) Attr {
	if seq == nil {
		return Map(k)
	}
	return Marshal(k, mapSeqMarshaler(seq))
}

// Stringer returns a string [Attr] evaluated lazily via v.String like
// [Marshal]. If v is nil, the attribute encodes nothing.
func Stringer(k string, v fmt.Stringer) Attr {
	if v == nil {
		return Attr{Key: k}
	}
	return Attr{Key: k, num: 0, val: v}
}

// Marshal returns an [Attr] encoded lazily via m. If m is nil, the attribute
// encodes nothing.
func Marshal(k string, m Marshaler) Attr {
	if m == nil {
		return Attr{Key: k}
	}
	return Attr{Key: k, num: 1, val: m}
}

type stringsSeqMarshaler iter.Seq[string]

func (seq stringsSeqMarshaler) MarshalTrace(e ValueEncoder) {
	e.enc.BeginArray()
	for s := range seq {
		e.enc.String(s)
	}
	e.enc.EndArray()
}

type arrayMarshaler func(elem ValueEncoder)

func (f arrayMarshaler) MarshalTrace(e ValueEncoder) {
	e.Array(f)
}

type mapSeqMarshaler iter.Seq[Attr]

func (seq mapSeqMarshaler) MarshalTrace(e ValueEncoder) {
	e.enc.BeginMap()
	for child := range seq {
		e.enc.Key(child.Key)
		child.Encode(e.enc)
	}
	e.enc.EndMap()
}
