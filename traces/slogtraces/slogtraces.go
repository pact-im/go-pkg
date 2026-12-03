// Package slogtraces provides [slog] trace correlation helpers for
// [traces.SpanRef].
package slogtraces

import (
	"context"
	"log/slog"

	"go.pact.im/x/logs"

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

// Hooks returns [logs.Hooks] for [logs.Wrap] that attach [Attr] under key to
// every log record emitted with a context carrying a valid [traces.SpanRef]
// (via [traces.NewContext]).
//
// If key is non-empty, fields are nested under a group with that key (for
// example "trace"). If key is empty, trace_id, span_id, and trace_flags are
// added as top-level attributes.
func Hooks(key string) logs.Hooks {
	return logs.Hooks{
		Handle: func(ctx context.Context, r slog.Record, next slog.Handler) error {
			if ref := traces.FromContext(ctx); ref.IsValid() {
				r = r.Clone()
				r.AddAttrs(Attr(key, ref))
			}
			return next.Handle(ctx, r)
		},
	}
}
