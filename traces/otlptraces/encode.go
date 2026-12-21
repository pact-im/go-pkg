package otlptraces

import (
	"slices"
	"time"

	"go.pact.im/x/traces"
)

const (
	// W3C trace-flags sampled bit (bit 0 of Span.flags).
	flagSampled uint32 = 0x01

	// Linear scan threshold before allocating a map for distinct scopes in a
	// batch; typical batches contain 1-4 instrumentation scopes.
	scopeLinearLimit = 8
)

func (e *Exporter) encode(batch []traces.Record) []byte {
	resAttrs := dedupAttrs(e.Resource)

	est := len(resAttrs)*40 + 64
	for i := range batch {
		est += 96 + len(batch[i].Name) + len(batch[i].Attrs)*36
	}
	b := make([]byte, 0, est)
	var enc *wireEncoder

	b, rsPos := beginExportTraceServiceRequestResourceSpans(b)
	if len(resAttrs) > 0 {
		var rPos int
		b, rPos = beginResourceSpansResource(b)
		b, enc = appendAttrs(b, enc, resAttrs, false)
		b = endMessage(b, rPos)
	}

	b = appendScopeSpans(b, enc, batch)
	b = appendResourceSpansSchemaURL(b, e.SchemaURL)
	return endMessage(b, rsPos)
}

func appendScopeSpans(b []byte, enc *wireEncoder, batch []traces.Record) []byte {
	// Fast path: all spans share a single instrumentation scope.
	firstScope := batch[0].Scope
	firstDiff := -1
	for i := 1; i < len(batch); i++ {
		if batch[i].Scope != firstScope {
			firstDiff = i
			break
		}
	}
	if firstDiff < 0 {
		var ssPos int
		b, ssPos = beginScopeSpans(b, firstScope)
		for i := range batch {
			b, enc = appendSpan(b, enc, &batch[i])
		}
		return endScopeSpans(b, ssPos, firstScope.SchemaURL)
	}

	// Common multi-scope path: up to scopeLinearLimit distinct scopes using
	// stack storage with zero allocations. Elements 0..firstDiff-1 are proven
	// equal to firstScope and element firstDiff is the second distinct scope.
	var scopeBuf [scopeLinearLimit]traces.Scope
	scopeBuf[0] = firstScope
	scopeBuf[1] = batch[firstDiff].Scope
	scopes := scopeBuf[:2]
	var byScope map[traces.Scope][]int
	var scopeOrder []traces.Scope

	for i := firstDiff + 1; i < len(batch); i++ {
		sc := batch[i].Scope
		if byScope != nil {
			if _, ok := byScope[sc]; !ok {
				scopeOrder = append(scopeOrder, sc)
			}
			byScope[sc] = append(byScope[sc], i)
			continue
		}
		if slices.Contains(scopes, sc) {
			continue
		}
		if len(scopes) < scopeLinearLimit {
			scopes = append(scopes, sc)
			continue
		}
		// Exceeded linear threshold: switch to O(N) map-grouped indices.
		byScope = make(map[traces.Scope][]int, scopeLinearLimit+1)
		scopeOrder = append(make([]traces.Scope, 0, scopeLinearLimit+1), scopes...)
		scopeOrder = append(scopeOrder, sc)
		for j := range i {
			s := batch[j].Scope
			byScope[s] = append(byScope[s], j)
		}
		byScope[sc] = append(byScope[sc], i)
	}

	if byScope != nil {
		for _, sc := range scopeOrder {
			var ssPos int
			b, ssPos = beginScopeSpans(b, sc)
			for _, idx := range byScope[sc] {
				b, enc = appendSpan(b, enc, &batch[idx])
			}
			b = endScopeSpans(b, ssPos, sc.SchemaURL)
		}
		return b
	}

	for _, sc := range scopes {
		var ssPos int
		b, ssPos = beginScopeSpans(b, sc)
		for i := range batch {
			if batch[i].Scope == sc {
				b, enc = appendSpan(b, enc, &batch[i])
			}
		}
		b = endScopeSpans(b, ssPos, sc.SchemaURL)
	}
	return b
}

func beginScopeSpans(b []byte, sc traces.Scope) ([]byte, int) {
	b, ssPos := beginResourceSpansScopeSpans(b)
	return appendScopeHeader(b, sc), ssPos
}

func endScopeSpans(b []byte, ssPos int, schemaURL string) []byte {
	b = appendScopeSpansSchemaURL(b, schemaURL)
	return endMessage(b, ssPos)
}

func appendScopeHeader(b []byte, sc traces.Scope) []byte {
	if sc.Name == "" && sc.Version == "" {
		return b
	}
	b, pos := beginScopeSpansScope(b)
	b = appendInstrumentationScopeName(b, sc.Name)
	b = appendInstrumentationScopeVersion(b, sc.Version)
	return endMessage(b, pos)
}

func appendSpan(b []byte, enc *wireEncoder, rec *traces.Record) ([]byte, *wireEncoder) {
	b, spPos := beginScopeSpansSpans(b)

	b = appendSpanTraceID(b, rec.Ref.TraceID[:])
	b = appendSpanSpanID(b, rec.Ref.SpanID[:])
	b = appendSpanTraceState(b, rec.Ref.TraceState.String())

	var flags uint32
	if rec.Ref.Sampled {
		flags |= flagSampled
	}
	var parentID []byte
	if rec.Parent.IsValid() {
		parentID = rec.Parent.SpanID[:]
		flags |= spanFlagsContextHasIsRemoteMask
		if rec.Parent.Remote {
			flags |= spanFlagsContextIsRemoteMask
		}
	}
	b = appendSpanParentSpanID(b, parentID)

	b = appendSpanName(b, rec.Name)
	b = appendSpanKind(b, int32(rec.Kind))
	b = appendSpanStartTimeUnixNano(b, timeUnixNano(rec.Start))
	b = appendSpanEndTimeUnixNano(b, timeUnixNano(rec.End))

	b, enc = appendAttrs(b, enc, rec.Attrs, true)

	if rec.Err != nil {
		var stPos int
		b, stPos = beginSpanStatus(b)
		b = appendStatusMessage(b, rec.Err.Error())
		b = appendStatusCode(b, statusCodeError)
		b = endMessage(b, stPos)
	}

	b = appendSpanFlags(b, flags)
	return endMessage(b, spPos), enc
}

func timeUnixNano(t time.Time) uint64 {
	if !t.IsZero() {
		if ns := t.UnixNano(); ns > 0 {
			return uint64(ns)
		}
	}
	return 0
}

func appendAttrs(
	b []byte,
	enc *wireEncoder,
	attrs []traces.Attr,
	span bool,
) ([]byte, *wireEncoder) {
	for i := range attrs {
		attr := &attrs[i]
		kind := attr.Kind()
		if kind == traces.AttrKindEmpty {
			continue
		}
		before := len(b)
		var kvPos, valPos int
		if span {
			b, kvPos = beginSpanAttributes(b)
		} else {
			b, kvPos = beginResourceAttributes(b)
		}
		b = appendKeyValueKey(b, attr.Key)
		b, valPos = beginKeyValueValue(b)
		switch kind {
		case traces.AttrKindString:
			b = appendAnyValueStringValue(b, attr.AsString())
		case traces.AttrKindBool:
			b = appendAnyValueBoolValue(b, attr.AsBool())
		case traces.AttrKindInt64:
			b = appendAnyValueIntValue(b, attr.AsInt64())
		case traces.AttrKindFloat64:
			b = appendAnyValueDoubleValue(b, attr.AsFloat64())
		case traces.AttrKindBytes:
			b = appendAnyValueBytesValue(b, attr.AsBytes())
		default:
			if enc == nil {
				enc = &wireEncoder{}
				enc.stack = enc.inlineFrames[:0]
			}
			valStart := len(b)
			enc.buf = b
			enc.stack = enc.stack[:0]
			attr.Encode(enc)
			if len(enc.buf) == valStart {
				// No-op Marshaler (such as MarshalerFunc(nil)): omit the KeyValue entry.
				b = b[:before]
				continue
			}
			b = enc.buf
		}
		b = endMessage(b, valPos)
		b = endMessage(b, kvPos)
	}
	return b, enc
}

func dedupAttrs(attrs []traces.Attr) []traces.Attr {
	if len(attrs) <= 1 || !hasDuplicateKey(attrs) {
		return attrs
	}
	out := make([]traces.Attr, 0, len(attrs))
	for _, a := range attrs {
		if i := slices.IndexFunc(out, func(existing traces.Attr) bool {
			return existing.Key == a.Key
		}); i >= 0 {
			out[i] = a
		} else {
			out = append(out, a)
		}
	}
	return out
}

func hasDuplicateKey(attrs []traces.Attr) bool {
	for i := range attrs {
		for j := i + 1; j < len(attrs); j++ {
			if attrs[i].Key == attrs[j].Key {
				return true
			}
		}
	}
	return false
}

type frameKind uint8

const (
	frameNone frameKind = iota
	frameArray
	frameMap
	frameSkip
)

type wireFrame struct {
	kind       frameKind
	outerKind  frameKind
	hasKey     bool
	pos        int
	outerPos   int
	valPos     int
	pendingKey string
}

// wireEncoder streams OTLP AnyValue tokens directly into buf with zero
// allocations per attribute up to 4 levels of array/map nesting.
type wireEncoder struct {
	buf          []byte
	stack        []wireFrame
	inlineFrames [4]wireFrame
}

func (e *wireEncoder) beginValue() (outerPos, valPos int, mode frameKind, ok bool) {
	n := len(e.stack)
	if n == 0 {
		return 0, 0, frameNone, true
	}
	top := &e.stack[n-1]
	switch top.kind {
	case frameArray:
		e.buf, outerPos = beginArrayValueValues(e.buf)
		return outerPos, 0, frameArray, true
	case frameMap:
		if !top.hasKey {
			return 0, 0, frameSkip, false
		}
		top.hasKey = false
		e.buf, outerPos = beginKeyValueListValues(e.buf)
		e.buf = appendKeyValueKey(e.buf, top.pendingKey)
		e.buf, valPos = beginKeyValueValue(e.buf)
		return outerPos, valPos, frameMap, true
	default:
		return 0, 0, frameSkip, false
	}
}

func (e *wireEncoder) endValue(outerPos, valPos int, mode frameKind) {
	switch mode {
	case frameArray:
		e.buf = endMessage(e.buf, outerPos)
	case frameMap:
		e.buf = endMessage(endMessage(e.buf, valPos), outerPos)
	}
}

func (e *wireEncoder) String(v string) {
	outerPos, valPos, mode, ok := e.beginValue()
	if !ok {
		return
	}
	e.buf = appendAnyValueStringValue(e.buf, v)
	e.endValue(outerPos, valPos, mode)
}

func (e *wireEncoder) Bool(v bool) {
	outerPos, valPos, mode, ok := e.beginValue()
	if !ok {
		return
	}
	e.buf = appendAnyValueBoolValue(e.buf, v)
	e.endValue(outerPos, valPos, mode)
}

func (e *wireEncoder) Int64(v int64) {
	outerPos, valPos, mode, ok := e.beginValue()
	if !ok {
		return
	}
	e.buf = appendAnyValueIntValue(e.buf, v)
	e.endValue(outerPos, valPos, mode)
}

func (e *wireEncoder) Float64(v float64) {
	outerPos, valPos, mode, ok := e.beginValue()
	if !ok {
		return
	}
	e.buf = appendAnyValueDoubleValue(e.buf, v)
	e.endValue(outerPos, valPos, mode)
}

func (e *wireEncoder) Bytes(v []byte) {
	outerPos, valPos, mode, ok := e.beginValue()
	if !ok {
		return
	}
	e.buf = appendAnyValueBytesValue(e.buf, v)
	e.endValue(outerPos, valPos, mode)
}

func (e *wireEncoder) BeginArray() {
	outerPos, valPos, mode, ok := e.beginValue()
	if !ok {
		e.stack = append(e.stack, wireFrame{kind: frameSkip})
		return
	}
	var pos int
	e.buf, pos = beginAnyValueArrayValue(e.buf)
	e.stack = append(e.stack, wireFrame{
		kind:      frameArray,
		outerKind: mode,
		pos:       pos,
		outerPos:  outerPos,
		valPos:    valPos,
	})
}

func (e *wireEncoder) endContainer() {
	n := len(e.stack) - 1
	f := e.stack[n]
	e.stack = e.stack[:n]
	if f.kind == frameSkip {
		return
	}
	e.buf = endMessage(e.buf, f.pos)
	e.endValue(f.outerPos, f.valPos, f.outerKind)
}

func (e *wireEncoder) EndArray() {
	e.endContainer()
}

func (e *wireEncoder) BeginMap() {
	outerPos, valPos, mode, ok := e.beginValue()
	if !ok {
		e.stack = append(e.stack, wireFrame{kind: frameSkip})
		return
	}
	var pos int
	e.buf, pos = beginAnyValueKvlistValue(e.buf)
	e.stack = append(e.stack, wireFrame{
		kind:      frameMap,
		outerKind: mode,
		pos:       pos,
		outerPos:  outerPos,
		valPos:    valPos,
	})
}

func (e *wireEncoder) Key(k string) {
	n := len(e.stack)
	if n == 0 || e.stack[n-1].kind != frameMap {
		return
	}
	e.stack[n-1].pendingKey = k
	e.stack[n-1].hasKey = true
}

func (e *wireEncoder) EndMap() {
	e.endContainer()
}
