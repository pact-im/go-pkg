// Package grpctraces provides [stats.Handler] instrumentation for gRPC servers
// and clients using [traces.Tracer].
//
// Wire [NewServerHandler] with [google.golang.org/grpc.StatsHandler] and
// [NewClientHandler] with [google.golang.org/grpc.WithStatsHandler]. Metadata
// extraction and injection are opt-in via [ServerHandler.WithExtract] and
// [ClientHandler.WithInject] (pass [ExtractTraceContext] and
// [InjectTraceContext] on trusted boundaries).
package grpctraces
