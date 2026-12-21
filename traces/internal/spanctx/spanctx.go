// Package spanctx provides single-allocation context storage shared between
// go.pact.im/x/traces and its instrumentation subpackages.
package spanctx

import "context"

type refKey struct{}

type refContext[R any] struct {
	context.Context
	ref R
}

func (c *refContext[R]) Value(key any) any {
	if key == (refKey{}) {
		return &c.ref
	}
	return c.Context.Value(key)
}

// WithRef returns a copy of parent carrying ref by value in a single
// allocation, retrievable via [Ref] or [Lookup] without heap-boxing ref.
// It panics if parent is nil.
func WithRef[R any](parent context.Context, ref R) context.Context {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	return &refContext[R]{
		Context: parent,
		ref:     ref,
	}
}

// Ref returns ref in O(1) when ctx was created directly by [WithRef].
func Ref[R any](ctx context.Context) (R, bool) {
	if c, ok := ctx.(*refContext[R]); ok {
		return c.ref, true
	}
	var zero R
	return zero, false
}

type spanContext[K comparable, V any] struct {
	context.Context
	key K
	val V
}

func (c *spanContext[K, V]) Value(key any) any {
	if key == c.key || key == (refKey{}) {
		return c.val
	}
	return c.Context.Value(key)
}

// WithSpan returns a copy of parent carrying sp under both the caller-private
// key (retrievable via [Span]) and the internal trace lookup key (read by
// [Lookup] in traces.FromContext) in a single allocation. Callers must pass a
// non-nil *traces.Span as sp. It panics if parent is nil.
func WithSpan[K comparable, V any](parent context.Context, key K, sp V) context.Context {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	return &spanContext[K, V]{
		Context: parent,
		key:     key,
		val:     sp,
	}
}

// Span retrieves the value stored under key by [WithSpan].
func Span[V any, K comparable](ctx context.Context, key K) (V, bool) {
	if ctx == nil {
		var zero V
		return zero, false
	}
	if c, ok := ctx.(*spanContext[K, V]); ok && c.key == key {
		return c.val, true
	}
	v, ok := ctx.Value(key).(V)
	return v, ok
}

// Lookup returns the value stored by [WithRef] (*R), [WithSpan] (V), or
// [WithEmbeddedSpan] (S), or nil if ctx is nil or carries none.
func Lookup(ctx context.Context) any {
	if ctx == nil {
		return nil
	}
	return ctx.Value(refKey{})
}

type embeddedSpanContext[S, T any] struct {
	context.Context
	sp  S
	val T
}

func (c *embeddedSpanContext[S, T]) Value(key any) any {
	if key == (refKey{}) {
		return c.sp
	}
	return c.Context.Value(key)
}

// WithEmbeddedSpan returns a copy of parent carrying sp under the internal
// trace lookup key (read by [Lookup] in traces.FromContext) while co-locating
// a zero-initialized T in the same heap allocation, returning both the context
// and a pointer to the embedded value. Callers must pass a non-nil
// *traces.Span as sp. Because T is initialized in place rather than passed by
// value, T may contain non-copyable fields such as [sync.Mutex]. It panics if
// parent is nil.
func WithEmbeddedSpan[T, S any](parent context.Context, sp S) (context.Context, *T) {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	c := &embeddedSpanContext[S, T]{
		Context: parent,
		sp:      sp,
	}
	return c, &c.val
}
