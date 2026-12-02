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
		ss, ok := byScope[rec.Scope]
		if !ok {
			ss = &tracepb.ScopeSpans{
				Scope: &commonpb.InstrumentationScope{
					Name: rec.Scope,
				},
				SchemaUrl: e.SchemaURL,
			}
			byScope[rec.Scope] = ss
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
		a.Encode(otlpEncoder{
			set: func(v *commonpb.AnyValue) {
				kv.Value = v
			},
		})
		if kv.Value == nil {
			kv.Value = &commonpb.AnyValue{}
		}
		kvs[i] = kv
	}
	return kvs
}

type otlpEncoder struct {
	set func(*commonpb.AnyValue)
}

func (e otlpEncoder) String(v string) {
	e.set(&commonpb.AnyValue{
		Value: &commonpb.AnyValue_StringValue{StringValue: v},
	})
}

func (e otlpEncoder) Bool(v bool) {
	e.set(&commonpb.AnyValue{
		Value: &commonpb.AnyValue_BoolValue{BoolValue: v},
	})
}

func (e otlpEncoder) Int64(v int64) {
	e.set(&commonpb.AnyValue{
		Value: &commonpb.AnyValue_IntValue{IntValue: v},
	})
}

func (e otlpEncoder) Float64(v float64) {
	e.set(&commonpb.AnyValue{
		Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v},
	})
}

func (e otlpEncoder) Bytes(v []byte) {
	e.set(&commonpb.AnyValue{
		Value: &commonpb.AnyValue_BytesValue{BytesValue: v},
	})
}

func (e otlpEncoder) Array(f func(traces.Encoder)) {
	var vals []*commonpb.AnyValue
	f(otlpEncoder{
		set: func(v *commonpb.AnyValue) {
			vals = append(vals, v)
		},
	})
	e.set(&commonpb.AnyValue{
		Value: &commonpb.AnyValue_ArrayValue{
			ArrayValue: &commonpb.ArrayValue{Values: vals},
		},
	})
}

func (e otlpEncoder) Map(f func(func(string) traces.Encoder)) {
	var kvs []*commonpb.KeyValue
	f(func(key string) traces.Encoder {
		kv := &commonpb.KeyValue{Key: key}
		kvs = append(kvs, kv)
		return otlpEncoder{
			set: func(v *commonpb.AnyValue) {
				kv.Value = v
			},
		}
	})
	e.set(&commonpb.AnyValue{
		Value: &commonpb.AnyValue_KvlistValue{
			KvlistValue: &commonpb.KeyValueList{Values: kvs},
		},
	})
}
