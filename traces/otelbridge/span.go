package otelbridge

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/embedded"

	"go.pact.im/x/traces"
)

type span struct {
	embedded.Span

	provider *Provider
	span     *traces.Span
	ctx      context.Context
}

func (s *span) End(...oteltrace.SpanEndOption) {
	s.span.End(s.ctx)
}

func (s *span) AddEvent(string, ...oteltrace.EventOption) {}

func (s *span) AddLink(oteltrace.Link) {}

func (s *span) IsRecording() bool {
	return s.span.IsRecording()
}

func (s *span) RecordError(err error, _ ...oteltrace.EventOption) {
	if err != nil {
		s.span.SetError(err)
	}
}

func (s *span) SpanContext() oteltrace.SpanContext {
	ref := s.span.Ref()
	var flags oteltrace.TraceFlags
	if ref.Sampled {
		flags = oteltrace.FlagsSampled
	}
	return oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
		TraceID:    oteltrace.TraceID(ref.TraceID),
		SpanID:     oteltrace.SpanID(ref.SpanID),
		TraceFlags: flags,
	})
}

func (s *span) SetStatus(code codes.Code, description string) {
	if code == codes.Error {
		s.span.SetError(errors.New(description))
	}
}

func (s *span) SetName(name string) {
	s.span.SetName(name)
}

func (s *span) SetAttributes(kv ...attribute.KeyValue) {
	if len(kv) == 0 {
		return
	}
	s.span.SetAttrs(convertAttrs(kv)...)
}

func (s *span) TracerProvider() oteltrace.TracerProvider {
	return s.provider
}
