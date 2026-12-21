package spanctx_test

import (
	"context"
	"testing"

	"go.pact.im/x/traces/internal/spanctx"
)

type testKey struct{ id int }

func TestWithRefAndSpan(t *testing.T) {
	t.Run("WithRef nil parent panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		var nilCtx context.Context
		spanctx.WithRef(nilCtx, 42)
	})

	t.Run("WithSpan nil parent panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		var nilCtx context.Context
		spanctx.WithSpan(nilCtx, testKey{1}, "sp")
	})

	t.Run("Ref fast path and Lookup through wrapped context", func(t *testing.T) {
		base := context.WithValue(t.Context(), testKey{77}, "parent-val")
		ctx := spanctx.WithRef(base, 123)
		if got := ctx.Value(testKey{77}); got != "parent-val" {
			t.Fatalf("parent value through WithRef = %v, want parent-val", got)
		}
		if got, ok := spanctx.Ref[int](ctx); !ok || got != 123 {
			t.Fatalf("Ref = (%d, %v), want (123, true)", got, ok)
		}
		wrapped := context.WithValue(ctx, testKey{99}, "other")
		if _, ok := spanctx.Ref[int](wrapped); ok {
			t.Fatal("expected Ref fast path miss on wrapped context")
		}
		if p, ok := spanctx.Lookup(wrapped).(*int); !ok || *p != 123 {
			t.Fatalf("Lookup = %#v, want *123", spanctx.Lookup(wrapped))
		}
	})

	t.Run("WithEmbeddedSpan nil parent panics and delegates Value", func(t *testing.T) {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic")
				}
			}()
			var nilCtx context.Context
			spanctx.WithEmbeddedSpan[int](nilCtx, "sp")
		}()

		base := context.WithValue(t.Context(), testKey{88}, "outer")
		ctx, val := spanctx.WithEmbeddedSpan[int](base, "sp-embed")
		*val = 20
		if got := spanctx.Lookup(ctx); got != "sp-embed" {
			t.Fatalf("Lookup = %#v, want sp-embed", got)
		}
		if got := ctx.Value(testKey{88}); got != "outer" {
			t.Fatalf("parent value = %#v, want outer", got)
		}
		if *val != 20 {
			t.Fatalf("embedded val = %d, want 20", *val)
		}
	})

	t.Run("Span fast path, wrapped lookup, nil ctx, and key isolation", func(t *testing.T) {
		var nilCtx context.Context
		if _, ok := spanctx.Span[string](nilCtx, testKey{1}); ok {
			t.Fatal("expected false for nil ctx")
		}
		if got := spanctx.Lookup(nilCtx); got != nil {
			t.Fatalf("Lookup(nil) = %#v, want nil", got)
		}

		ctx := spanctx.WithSpan(t.Context(), testKey{1}, "span1")
		if got, ok := spanctx.Span[string](ctx, testKey{1}); !ok || got != "span1" {
			t.Fatalf("Span(k1) = (%q, %v), want (span1, true)", got, ok)
		}
		if got := spanctx.Lookup(ctx); got != "span1" {
			t.Fatalf("Lookup = %#v, want span1", got)
		}
		if _, ok := spanctx.Span[string](ctx, testKey{2}); ok {
			t.Fatal("unexpected hit for distinct key")
		}

		ctx2 := spanctx.WithSpan(ctx, testKey{2}, "span2")
		if got, ok := spanctx.Span[string](ctx2, testKey{1}); !ok || got != "span1" {
			t.Fatalf("wrapped Span(k1) = (%q, %v), want (span1, true)", got, ok)
		}
		if got, ok := spanctx.Span[string](ctx2, testKey{2}); !ok || got != "span2" {
			t.Fatalf("Span(k2) = (%q, %v), want (span2, true)", got, ok)
		}
		if got := spanctx.Lookup(ctx2); got != "span2" {
			t.Fatalf("Lookup(ctx2) = %#v, want span2", got)
		}
	})
}
