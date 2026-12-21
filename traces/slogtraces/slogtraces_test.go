package slogtraces_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"testing/slogtest"
	"time"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/slogtraces"
)

func TestHandler(t *testing.T) {
	sampled := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 2},
		Sampled: true,
	}
	unsampled := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 2},
		Sampled: false,
	}

	t.Run("nil handler panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil Handler")
			}
		}()
		slogtraces.NewHandler(nil, "trace")
	})

	t.Run("Value and Attr on invalid ref return empty group", func(t *testing.T) {
		v := slogtraces.Value(traces.SpanRef{})
		if v.Kind() != slog.KindGroup || len(v.Group()) != 0 {
			t.Fatalf("Value(zero) = %v, want empty group", v)
		}
		a := slogtraces.Attr("trace", traces.SpanRef{})
		if a.Key != "trace" || len(a.Value.Group()) != 0 {
			t.Fatalf("Attr(zero) = %v, want empty group under trace", a)
		}
	})

	tests := []struct {
		name     string
		key      string
		ref      traces.SpanRef
		nilCtx   bool
		wantHas  []string
		wantMiss []string
	}{
		{
			name: "grouped sampled",
			key:  "trace",
			ref:  sampled,
			wantHas: []string{
				"trace.trace_id=" + sampled.TraceID.String(),
				"trace.span_id=" + sampled.SpanID.String(),
				"trace.trace_flags=01",
			},
		},
		{
			name: "top-level sampled",
			key:  "",
			ref:  sampled,
			wantHas: []string{
				"trace_id=" + sampled.TraceID.String(),
				"span_id=" + sampled.SpanID.String(),
				"trace_flags=01",
			},
		},
		{
			name: "top-level unsampled",
			key:  "",
			ref:  unsampled,
			wantHas: []string{
				"trace_id=" + unsampled.TraceID.String(),
				"span_id=" + unsampled.SpanID.String(),
				"trace_flags=00",
			},
		},
		{
			name:     "invalid ref omitted",
			key:      "trace",
			ref:      traces.SpanRef{},
			wantMiss: []string{"trace_id", "span_id"},
		},
		{
			name:     "nil context safe",
			key:      "trace",
			nilCtx:   true,
			wantMiss: []string{"trace_id", "span_id"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := slogtraces.NewHandler(slog.NewTextHandler(&buf, nil), tt.key)
			if tt.nilCtx {
				var nilCtx context.Context
				if err := h.Handle(nilCtx, slog.NewRecord(time.Time{}, slog.LevelInfo, "msg", 0)); err != nil {
					t.Fatal(err)
				}
			} else {
				logger := slog.New(h)
				ctx := t.Context()
				if tt.ref.IsValid() {
					ctx = traces.NewContext(ctx, tt.ref)
				}
				logger.InfoContext(ctx, "msg")
			}

			out := buf.String()
			for _, sub := range tt.wantHas {
				if !strings.Contains(out, sub) {
					t.Errorf("output %q missing %q", out, sub)
				}
			}
			for _, sub := range tt.wantMiss {
				if strings.Contains(out, sub) {
					t.Errorf("output %q unexpectedly contains %q", out, sub)
				}
			}
		})
	}

	t.Run("WithGroup keeps trace at root level", func(t *testing.T) {
		var buf bytes.Buffer
		base := slogtraces.NewHandler(slog.NewJSONHandler(&buf, nil), "trace")
		logger := slog.New(base).
			With("env", "prod").
			WithGroup("greeter").
			With("component", "rpc").
			WithGroup("sub")

		ctx := traces.NewContext(t.Context(), sampled)
		logger.InfoContext(ctx, "hello", slog.String("name", "world"))

		var row map[string]any
		if err := json.Unmarshal(buf.Bytes(), &row); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		traceObj, ok := row["trace"].(map[string]any)
		if !ok || traceObj["trace_id"] != sampled.TraceID.String() || traceObj["span_id"] != sampled.SpanID.String() {
			t.Fatalf("root trace = %#v, full=%s", row["trace"], buf.String())
		}
		if row["env"] != "prod" {
			t.Fatalf("env = %v, want prod", row["env"])
		}
		greeter, ok := row["greeter"].(map[string]any)
		if !ok || greeter["component"] != "rpc" {
			t.Fatalf("greeter = %#v", row["greeter"])
		}
		if _, leaked := greeter["trace"]; leaked {
			t.Fatalf("trace leaked inside greeter group: %s", buf.String())
		}
		sub, ok := greeter["sub"].(map[string]any)
		if !ok || sub["name"] != "world" {
			t.Fatalf("sub = %#v", greeter["sub"])
		}
	})

	t.Run("WithGroup empty record omits empty groups", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slogtraces.NewHandler(slog.NewJSONHandler(&buf, nil), "trace")).
			WithGroup("empty")
		ctx := traces.NewContext(t.Context(), sampled)
		logger.InfoContext(ctx, "ping")

		var row map[string]any
		if err := json.Unmarshal(buf.Bytes(), &row); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		if _, ok := row["empty"]; ok {
			t.Fatalf("empty group should be omitted: %s", buf.String())
		}
		if _, ok := row["trace"].(map[string]any); !ok {
			t.Fatalf("missing root trace: %s", buf.String())
		}
	})

	t.Run("nested WithGroup WithAttrs without record attrs and direct no-op WithAttrs/WithGroup", func(t *testing.T) {
		var buf bytes.Buffer
		h := slogtraces.NewHandler(slog.NewJSONHandler(&buf, nil), "trace")
		if h.WithAttrs(nil) != h {
			t.Fatal("WithAttrs(nil) should return h unchanged")
		}
		if h.WithGroup("") != h {
			t.Fatal("WithGroup(\"\") should return h unchanged")
		}
		if !h.Enabled(t.Context(), slog.LevelInfo) {
			t.Fatal("Enabled(Info) = false, want true")
		}

		// Nested deepest > 0 group with WithAttrs and 0 record attrs.
		parent := slog.New(h).WithGroup("outer").WithGroup("inner")
		sibA := parent.With("k", "a")
		sibB := parent.With("k", "b")
		ctx := traces.NewContext(t.Context(), sampled)
		sibA.InfoContext(ctx, "pingA")
		sibB.InfoContext(ctx, "pingB")

		lines := parseJSONLines(t, buf.Bytes(), true)
		if len(lines) != 2 {
			t.Fatalf("got %d lines, want 2", len(lines))
		}
		if lines[0]["outer"].(map[string]any)["inner"].(map[string]any)["k"] != "a" ||
			lines[1]["outer"].(map[string]any)["inner"].(map[string]any)["k"] != "b" {
			t.Fatalf("sibling group isolation mismatch: %+v", lines)
		}
	})

	t.Run("WithGroup WithAttrs without record attrs omits trailing empty group", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slogtraces.NewHandler(slog.NewJSONHandler(&buf, nil), "trace")).
			WithGroup("outer").
			With("k", "v").
			WithGroup("empty")
		ctx := traces.NewContext(t.Context(), sampled)
		logger.InfoContext(ctx, "ping")

		var row map[string]any
		if err := json.Unmarshal(buf.Bytes(), &row); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		outer, ok := row["outer"].(map[string]any)
		if !ok || outer["k"] != "v" {
			t.Fatalf("outer = %#v, full=%s", row["outer"], buf.String())
		}
		if _, ok := outer["empty"]; ok {
			t.Fatalf("trailing empty group should be omitted: %s", buf.String())
		}
		if _, ok := row["trace"].(map[string]any); !ok {
			t.Fatalf("missing root trace: %s", buf.String())
		}
	})

	t.Run("slogtest compliance", func(t *testing.T) {
		var buf bytes.Buffer
		h := slogtraces.NewHandler(slog.NewJSONHandler(&buf, nil), "trace")
		err := slogtest.TestHandler(h, func() []map[string]any {
			return parseJSONLines(t, buf.Bytes(), false)
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("slogtest compliance with active SpanRef", func(t *testing.T) {
		var buf bytes.Buffer
		h := withSpanRefHandler{
			Handler: slogtraces.NewHandler(slog.NewJSONHandler(&buf, nil), "trace"),
			ref:     sampled,
		}
		err := slogtest.TestHandler(h, func() []map[string]any {
			return parseJSONLines(t, buf.Bytes(), true)
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

type withSpanRefHandler struct {
	slog.Handler
	ref traces.SpanRef
}

func (h withSpanRefHandler) Handle(ctx context.Context, r slog.Record) error {
	return h.Handler.Handle(traces.NewContext(ctx, h.ref), r)
}

func (h withSpanRefHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return withSpanRefHandler{Handler: h.Handler.WithAttrs(attrs), ref: h.ref}
}

func (h withSpanRefHandler) WithGroup(name string) slog.Handler {
	return withSpanRefHandler{Handler: h.Handler.WithGroup(name), ref: h.ref}
}

func parseJSONLines(t *testing.T, data []byte, expectTrace bool) []map[string]any {
	t.Helper()
	var ms []map[string]any
	for line := range bytes.SplitSeq(bytes.TrimSpace(data), []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		if expectTrace {
			if _, ok := m["trace"].(map[string]any); !ok {
				t.Fatalf("missing root trace group in %s", string(line))
			}
			delete(m, "trace")
		}
		ms = append(ms, m)
	}
	return ms
}

type discardSlogHandler struct{}

func (discardSlogHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (discardSlogHandler) Handle(context.Context, slog.Record) error { return nil }
func (d discardSlogHandler) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discardSlogHandler) WithGroup(string) slog.Handler           { return d }

func BenchmarkHandler(b *testing.B) {
	ctx := traces.NewContext(context.Background(), traces.SpanRef{
		TraceID: traces.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:  traces.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		Sampled: true,
	})
	rec := slog.NewRecord(time.Now(), slog.LevelInfo, "msg", 0)
	rec.AddAttrs(slog.String("k", "v"))

	b.Run("TopLevel", func(b *testing.B) {
		h := slogtraces.NewHandler(discardSlogHandler{}, "")
		b.ReportAllocs()
		for b.Loop() {
			_ = h.Handle(ctx, rec)
		}
	})

	b.Run("Grouped", func(b *testing.B) {
		h := slogtraces.NewHandler(discardSlogHandler{}, "trace")
		b.ReportAllocs()
		for b.Loop() {
			_ = h.Handle(ctx, rec)
		}
	})

	b.Run("WithGroup", func(b *testing.B) {
		h := slogtraces.NewHandler(discardSlogHandler{}, "trace").WithGroup("svc")
		b.ReportAllocs()
		for b.Loop() {
			_ = h.Handle(ctx, rec)
		}
	})

	b.Run("WithGroup_Nested", func(b *testing.B) {
		h := slogtraces.NewHandler(discardSlogHandler{}, "trace").
			WithGroup("outer").
			WithAttrs([]slog.Attr{slog.String("a", "1")}).
			WithGroup("inner")
		b.ReportAllocs()
		for b.Loop() {
			_ = h.Handle(ctx, rec)
		}
	})

	b.Run("NoSpan", func(b *testing.B) {
		h := slogtraces.NewHandler(discardSlogHandler{}, "trace")
		bg := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			_ = h.Handle(bg, rec)
		}
	})
}
