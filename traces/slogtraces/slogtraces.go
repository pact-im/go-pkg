// Package slogtraces correlates [log/slog] records with [traces.SpanRef].
//
// Wrap a [slog.Handler] with [NewHandler] to attach trace fields from
// context automatically at the root level, or use [Attr] and [Value] manually.
package slogtraces

import (
	"context"
	"encoding/hex"
	"log/slog"
	"slices"
	"unsafe"

	"go.pact.im/x/traces"
)

const (
	attrTraceID    = "trace_id"
	attrSpanID     = "span_id"
	attrTraceFlags = "trace_flags"
	flagsUnsampled = "00"
	flagsSampled   = "01"
)

func encodeIDs(dst *[48]byte, ref traces.SpanRef) string {
	hex.Encode(dst[:32], ref.TraceID[:])
	hex.Encode(dst[32:], ref.SpanID[:])
	if ref.Sampled {
		return flagsSampled
	}
	return flagsUnsampled
}

func formatIDs(ref traces.SpanRef) (traceID, spanID, flags string) {
	// Encode both IDs into a single 48-byte string so both fields share one
	// allocation with identical lifetime on the log record.
	var buf [48]byte
	flags = encodeIDs(&buf, ref)
	s := string(buf[:])
	return s[:32], s[32:], flags
}

type groupedTrace struct {
	attrs [3]slog.Attr
	hex   [48]byte
}

// Value returns a [slog.Value] group containing trace_id, span_id, and
// trace_flags ("01" when sampled, "00" when unsampled) if ref is valid, or an
// empty group otherwise.
func Value(ref traces.SpanRef) slog.Value {
	if !ref.IsValid() {
		return slog.GroupValue()
	}
	// Pack the hex backing bytes alongside the 3-element attr array so the
	// group value and both ID strings share one immutable heap allocation.
	g := new(groupedTrace)
	flags := encodeIDs(&g.hex, ref)
	s := unsafe.String(&g.hex[0], len(g.hex))
	g.attrs = [3]slog.Attr{
		slog.String(attrTraceID, s[:32]),
		slog.String(attrSpanID, s[32:]),
		slog.String(attrTraceFlags, flags),
	}
	return slog.GroupValue(g.attrs[:]...)
}

// Attr returns a [slog.Attr] for ref under key. If key is empty, [log/slog]
// inlines trace_id, span_id, and trace_flags as top-level attributes. If ref is
// invalid, Attr returns an empty group attribute (omitted by [log/slog]
// handlers).
func Attr(key string, ref traces.SpanRef) slog.Attr {
	return slog.Attr{
		Key:   key,
		Value: Value(ref),
	}
}

type groupEntry struct {
	name  string
	attrs []slog.Attr
}

// Handler is a [slog.Handler] that attaches trace_id, span_id, and trace_flags
// from the active [traces.SpanRef] in context at the root level, even when
// derived loggers use [slog.Logger.WithGroup].
//
// Handler is immutable and safe for concurrent use; construct one with
// [NewHandler]. Records without a valid [traces.SpanRef] in ctx are forwarded
// unmodified.
type Handler struct {
	base    slog.Handler // underlying handler without WithGroup applied
	grouped slog.Handler // underlying handler with WithGroup/WithAttrs applied
	key     string
	groups  []groupEntry
}

var _ slog.Handler = (*Handler)(nil)

// NewHandler returns a [Handler] wrapping next that attaches trace correlation
// fields from [traces.FromContext] to every log record carrying a valid
// [traces.SpanRef].
//
// If key is non-empty, fields are placed under a root group with that key (for
// example "trace"). If key is empty, trace_id, span_id, and trace_flags are
// added as top-level attributes. It panics if next is nil.
func NewHandler(next slog.Handler, key string) *Handler {
	if next == nil {
		panic("slogtraces: nil Handler")
	}
	return &Handler{
		base:    next,
		grouped: next,
		key:     key,
	}
}

// Enabled implements the [slog.Handler] interface.
func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.grouped.Enabled(ctx, level)
}

// Handle implements the [slog.Handler] interface.
func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	ref := traces.FromContext(ctx)
	if !ref.IsValid() {
		return h.grouped.Handle(ctx, r)
	}
	if len(h.groups) == 0 {
		r = r.Clone()
		addTraceAttrs(&r, h.key, ref)
		return h.base.Handle(ctx, r)
	}
	nr := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	addTraceAttrs(&nr, h.key, ref)
	if g, ok := wrapGroups(h.groups, r); ok {
		nr.AddAttrs(g)
	}
	return h.base.Handle(ctx, nr)
}

// WithAttrs implements the [slog.Handler] interface.
func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	if len(h.groups) == 0 {
		next := h.base.WithAttrs(attrs)
		return &Handler{
			base:    next,
			grouped: next,
			key:     h.key,
		}
	}
	groups := slices.Clone(h.groups)
	last := &groups[len(groups)-1]
	last.attrs = append(slices.Clip(last.attrs), attrs...)
	return &Handler{
		base:    h.base,
		grouped: h.grouped.WithAttrs(attrs),
		key:     h.key,
		groups:  groups,
	}
}

// WithGroup implements the [slog.Handler] interface.
func (h *Handler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	groups := append(slices.Clip(h.groups), groupEntry{name: name})
	return &Handler{
		base:    h.base,
		grouped: h.grouped.WithGroup(name),
		key:     h.key,
		groups:  groups,
	}
}

func addTraceAttrs(r *slog.Record, key string, ref traces.SpanRef) {
	if key == "" {
		tid, sid, flags := formatIDs(ref)
		r.AddAttrs(
			slog.String(attrTraceID, tid),
			slog.String(attrSpanID, sid),
			slog.String(attrTraceFlags, flags),
		)
		return
	}
	r.AddAttrs(Attr(key, ref))
}

func wrapGroups(groups []groupEntry, r slog.Record) (slog.Attr, bool) {
	n := r.NumAttrs()
	deepest := -1
	if n > 0 {
		deepest = len(groups) - 1
	} else {
		for i := len(groups) - 1; i >= 0; i-- {
			if len(groups[i].attrs) > 0 {
				deepest = i
				break
			}
		}
	}
	if deepest < 0 {
		return slog.Attr{}, false
	}

	// Compute the exact total elements across all active group levels so every
	// nested group slice is carved from a single backing allocation.
	total := 0
	if n > 0 {
		total = len(groups[deepest].attrs) + n
	}
	for i := deepest - 1; i >= 0; i-- {
		total += len(groups[i].attrs) + 1
	}

	var buf []slog.Attr
	if total > 0 {
		buf = make([]slog.Attr, 0, total)
	}
	var cur slog.Attr
	if n == 0 {
		cur = slog.Attr{
			Key:   groups[deepest].name,
			Value: slog.GroupValue(groups[deepest].attrs...),
		}
	} else {
		start := len(buf)
		buf = append(buf, groups[deepest].attrs...)
		r.Attrs(func(a slog.Attr) bool {
			buf = append(buf, a)
			return true
		})
		sub := buf[start:len(buf):len(buf)]
		cur = slog.Attr{
			Key:   groups[deepest].name,
			Value: slog.GroupValue(sub...),
		}
	}
	for i := deepest - 1; i >= 0; i-- {
		start := len(buf)
		buf = append(buf, groups[i].attrs...)
		buf = append(buf, cur)
		sub := buf[start:len(buf):len(buf)]
		cur = slog.Attr{
			Key:   groups[i].name,
			Value: slog.GroupValue(sub...),
		}
	}
	return cur, true
}
