// Package slogtraces provides [slog] trace correlation helpers for
// [traces.SpanRef].
package slogtraces

import (
	"context"
	"log/slog"

	"go.pact.im/x/traces"
)

const (
	attrTraceID    = "trace_id"
	attrSpanID     = "span_id"
	attrTraceFlags = "trace_flags"
	flagsUnsampled = "00"
	flagsSampled   = "01"
)

// Value returns a [slog.Value] group containing trace_id, span_id, and
// trace_flags when ref is valid, or an empty group otherwise.
func Value(ref traces.SpanRef) slog.Value {
	if !ref.IsValid() {
		return slog.GroupValue()
	}
	flags := flagsUnsampled
	if ref.Sampled {
		flags = flagsSampled
	}
	return slog.GroupValue(
		slog.String(attrTraceID, ref.TraceID.String()),
		slog.String(attrSpanID, ref.SpanID.String()),
		slog.String(attrTraceFlags, flags),
	)
}

// Attr returns a [slog.Attr] for ref under key. If key is empty, slog inlines
// trace_id, span_id, and trace_flags as top-level attributes.
func Attr(key string, ref traces.SpanRef) slog.Attr {
	return slog.Attr{
		Key:   key,
		Value: Value(ref),
	}
}

type handler struct {
	next slog.Handler
	key  string
}

// WrapHandler wraps h so that every log record emitted with a context carrying
// a valid [traces.SpanRef] (via [traces.NewContext]) includes [Attr] for that
// span reference under key.
//
// If key is non-empty, fields are nested under a group with that key (for
// example "trace"). If key is empty, trace_id, span_id, and trace_flags are
// added as top-level attributes.
func WrapHandler(h slog.Handler, key string) slog.Handler {
	return &handler{next: h, key: key}
}

func (h *handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	if ref := traces.FromContext(ctx); ref.IsValid() {
		r = r.Clone()
		r.AddAttrs(Attr(h.key, ref))
	}
	return h.next.Handle(ctx, r)
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &handler{next: h.next.WithAttrs(attrs), key: h.key}
}

func (h *handler) WithGroup(name string) slog.Handler {
	return &handler{next: h.next.WithGroup(name), key: h.key}
}
