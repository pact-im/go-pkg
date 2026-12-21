package otelbridge

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"

	"go.pact.im/x/traces"
)

func otelParentFromContext(ctx context.Context) traces.SpanRef {
	if sc := oteltrace.SpanContextFromContext(ctx); sc.IsValid() {
		ref := traces.SpanRef{
			TraceID: traces.TraceID(sc.TraceID()),
			SpanID:  traces.SpanID(sc.SpanID()),
			Sampled: sc.IsSampled(),
			Remote:  sc.IsRemote(),
		}
		if raw := sc.TraceState().String(); raw != "" {
			if ts, err := traces.ParseTraceState(raw); err == nil {
				ref.TraceState = ts
			}
		}
		return ref
	}
	return traces.SpanRef{}
}

func convertSpanKind(k oteltrace.SpanKind) traces.SpanKind {
	switch k {
	case oteltrace.SpanKindInternal:
		return traces.SpanKindInternal
	case oteltrace.SpanKindServer:
		return traces.SpanKindServer
	case oteltrace.SpanKindClient:
		return traces.SpanKindClient
	case oteltrace.SpanKindProducer:
		return traces.SpanKindProducer
	case oteltrace.SpanKindConsumer:
		return traces.SpanKindConsumer
	default:
		return traces.SpanKindUnspecified
	}
}

func appendConvertedAttrs(dst []traces.Attr, kvs []attribute.KeyValue) []traces.Attr {
	for _, kv := range kvs {
		if !kv.Valid() {
			continue
		}
		dst = append(dst, convertAttr(kv))
	}
	return dst
}

func convertAttr(kv attribute.KeyValue) traces.Attr {
	key := string(kv.Key)
	switch kv.Value.Type() {
	case attribute.EMPTY:
		return traces.Attr{Key: key}
	case attribute.BOOL:
		return traces.Bool(key, kv.Value.AsBool())
	case attribute.INT64:
		return traces.Int64(key, kv.Value.AsInt64())
	case attribute.FLOAT64:
		return traces.Float64(key, kv.Value.AsFloat64())
	case attribute.STRING:
		return traces.String(key, kv.Value.AsString())
	case attribute.BYTESLICE:
		return traces.Bytes(key, kv.Value.AsByteSlice())
	case attribute.STRINGSLICE:
		return traces.Strings(key, kv.Value.AsStringSlice()...)
	default:
		return traces.Marshal(key, otelValueMarshaler(kv.Value))
	}
}

type otelValueMarshaler attribute.Value

func (v otelValueMarshaler) MarshalTrace(e traces.ValueEncoder) {
	encodeValue(e, attribute.Value(v))
}

func encodeSliceElements(elem traces.ValueEncoder, v attribute.Value) {
	switch v.Type() {
	case attribute.BOOLSLICE:
		for _, x := range v.AsBoolSlice() {
			elem.Bool(x)
		}
	case attribute.INT64SLICE:
		for _, x := range v.AsInt64Slice() {
			elem.Int64(x)
		}
	case attribute.FLOAT64SLICE:
		for _, x := range v.AsFloat64Slice() {
			elem.Float64(x)
		}
	case attribute.STRINGSLICE:
		for _, x := range v.AsStringSlice() {
			elem.String(x)
		}
	case attribute.SLICE:
		for _, x := range v.AsSlice() {
			encodeValue(elem, x)
		}
	}
}

func encodeValue(e traces.ValueEncoder, v attribute.Value) {
	switch v.Type() {
	case attribute.EMPTY:
		return
	case attribute.BOOL:
		e.Bool(v.AsBool())
	case attribute.INT64:
		e.Int64(v.AsInt64())
	case attribute.FLOAT64:
		e.Float64(v.AsFloat64())
	case attribute.STRING:
		e.String(v.AsString())
	case attribute.BYTESLICE:
		e.Bytes(v.AsByteSlice())
	case attribute.BOOLSLICE, attribute.INT64SLICE, attribute.FLOAT64SLICE,
		attribute.STRINGSLICE, attribute.SLICE:
		e.Array(func(elem traces.ValueEncoder) {
			encodeSliceElements(elem, v)
		})
	case attribute.MAP:
		e.Map(func(m traces.MapEncoder) {
			for _, kv := range v.AsMap() {
				m.Attr(convertAttr(kv))
			}
		})
	}
}
