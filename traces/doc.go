// Package traces provides distributed tracing primitives.
//
// Create a [Tracer] with [New] and pass it explicitly to instrumented code.
// Start spans with [Tracer.Start] or [Tracer.StartFunc] using an explicit
// parent [SpanRef] (a zero value starts a new trace), and finish them with
// [Span.End] or [EndError]. Use [NewContext] and [FromContext] to carry a
// [SpanRef] across API boundaries.
//
// By convention, accept [SpanRef] when a function only needs a parent for its
// own spans, and accept *[Span] when it annotates the caller’s span. Pass
// [DiscardHandler] to [New] to disable span recording explicitly.
package traces
