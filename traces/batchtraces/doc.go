// Package batchtraces provides [traces.Handler] implementations backed by a
// single-attempt [Exporter].
//
// Use [Batcher] to buffer finished spans and export them asynchronously in
// bounded batches (run via [Batcher.Run], for example with
// [go.pact.im/x/process]), or [Passthrough] to export each span synchronously.
// Compose retries and timeouts by wrapping [Exporter].
package batchtraces
