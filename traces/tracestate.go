package traces

import (
	"errors"
	"iter"
	"strings"
)

const (
	maxTraceStateEntries = 32
	maxSimpleKeyLen      = 256
	maxTenantIDLen       = 241
	maxSystemIDLen       = 14
	maxTraceStateValLen  = 256
)

const (
	tsKeyStart uint8 = 1 << iota
	tsTenantStart
	tsKeyRest
	tsValChar
	tsValLast
)

var tsCharTable = func() [256]uint8 {
	var t [256]uint8
	for c := byte('a'); c <= 'z'; c++ {
		t[c] |= tsKeyStart | tsTenantStart | tsKeyRest
	}
	for c := byte('0'); c <= '9'; c++ {
		t[c] |= tsTenantStart | tsKeyRest
	}
	t['_'] |= tsKeyRest
	t['-'] |= tsKeyRest
	t['*'] |= tsKeyRest
	t['/'] |= tsKeyRest
	for c := byte(0x20); c <= 0x7e; c++ {
		if c == ',' || c == '=' {
			continue
		}
		t[c] |= tsValChar
		if c >= 0x21 {
			t[c] |= tsValLast
		}
	}
	return t
}()

// ErrInvalidTraceState is returned by [ParseTraceState] and [TraceState.With]
// when a W3C tracestate header or entry violates the W3C Trace Context
// specification.
var ErrInvalidTraceState = errors.New("traces: invalid tracestate")

// TraceState is an immutable, comparable W3C Trace Context tracestate value.
//
// The zero value represents an empty tracestate. Non-empty values are always in
// canonical W3C wire form (comma-separated validated key=value pairs without
// surrounding whitespace).
type TraceState struct {
	raw string
}

type tsMemberSpan struct {
	start int
	end   int
	eq    int
}

// ParseTraceState parses and validates a W3C tracestate header value.
//
// Empty list members and optional surrounding whitespace are stripped into
// canonical comma-separated form; empty or whitespace-only input returns an
// empty [TraceState] and a nil error. Invalid syntax, duplicate keys, or more
// than 32 entries return [ErrInvalidTraceState].
func ParseTraceState(s string) (TraceState, error) {
	if s == "" {
		return TraceState{}, nil
	}

	// Store pointer-free byte offsets rather than []string so the compiler does
	// not zero a 512-byte pointer array on entry, and so non-canonical inputs
	// can rebuild the exact-length canonical string without a second parse pass.
	var members [maxTraceStateEntries]tsMemberSpan
	count := 0
	canonLen := 0
	canonical := true

	pos := 0
	for {
		next := strings.IndexByte(s[pos:], ',')
		var memberEnd int
		if next >= 0 {
			memberEnd = pos + next
		} else {
			memberEnd = len(s)
		}

		start, end := trimOWSBounds(s, pos, memberEnd)
		if start == end {
			canonical = false
		} else {
			if start != pos || end != memberEnd {
				canonical = false
			}
			eq := strings.IndexByte(s[start:end], '=')
			if eq <= 0 {
				return TraceState{}, ErrInvalidTraceState
			}
			key := s[start : start+eq]
			val := s[start+eq+1 : end]
			if !isValidTraceStateKey(key) || !isValidTraceStateValue(val) {
				return TraceState{}, ErrInvalidTraceState
			}
			if count >= maxTraceStateEntries {
				return TraceState{}, ErrInvalidTraceState
			}
			for i := range count {
				m := members[i]
				if s[m.start:m.eq] == key {
					return TraceState{}, ErrInvalidTraceState
				}
			}
			members[count] = tsMemberSpan{start: start, end: end, eq: start + eq}
			if count > 0 {
				canonLen++
			}
			canonLen += end - start
			count++
		}

		if next < 0 {
			break
		}
		pos = memberEnd + 1
	}
	if count == 0 {
		return TraceState{}, nil
	}
	// Fast path: when s is already in canonical form (no surrounding OWS and no
	// empty members), reuse s directly to keep ParseTraceState zero-allocation.
	if canonical {
		return TraceState{raw: s}, nil
	}

	buf := make([]byte, 0, canonLen)
	for i := range count {
		if i > 0 {
			buf = append(buf, ',')
		}
		m := members[i]
		buf = append(buf, s[m.start:m.end]...)
	}
	return TraceState{raw: string(buf)}, nil
}

// String returns the canonical W3C tracestate header value, or "" if empty.
func (ts TraceState) String() string {
	return ts.raw
}

// IsEmpty reports whether ts contains no entries.
func (ts TraceState) IsEmpty() bool {
	return ts.raw == ""
}

// Get returns the value associated with key, if present.
func (ts TraceState) Get(key string) (string, bool) {
	if ts.raw == "" || key == "" {
		return "", false
	}
	start, end, _ := findTraceStateKey(ts.raw, key)
	if start < 0 {
		return "", false
	}
	return ts.raw[start+len(key)+1 : end], true
}

// With returns a new [TraceState] with key set to value at the front of the
// list, as required by W3C Trace Context. If key already exists, its previous
// entry is replaced. It returns [ErrInvalidTraceState] if key or value is
// invalid or if adding a new key would exceed the W3C 32-entry limit.
func (ts TraceState) With(key, value string) (TraceState, error) {
	if !isValidTraceStateKey(key) || !isValidTraceStateValue(value) {
		return TraceState{}, ErrInvalidTraceState
	}
	if ts.raw == "" {
		return TraceState{raw: key + "=" + value}, nil
	}

	foundStart, foundEnd, count := findTraceStateKey(ts.raw, key)
	if foundStart < 0 {
		if count >= maxTraceStateEntries {
			return TraceState{}, ErrInvalidTraceState
		}
		return TraceState{raw: key + "=" + value + "," + ts.raw}, nil
	}

	if foundStart == 0 {
		if ts.raw[len(key)+1:foundEnd] == value {
			return ts, nil
		}
		return TraceState{raw: key + "=" + value + ts.raw[foundEnd:]}, nil
	}
	return TraceState{raw: key + "=" + value + "," + ts.raw[:foundStart-1] + ts.raw[foundEnd:]}, nil
}

// Delete returns a new [TraceState] with key removed. If key is not present,
// ts is returned unchanged.
func (ts TraceState) Delete(key string) TraceState {
	if ts.raw == "" || key == "" {
		return ts
	}
	start, end, _ := findTraceStateKey(ts.raw, key)
	if start < 0 {
		return ts
	}
	if start == 0 {
		if end == len(ts.raw) {
			return TraceState{}
		}
		return TraceState{raw: ts.raw[end+1:]}
	}
	if end == len(ts.raw) {
		return TraceState{raw: ts.raw[:start-1]}
	}
	return TraceState{raw: ts.raw[:start-1] + ts.raw[end:]}
}

// All returns an iterator over the key-value entries in order.
func (ts TraceState) All() iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		if ts.raw == "" {
			return
		}
		rest := ts.raw
		for {
			member, after, more := strings.Cut(rest, ",")
			rest = after
			key, val, _ := strings.Cut(member, "=")
			if !yield(key, val) || !more {
				return
			}
		}
	}
}

// findTraceStateKey scans canonical tracestate raw for key, returning the byte
// range [start, end) of its "key=value" member (or start = -1 if absent). When
// absent, count is the total number of entries in raw; when present, scanning
// stops immediately because callers only check count when inserting a new key.
func findTraceStateKey(raw, key string) (start, end, count int) {
	pos := 0
	for {
		next := strings.IndexByte(raw[pos:], ',')
		var memberEnd int
		if next >= 0 {
			memberEnd = pos + next
		} else {
			memberEnd = len(raw)
		}
		member := raw[pos:memberEnd]
		if len(member) > len(key) && member[len(key)] == '=' && member[:len(key)] == key {
			return pos, memberEnd, 0
		}
		count++
		if next < 0 {
			return -1, 0, count
		}
		pos = memberEnd + 1
	}
}

func trimOWSBounds(s string, start, end int) (int, int) {
	for start < end && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t') {
		end--
	}
	return start, end
}

func isValidTraceStateKey(key string) bool {
	if len(key) == 0 || len(key) > maxSimpleKeyLen {
		return false
	}
	// Single pass: validate characters until either the end (simple key) or
	// the first '@' (multi-tenant key). '@' has tsKeyRest == 0 in tsCharTable.
	for i := 1; i < len(key); i++ {
		if tsCharTable[key[i]]&tsKeyRest != 0 {
			continue
		}
		if key[i] != '@' {
			return false
		}
		tenant, system := key[:i], key[i+1:]
		return len(tenant) <= maxTenantIDLen &&
			len(system) > 0 && len(system) <= maxSystemIDLen &&
			tsCharTable[tenant[0]]&tsTenantStart != 0 &&
			tsCharTable[system[0]]&tsKeyStart != 0 &&
			isValidKeyRest(system[1:])
	}
	return tsCharTable[key[0]]&tsKeyStart != 0
}

func isValidKeyRest(s string) bool {
	for i := range len(s) {
		if tsCharTable[s[i]]&tsKeyRest == 0 {
			return false
		}
	}
	return true
}

func isValidTraceStateValue(val string) bool {
	if len(val) == 0 || len(val) > maxTraceStateValLen {
		return false
	}
	if tsCharTable[val[len(val)-1]]&tsValLast == 0 {
		return false
	}
	for i := range len(val) - 1 {
		if tsCharTable[val[i]]&tsValChar == 0 {
			return false
		}
	}
	return true
}
