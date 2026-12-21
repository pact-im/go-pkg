package traces

import (
	"encoding/binary"
	"encoding/hex"
	"math/rand/v2"
)

// TraceID is a 16-byte W3C trace identifier.
type TraceID [16]byte

// SpanID is an 8-byte W3C span identifier.
type SpanID [8]byte

// IsValid reports whether id is non-zero.
func (id TraceID) IsValid() bool {
	return id != TraceID{}
}

// IsValid reports whether id is non-zero.
func (id SpanID) IsValid() bool {
	return id != SpanID{}
}

// String returns the 32-character lowercase hex encoding of id.
func (id TraceID) String() string {
	var buf [32]byte
	hex.Encode(buf[:], id[:])
	return string(buf[:])
}

// String returns the 16-character lowercase hex encoding of id.
func (id SpanID) String() string {
	var buf [16]byte
	hex.Encode(buf[:], id[:])
	return string(buf[:])
}

// IDSource generates trace and span identifiers for a [Tracer].
// Implementations must be safe for concurrent use and must return valid
// (non-zero) identifiers.
type IDSource interface {
	// NewTraceID returns a new valid [TraceID].
	NewTraceID() TraceID
	// NewSpanID returns a new valid [SpanID].
	NewSpanID() SpanID
}

// RandomIDs returns an [IDSource] backed by f, which must be safe for
// concurrent use. If f is nil, it defaults to [math/rand/v2.Uint64].
//
// Zero draws are retried so returned IDs are always valid; f must not return
// zero indefinitely.
func RandomIDs(f func() uint64) IDSource {
	if f == nil {
		return defaultRandomIDs{}
	}
	return randomIDs(f)
}

func newRandomTraceID() (id TraceID) {
	for {
		a, b := rand.Uint64(), rand.Uint64()
		if a|b != 0 {
			binary.LittleEndian.PutUint64(id[:8], a)
			binary.LittleEndian.PutUint64(id[8:], b)
			return id
		}
	}
}

func newRandomSpanID() (id SpanID) {
	for {
		if v := rand.Uint64(); v != 0 {
			binary.LittleEndian.PutUint64(id[:], v)
			return id
		}
	}
}

type defaultRandomIDs struct{}

func (defaultRandomIDs) NewTraceID() TraceID {
	return newRandomTraceID()
}

func (defaultRandomIDs) NewSpanID() SpanID {
	return newRandomSpanID()
}

type randomIDs func() uint64

func (f randomIDs) NewTraceID() (id TraceID) {
	a, b := f(), f()
	for a|b == 0 {
		a, b = f(), f()
	}
	binary.LittleEndian.PutUint64(id[:8], a)
	binary.LittleEndian.PutUint64(id[8:], b)
	return id
}

func (f randomIDs) NewSpanID() (id SpanID) {
	v := f()
	for v == 0 {
		v = f()
	}
	binary.LittleEndian.PutUint64(id[:], v)
	return id
}
