package otelbridge

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"

	"go.pact.im/x/traces"
)

func parentFromContext(ctx context.Context) traces.SpanRef {
	if ref := traces.FromContext(ctx); ref.IsValid() {
		return ref
	}
	if sc := oteltrace.SpanContextFromContext(ctx); sc.IsValid() {
		return traces.SpanRef{
			TraceID: traces.TraceID(sc.TraceID()),
			SpanID:  traces.SpanID(sc.SpanID()),
			Sampled: sc.IsSampled(),
		}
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

func convertAttrs(kvs []attribute.KeyValue) []traces.Attr {
	if len(kvs) == 0 {
		return nil
	}
	attrs := make([]traces.Attr, len(kvs))
	for i, kv := range kvs {
		attrs[i] = convertAttr(kv)
	}
	return attrs
}

func convertAttr(kv attribute.KeyValue) traces.Attr {
	key := string(kv.Key)
	switch kv.Value.Type() {
	case attribute.BOOL:
		return traces.Bool(key, kv.Value.AsBool())
	case attribute.INT64:
		return traces.Int64(key, kv.Value.AsInt64())
	case attribute.FLOAT64:
		return traces.Float64(key, kv.Value.AsFloat64())
	case attribute.STRING:
		return traces.String(key, kv.Value.AsString())
	case attribute.BOOLSLICE:
		vs := kv.Value.AsBoolSlice()
		return traces.Array(key, func(elem traces.ValueEncoder) {
			for _, v := range vs {
				elem.Bool(v)
			}
		})
	case attribute.INT64SLICE:
		vs := kv.Value.AsInt64Slice()
		return traces.Array(key, func(elem traces.ValueEncoder) {
			for _, v := range vs {
				elem.Int64(v)
			}
		})
	case attribute.FLOAT64SLICE:
		vs := kv.Value.AsFloat64Slice()
		return traces.Array(key, func(elem traces.ValueEncoder) {
			for _, v := range vs {
				elem.Float64(v)
			}
		})
	case attribute.STRINGSLICE:
		return traces.Strings(key, kv.Value.AsStringSlice()...)
	default:
		return traces.String(key, kv.Value.String())
	}
}
