// Package tracecontext implements W3C Trace Context (traceparent and
// tracestate) header parsing, formatting, and propagation for [traces.SpanRef].
package tracecontext

import (
	"encoding/hex"
	"errors"
	"strings"
	"unsafe"

	"go.pact.im/x/traces"
)

const (
	// ParentHeader is the W3C Trace Context traceparent header name.
	ParentHeader = "traceparent"
	// StateHeader is the W3C Trace Context tracestate header name.
	StateHeader = "tracestate"

	mimeParentHeader = "Traceparent"
	mimeStateHeader  = "Tracestate"
)

const (
	flagSampled    byte = 0x01
	versionZero    byte = 0x00
	versionInvalid byte = 0xff
	headerLen           = 55
	delim               = '-'

	// Field offsets in the 55-byte version 00 format:
	// "00-<32 hex trace-id>-<16 hex parent-id>-<2 hex flags>".
	versionStart = 0
	versionEnd   = 2
	traceIDStart = 3
	traceIDEnd   = 35
	spanIDStart  = 36
	spanIDEnd    = 52
	flagsStart   = 53
	flagsEnd     = 55
)

// ErrInvalid is returned by [ParseParent] for malformed traceparent headers.
var ErrInvalid = errors.New("tracecontext: invalid header")

// Extract reads W3C traceparent and tracestate headers from carrier using get
// (for example [net/http.Header.Values] or
// [google.golang.org/grpc/metadata.ValueFromIncomingContext]), passing
// lowercase header names ([ParentHeader], [StateHeader]).
//
// Extract trims optional HTTP whitespace around traceparent and joins multiple
// tracestate values with ",". It returns the zero [traces.SpanRef] if there is
// no single valid traceparent; invalid tracestate values are ignored without
// invalidating traceparent. get must be non-nil.
func Extract[C any](carrier C, get func(C, string) []string) traces.SpanRef {
	ref, ok := parseParentValues(get(carrier, ParentHeader))
	if !ok {
		return traces.SpanRef{}
	}
	ref.TraceState = parseStateValues(get(carrier, StateHeader))
	return ref
}

// ExtractMIME is like [Extract] for canonical MIME header maps such as
// [net/http.Header] or [net/textproto.MIMEHeader]. A nil map returns the zero
// [traces.SpanRef].
func ExtractMIME[M ~map[string][]string](m M) traces.SpanRef {
	return extractMap(m, mimeParentHeader, mimeStateHeader)
}

// ExtractLower is like [Extract] for lowercase-keyed maps such as
// [google.golang.org/grpc/metadata.MD]. A nil map returns the zero
// [traces.SpanRef].
func ExtractLower[M ~map[string][]string](m M) traces.SpanRef {
	return extractMap(m, ParentHeader, StateHeader)
}

// Inject writes W3C traceparent and (when non-empty) tracestate headers for ref
// into carrier using set and returns the updated carrier, passing lowercase
// header names ([ParentHeader], [StateHeader]). If ref is invalid, carrier is
// returned unchanged; otherwise set must be non-nil.
//
// Because set cannot delete headers, callers reusing a carrier that may hold a
// stale tracestate should clear it or use [InjectMIME] or [InjectLower].
func Inject[C any](ref traces.SpanRef, carrier C, set func(C, string, string) C) C {
	if !ref.IsValid() {
		return carrier
	}
	carrier = set(carrier, ParentHeader, FormatParent(ref))
	if !ref.TraceState.IsEmpty() {
		carrier = set(carrier, StateHeader, ref.TraceState.String())
	}
	return carrier
}

// InjectMIME is like [Inject] for canonical MIME header maps (such as
// [net/http.Header]), overwriting existing entries and deleting Tracestate
// when ref.TraceState is empty. When ref is valid, m must be non-nil.
func InjectMIME[M ~map[string][]string](ref traces.SpanRef, m M) {
	injectMap(ref, m, mimeParentHeader, mimeStateHeader)
}

// InjectLower is like [Inject] for lowercase-keyed maps (such as
// [google.golang.org/grpc/metadata.MD]), overwriting existing entries and
// deleting tracestate when ref.TraceState is empty. When ref is valid, m must
// be non-nil.
func InjectLower[M ~map[string][]string](ref traces.SpanRef, m M) {
	injectMap(ref, m, ParentHeader, StateHeader)
}

func extractMap[M ~map[string][]string](m M, parentKey, stateKey string) traces.SpanRef {
	ref, ok := parseParentValues(m[parentKey])
	if !ok {
		return traces.SpanRef{}
	}
	ref.TraceState = parseStateValues(m[stateKey])
	return ref
}

type parentEntry struct {
	vals [1]string
	buf  [headerLen]byte
}

type traceEntry struct {
	vals [2]string
	buf  [headerLen]byte
}

func injectMap[M ~map[string][]string](ref traces.SpanRef, m M, parentKey, stateKey string) {
	if !ref.IsValid() {
		return
	}
	// Pack the formatted traceparent bytes alongside the map value slice so
	// header injection takes a single immutable heap allocation (80 B without
	// tracestate, 96 B with tracestate) instead of two. Full-slice expressions
	// cap each entry at len==cap==1 so subsequent appends never alias siblings.
	if ref.TraceState.IsEmpty() {
		e := new(parentEntry)
		formatParentInto(&e.buf, ref)
		e.vals[0] = unsafe.String(&e.buf[0], len(e.buf))
		if len(m) > 0 {
			delete(m, stateKey)
		}
		m[parentKey] = e.vals[0:1:1]
		return
	}
	e := new(traceEntry)
	formatParentInto(&e.buf, ref)
	e.vals[0] = unsafe.String(&e.buf[0], len(e.buf))
	e.vals[1] = ref.TraceState.String()
	m[parentKey] = e.vals[0:1:1]
	m[stateKey] = e.vals[1:2:2]
}

func parseParentValues(tp []string) (traces.SpanRef, bool) {
	if len(tp) != 1 {
		return traces.SpanRef{}, false
	}
	ref, err := ParseParent(trimOWS(tp[0]))
	if err != nil {
		return traces.SpanRef{}, false
	}
	return ref, true
}

func trimOWS(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	end := len(s)
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return s[start:end]
}

func parseStateValues(states []string) traces.TraceState {
	if len(states) == 0 {
		return traces.TraceState{}
	}
	ts, _ := traces.ParseTraceState(strings.Join(states, ","))
	return ts
}

func formatParentInto(b *[headerLen]byte, ref traces.SpanRef) {
	b[0], b[1], b[versionEnd] = '0', '0', delim
	hex.Encode(b[traceIDStart:traceIDEnd], ref.TraceID[:])
	b[traceIDEnd] = delim
	hex.Encode(b[spanIDStart:spanIDEnd], ref.SpanID[:])
	b[spanIDEnd] = delim
	b[flagsStart] = '0'
	if ref.Sampled {
		b[flagsStart+1] = '1'
	} else {
		b[flagsStart+1] = '0'
	}
}

// FormatParent formats ref as a version 00 W3C traceparent header value
// unconditionally without checking [traces.SpanRef.IsValid].
func FormatParent(ref traces.SpanRef) string {
	var b [headerLen]byte
	formatParentInto(&b, ref)
	return string(b[:])
}

// ParseParent parses a strict W3C traceparent header value (without trimming
// whitespace) and marks the returned [traces.SpanRef] as remote.
//
// It supports version 00 and forward-compatible future versions (01..fe),
// returning the zero [traces.SpanRef] and [ErrInvalid] on malformed input,
// version ff, uppercase hex, or all-zero IDs.
func ParseParent(s string) (traces.SpanRef, error) {
	if len(s) < headerLen ||
		s[versionEnd] != delim ||
		s[traceIDEnd] != delim ||
		s[spanIDEnd] != delim {
		return traces.SpanRef{}, ErrInvalid
	}
	vHi, vLo := lowerHexTable[s[versionStart]], lowerHexTable[s[versionStart+1]]
	if (vHi|vLo)&0x80 != 0 {
		return traces.SpanRef{}, ErrInvalid
	}
	version := vHi<<4 | vLo
	if version == versionInvalid {
		return traces.SpanRef{}, ErrInvalid
	}
	// Version 00 has exact length 55. Future versions may append dash-separated
	// fields (with non-empty content after the dash); we parse the version 00
	// prefix and ignore trailing fields.
	if version == versionZero && len(s) != headerLen ||
		len(s) > headerLen && (s[headerLen] != delim || len(s) == headerLen+1) {
		return traces.SpanRef{}, ErrInvalid
	}
	fHi, fLo := lowerHexTable[s[flagsStart]], lowerHexTable[s[flagsStart+1]]
	var ref traces.SpanRef
	if (fHi|fLo)&0x80 != 0 ||
		!decodeLowerHex(ref.TraceID[:], s[traceIDStart:traceIDEnd]) ||
		!decodeLowerHex(ref.SpanID[:], s[spanIDStart:spanIDEnd]) {
		return traces.SpanRef{}, ErrInvalid
	}
	if !ref.IsValid() {
		return traces.SpanRef{}, ErrInvalid
	}
	ref.Sampled = (fHi<<4|fLo)&flagSampled != 0
	ref.Remote = true
	return ref, nil
}

var lowerHexTable = func() [256]byte {
	var t [256]byte
	for i := range t {
		t[i] = 0xff
	}
	for c := byte('0'); c <= '9'; c++ {
		t[c] = c - '0'
	}
	for c := byte('a'); c <= 'f'; c++ {
		t[c] = c - 'a' + 10
	}
	return t
}()

// decodeLowerHex validates and decodes lowercase hex in a single pass instead
// of scanning twice with a separate validation loop and hex.Decode. Callers
// must pass len(s) == len(dst)*2.
func decodeLowerHex(dst []byte, s string) bool {
	_ = s[len(dst)*2-1]
	for i := range dst {
		hi := lowerHexTable[s[i*2]]
		lo := lowerHexTable[s[i*2+1]]
		if (hi|lo)&0x80 != 0 {
			return false
		}
		dst[i] = hi<<4 | lo
	}
	return true
}
