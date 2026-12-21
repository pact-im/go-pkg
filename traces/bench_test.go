package traces_test

import (
	"context"
	"testing"

	"go.pact.im/x/traces"
)

func BenchmarkTracer_StartEnd(b *testing.B) {
	ctx := context.Background()
	noop := traces.HandlerFunc(func(context.Context, traces.Record) error { return nil })

	b.Run("Recording", func(b *testing.B) {
		tr := traces.New(noop)
		b.ReportAllocs()
		for b.Loop() {
			sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "op",
				traces.String("k", "v"),
			)
			sp.End(ctx)
		}
	})

	b.Run("Unsampled", func(b *testing.B) {
		tr := traces.New(noop).WithSampler(traces.NeverSample())
		b.ReportAllocs()
		for b.Loop() {
			sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "op")
			sp.End(ctx)
		}
	})

	b.Run("StartFunc_Recording", func(b *testing.B) {
		tr := traces.New(noop)
		b.ReportAllocs()
		for b.Loop() {
			sp := tr.StartFunc(ctx, traces.SpanRef{}, traces.SpanKindInternal, func(s *traces.SpanInit) {
				s.SetName("op")
				s.SetAttrs(traces.String("k", "v"))
			})
			sp.End(ctx)
		}
	})

	b.Run("StartFunc_Unsampled", func(b *testing.B) {
		tr := traces.New(noop).WithSampler(traces.NeverSample())
		b.ReportAllocs()
		for b.Loop() {
			sp := tr.StartFunc(ctx, traces.SpanRef{}, traces.SpanKindInternal, func(s *traces.SpanInit) {
				s.SetName("op")
				s.SetAttrs(traces.String("k", "v"))
			})
			sp.End(ctx)
		}
	})

	b.Run("Discard", func(b *testing.B) {
		tr := traces.New(traces.DiscardHandler())
		b.ReportAllocs()
		for b.Loop() {
			sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "op")
			sp.End(ctx)
		}
	})

	b.Run("UnsampledChild", func(b *testing.B) {
		tr := traces.New(noop)
		unsampledParent := traces.SpanRef{
			TraceID: traces.TraceID{15: 1},
			SpanID:  traces.SpanID{7: 1},
			Sampled: false,
		}
		b.ReportAllocs()
		for b.Loop() {
			sp := tr.Start(ctx, unsampledParent, traces.SpanKindClient, "op")
			sp.End(ctx)
		}
	})

	b.Run("WithAttrs", func(b *testing.B) {
		tr := traces.New(noop).WithAttrs(traces.String("service.component", "api"))
		b.ReportAllocs()
		for b.Loop() {
			sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "op",
				traces.String("k", "v"),
			)
			sp.End(ctx)
		}
	})
}

func BenchmarkSpan_SetAttrs(b *testing.B) {
	ctx := context.Background()
	noop := traces.HandlerFunc(func(context.Context, traces.Record) error { return nil })
	tr := traces.New(noop)

	b.Run("Overwrite", func(b *testing.B) {
		sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "op",
			traces.String("a", "1"),
			traces.String("b", "2"),
		)
		defer sp.End(ctx)
		b.ReportAllocs()
		for b.Loop() {
			sp.SetAttrs(traces.String("b", "3"))
		}
	})
}

func BenchmarkFromContext(b *testing.B) {
	ref := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 1},
		Sampled: true,
	}
	directCtx := traces.NewContext(context.Background(), ref)
	type key struct{}
	wrappedCtx := context.WithValue(directCtx, key{}, 1)

	b.Run("Direct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if got := traces.FromContext(directCtx); got != ref {
				b.Fatal("mismatch")
			}
		}
	})

	b.Run("Wrapped", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if got := traces.FromContext(wrappedCtx); got != ref {
				b.Fatal("mismatch")
			}
		}
	})
}

func BenchmarkTraceState(b *testing.B) {
	const canonical = "rojo=00f067aa0ba902b7,congo=t61rcWkgMzE,190@nr=0-0-33202"
	const nonCanonical = "  rojo=00f067aa0ba902b7 , , congo=t61rcWkgMzE , 190@nr=0-0-33202 "

	b.Run("ParseCanonical", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = traces.ParseTraceState(canonical)
		}
	})

	b.Run("ParseNonCanonical", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = traces.ParseTraceState(nonCanonical)
		}
	})

	ts, _ := traces.ParseTraceState(canonical)

	b.Run("Get", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = ts.Get("190@nr")
		}
	})

	b.Run("With", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = ts.With("pact", "v1")
		}
	})

	b.Run("DeleteMissing", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = ts.Delete("missing")
		}
	})

	b.Run("DeleteHead", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = ts.Delete("rojo")
		}
	})
}
