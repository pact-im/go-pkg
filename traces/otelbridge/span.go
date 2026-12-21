package otelbridge

import (
	"context"
	"errors"
	"sync"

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

	mu     sync.Mutex
	hasErr bool
}

func (s *span) End(...oteltrace.SpanEndOption) {
	s.span.End(s.ctx)
}

func (s *span) AddEvent(string, ...oteltrace.EventOption) {}

func (s *span) AddLink(oteltrace.Link) {}

func (s *span) IsRecording() bool {
	return true
}

func (s *span) RecordError(err error, _ ...oteltrace.EventOption) {
	if err == nil {
		return
	}
	s.mu.Lock()
	s.hasErr = true
	s.span.SetError(err)
	s.mu.Unlock()
}

func (s *span) SpanContext() oteltrace.SpanContext {
	return spanContextFromRef(s.span.Ref())
}

func spanContextFromRef(ref traces.SpanRef) oteltrace.SpanContext {
	if !ref.IsValid() {
		return oteltrace.SpanContext{}
	}
	var flags oteltrace.TraceFlags
	if ref.Sampled {
		flags = oteltrace.FlagsSampled
	}
	var ts oteltrace.TraceState
	if !ref.TraceState.IsEmpty() {
		ts, _ = oteltrace.ParseTraceState(ref.TraceState.String())
	}
	return oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
		TraceID:    oteltrace.TraceID(ref.TraceID),
		SpanID:     oteltrace.SpanID(ref.SpanID),
		TraceFlags: flags,
		TraceState: ts,
		Remote:     ref.Remote,
	})
}

var errEmpty = errors.New("")

func (s *span) SetStatus(code codes.Code, description string) {
	if code != codes.Error {
		return
	}
	s.mu.Lock()
	if description == "" && s.hasErr {
		s.mu.Unlock()
		return
	}
	s.hasErr = true
	if description == "" {
		s.span.SetError(errEmpty)
	} else {
		s.span.SetError(errors.New(description))
	}
	s.mu.Unlock()
}

func (s *span) SetName(name string) {
	s.span.SetName(name)
}

func (s *span) SetAttributes(kv ...attribute.KeyValue) {
	if len(kv) == 0 {
		return
	}
	var attrBuf [8]traces.Attr
	if attrs := appendConvertedAttrs(attrBuf[:0], kv); len(attrs) > 0 {
		s.span.SetAttrs(attrs...)
	}
}

func (s *span) TracerProvider() oteltrace.TracerProvider {
	return s.provider
}

type nonRecordingSpan struct {
	embedded.Span

	provider *Provider
	ref      traces.SpanRef
}

func (s *nonRecordingSpan) End(...oteltrace.SpanEndOption)              {}
func (s *nonRecordingSpan) AddEvent(string, ...oteltrace.EventOption)   {}
func (s *nonRecordingSpan) AddLink(oteltrace.Link)                      {}
func (s *nonRecordingSpan) IsRecording() bool                           { return false }
func (s *nonRecordingSpan) RecordError(error, ...oteltrace.EventOption) {}
func (s *nonRecordingSpan) SpanContext() oteltrace.SpanContext          { return spanContextFromRef(s.ref) }
func (s *nonRecordingSpan) SetStatus(codes.Code, string)                {}
func (s *nonRecordingSpan) SetName(string)                              {}
func (s *nonRecordingSpan) SetAttributes(...attribute.KeyValue)         {}
func (s *nonRecordingSpan) TracerProvider() oteltrace.TracerProvider    { return s.provider }
