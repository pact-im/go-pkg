// Package httptraces provides [http.Handler] and [http.RoundTripper]
// instrumentation using [traces.Tracer].
//
// Wrap servers with [NewHandler] and clients with [NewTransport]. Header
// extraction and injection are opt-in via [Handler.WithExtract] and
// [Transport.WithInject] (pass [ExtractTraceContext] and [InjectTraceContext]
// on trusted boundaries). URL userinfo and sensitive query parameters are
// redacted automatically.
package httptraces
