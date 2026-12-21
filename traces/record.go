package traces

import (
	"time"
)

// SpanKind describes the role of a span in a trace.
type SpanKind uint8

// Span kinds matching OpenTelemetry SpanKind values.
const (
	// SpanKindUnspecified indicates that the span kind is not specified.
	SpanKindUnspecified SpanKind = iota
	// SpanKindInternal represents an internal operation within an application.
	SpanKindInternal
	// SpanKindServer represents handling a synchronous incoming remote request.
	SpanKindServer
	// SpanKindClient represents making a synchronous outgoing remote request.
	SpanKindClient
	// SpanKindProducer represents initiating an asynchronous message send.
	SpanKindProducer
	// SpanKindConsumer represents processing an asynchronous received message.
	SpanKindConsumer
)

// Scope identifies the instrumentation scope that created a span.
type Scope struct {
	// Name is the instrumentation scope name (for example a package import path).
	Name string
	// Version is the optional instrumentation scope version.
	Version string
	// SchemaURL is the optional OpenTelemetry semantic conventions schema URL
	// for spans emitted by this scope.
	SchemaURL string
}

// Record is an immutable snapshot of a finished span delivered to a [Handler].
//
// Handlers must not modify slices contained in Record. A Record remains valid
// after [Handler.Handle] returns.
type Record struct {
	// Ref is the identity of this span.
	Ref SpanRef
	// Parent is the valid parent span reference, or zero for root spans.
	Parent SpanRef
	// Scope identifies the instrumentation scope that created the span.
	Scope Scope
	// Name is the span name.
	Name string
	// Kind is the span kind.
	Kind SpanKind
	// Start is the time when the span started.
	Start time.Time
	// End is the time when the span ended.
	End time.Time
	// Attrs holds the span’s deduplicated attributes (including tracer-level
	// attributes from [Tracer.WithAttrs]).
	Attrs []Attr
	// Err is the error recorded on the span, if any.
	Err error
}
