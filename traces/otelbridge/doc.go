// Package otelbridge provides an OpenTelemetry
// [go.opentelemetry.io/otel/trace.TracerProvider] backed by [traces.Tracer].
//
// Pass [NewProvider](tr) to libraries instrumented with
// go.opentelemetry.io/otel/trace so their spans flow through tr without
// global state. Spans update both [traces.FromContext] and
// [go.opentelemetry.io/otel/trace.SpanFromContext] (with [traces.FromContext]
// taking precedence when resolving parents).
package otelbridge
