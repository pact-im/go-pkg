// Package traceparent implements W3C Trace Context traceparent header parsing,
// formatting, and propagation for [traces.SpanRef].
package traceparent

import (
	"encoding/hex"
	"errors"

	"go.pact.im/x/traces"
)

// Header is the W3C Trace Context traceparent HTTP header name.
const Header = "traceparent"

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

// ErrInvalid is returned by [Parse] for malformed traceparent headers.
var ErrInvalid = errors.New("traceparent: invalid header")

// Extract reads a W3C traceparent header using get (for example
// [net/http.Header.Values]). It returns the zero [traces.SpanRef] if there is
// no single valid traceparent header.
func Extract(get func(key string) []string) traces.SpanRef {
	tp := get(Header)
	if len(tp) != 1 {
		return traces.SpanRef{}
	}
	ref, err := Parse(tp[0])
	if err != nil {
		return traces.SpanRef{}
	}
	return ref
}

// Inject writes a W3C traceparent header for ref using set (for example
// [net/http.Header.Set]). It does nothing if ref is invalid.
func Inject(ref traces.SpanRef, set func(key, value string)) {
	if !ref.IsValid() {
		return
	}
	set(Header, Format(ref))
}

// Format formats ref as a version 00 W3C traceparent header value.
func Format(ref traces.SpanRef) string {
	var flags byte
	if ref.Sampled {
		flags = flagSampled
	}
	var b [headerLen]byte
	b[0], b[1], b[versionEnd] = '0', '0', delim
	hex.Encode(b[traceIDStart:traceIDEnd], ref.TraceID[:])
	b[traceIDEnd] = delim
	hex.Encode(b[spanIDStart:spanIDEnd], ref.SpanID[:])
	b[spanIDEnd] = delim
	hex.Encode(b[flagsStart:flagsEnd], []byte{flags})
	return string(b[:])
}

// Parse parses a W3C traceparent header value.
func Parse(s string) (traces.SpanRef, error) {
	var ref traces.SpanRef
	if len(s) < headerLen ||
		s[versionEnd] != delim ||
		s[traceIDEnd] != delim ||
		s[spanIDEnd] != delim {
		return ref, ErrInvalid
	}
	var version [1]byte
	if !decodeLowerHex(version[:], s[versionStart:versionEnd]) ||
		version[0] == versionInvalid {
		return ref, ErrInvalid
	}
	// Version 00 has exact length 55. Future versions may append dash-separated
	// fields; we parse the version 00 prefix and ignore trailing fields.
	if version[0] == versionZero && len(s) != headerLen ||
		len(s) > headerLen && s[headerLen] != delim {
		return ref, ErrInvalid
	}
	var flags [1]byte
	if !decodeLowerHex(ref.TraceID[:], s[traceIDStart:traceIDEnd]) ||
		!decodeLowerHex(ref.SpanID[:], s[spanIDStart:spanIDEnd]) ||
		!decodeLowerHex(flags[:], s[flagsStart:flagsEnd]) {
		return ref, ErrInvalid
	}
	if !ref.IsValid() {
		return ref, ErrInvalid
	}
	ref.Sampled = flags[0]&flagSampled != 0
	return ref, nil
}

func decodeLowerHex(dst []byte, s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	_, err := hex.Decode(dst, []byte(s))
	return err == nil
}
