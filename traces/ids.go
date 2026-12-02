package traces

import (
	crand "crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"math/rand/v2"
	"sync"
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
	return hex.EncodeToString(id[:])
}

// String returns the 16-character lowercase hex encoding of id.
func (id SpanID) String() string {
	return hex.EncodeToString(id[:])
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

// RandomIDs returns an [IDSource] backed by a ChaCha8 generator seeded from
// [crypto/rand]. It is safe for concurrent use.
func RandomIDs() IDSource {
	var seed [32]byte
	_, _ = crand.Read(seed[:])
	return &randomIDs{rng: rand.NewChaCha8(seed)}
}

type randomIDs struct {
	mu  sync.Mutex
	rng *rand.ChaCha8
}

func (r *randomIDs) NewTraceID() (id TraceID) {
	for !id.IsValid() {
		r.mu.Lock()
		binary.LittleEndian.PutUint64(id[:8], r.rng.Uint64())
		binary.LittleEndian.PutUint64(id[8:], r.rng.Uint64())
		r.mu.Unlock()
	}
	return id
}

func (r *randomIDs) NewSpanID() (id SpanID) {
	for !id.IsValid() {
		r.mu.Lock()
		binary.LittleEndian.PutUint64(id[:], r.rng.Uint64())
		r.mu.Unlock()
	}
	return id
}
