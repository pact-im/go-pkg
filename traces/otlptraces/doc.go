// Package otlptraces implements an OTLP/HTTP protobuf trace exporter using
// [net/http].
//
// [Exporter] satisfies [go.pact.im/x/traces/batchtraces.Exporter] and performs
// a single HTTP POST per batch; compose batching and retries around it using
// [*HTTPError] and [*PartialSuccessError]. Use [DefaultResource] and
// [SchemaURL] for standard OpenTelemetry resource metadata.
package otlptraces
