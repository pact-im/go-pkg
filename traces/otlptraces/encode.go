package otlptraces

import (
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"go.pact.im/x/traces"
)

const (
	flagSampled     uint32 = 0x01
	flagHasIsRemote uint32 = uint32(tracepb.SpanFlags_SPAN_FLAGS_CONTEXT_HAS_IS_REMOTE_MASK)
	flagIsRemote    uint32 = uint32(tracepb.SpanFlags_SPAN_FLAGS_CONTEXT_IS_REMOTE_MASK)
)

func (e *Exporter) encode(batch []traces.Record) *tracepb.TracesData {
	byScope := make(map[string]*tracepb.ScopeSpans)
	rs := &tracepb.ResourceSpans{
		Resource: &resourcepb.Resource{
			Attributes: encodeAttrs(e.Resource),
		},
		SchemaUrl: e.SchemaURL,
	}
	for i := range batch {
		rec := &batch[i]
		ss, ok := byScope[rec.Scope.Name]
		if !ok {
			ss = &tracepb.ScopeSpans{
				Scope: &commonpb.InstrumentationScope{
					Name: rec.Scope.Name,
				},
				SchemaUrl: e.SchemaURL,
			}
			byScope[rec.Scope.Name] = ss
			rs.ScopeSpans = append(rs.ScopeSpans, ss)
		}
		ss.Spans = append(ss.Spans, encodeSpan(rec))
	}
	return &tracepb.TracesData{
		ResourceSpans: []*tracepb.ResourceSpans{rs},
	}
}

func encodeSpan(rec *traces.Record) *tracepb.Span {
	var flags uint32
	if rec.Ref.Sampled {
		flags |= flagSampled
	}
	s := &tracepb.Span{
		TraceId:           rec.Ref.TraceID[:],
		SpanId:            rec.Ref.SpanID[:],
		Flags:             flags,
		Name:              rec.Name,
		Kind:              tracepb.Span_SpanKind(rec.Kind),
		StartTimeUnixNano: uint64(rec.Start.UnixNano()),
		EndTimeUnixNano:   uint64(rec.End.UnixNano()),
		Attributes:        encodeAttrs(rec.Attrs),
	}
	if rec.Err != nil {
		s.Status = &tracepb.Status{
			Code:    tracepb.Status_STATUS_CODE_ERROR,
			Message: rec.Err.Error(),
		}
	}
	if rec.Parent.IsValid() {
		s.ParentSpanId = rec.Parent.SpanID[:]
		s.Flags |= flagHasIsRemote
		if rec.Kind == traces.SpanKindServer || rec.Kind == traces.SpanKindConsumer {
			s.Flags |= flagIsRemote
		}
	}
	return s
}

func encodeAttrs(attrs []traces.Attr) []*commonpb.KeyValue {
	if len(attrs) == 0 {
		return nil
	}
	kvs := make([]*commonpb.KeyValue, len(attrs))
	for i, a := range attrs {
		kv := &commonpb.KeyValue{Key: a.Key}
		var enc otlpEncoder
		a.Encode(&enc)
		if enc.val == nil {
			enc.val = &commonpb.AnyValue{}
		}
		kv.Value = enc.val
		kvs[i] = kv
	}
	return kvs
}

type otlpFrame struct {
	isMap bool
	arr   []*commonpb.AnyValue
	kvs   []*commonpb.KeyValue
	key   string
	hasK  bool
}

type otlpEncoder struct {
	val   *commonpb.AnyValue
	stack []otlpFrame
}

func (e *otlpEncoder) emit(v *commonpb.AnyValue) {
	if len(e.stack) == 0 {
		e.val = v
		return
	}
	top := &e.stack[len(e.stack)-1]
	if top.isMap {
		if top.hasK {
			top.kvs = append(top.kvs, &commonpb.KeyValue{Key: top.key, Value: v})
			top.hasK = false
		}
		return
	}
	top.arr = append(top.arr, v)
}

func (e *otlpEncoder) String(v string) {
	e.emit(&commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}})
}

func (e *otlpEncoder) Bool(v bool) {
	e.emit(&commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: v}})
}

func (e *otlpEncoder) Int64(v int64) {
	e.emit(&commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v}})
}

func (e *otlpEncoder) Float64(v float64) {
	e.emit(&commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v}})
}

func (e *otlpEncoder) Bytes(v []byte) {
	e.emit(&commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: v}})
}

func (e *otlpEncoder) BeginArray() { e.stack = append(e.stack, otlpFrame{}) }

func (e *otlpEncoder) EndArray() {
	n := len(e.stack) - 1
	arr := e.stack[n].arr
	e.stack = e.stack[:n]
	e.emit(&commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: arr}}})
}

func (e *otlpEncoder) BeginMap() { e.stack = append(e.stack, otlpFrame{isMap: true}) }

func (e *otlpEncoder) Key(k string) {
	top := &e.stack[len(e.stack)-1]
	top.key = k
	top.hasK = true
}

func (e *otlpEncoder) EndMap() {
	n := len(e.stack) - 1
	kvs := e.stack[n].kvs
	e.stack = e.stack[:n]
	e.emit(&commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: kvs}}})
}
