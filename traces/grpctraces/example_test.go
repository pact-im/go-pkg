package grpctraces_test

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/grpctraces"
	"go.pact.im/x/traces/traceparent"
)

// ExampleNewServerHandler_public demonstrates tracing a publicly exposed gRPC
// server. By default, incoming trace context metadata is ignored so untrusted
// clients cannot forge trace IDs or force sampling; every RPC starts a fresh
// root trace governed by the server’s own sampler.
func ExampleNewServerHandler_public() {
	tr := traces.New(traces.DiscardHandler()).WithSampler(traces.ParentBased(traces.Ratio(0.1)))

	srv := grpc.NewServer(
		grpc.StatsHandler(grpctraces.NewServerHandler(tr)),
	)
	_ = srv
}

// ExampleNewServerHandler_internal demonstrates tracing an internal gRPC server
// that trusts incoming W3C traceparent metadata from upstream services by
// opting in via [grpctraces.Handler.WithExtract].
func ExampleNewServerHandler_internal() {
	tr := traces.New(traces.DiscardHandler()).WithSampler(traces.ParentBased(traces.Ratio(0.1)))

	srv := grpc.NewServer(
		grpc.StatsHandler(grpctraces.NewServerHandler(tr).WithExtract(traceparent.Extract)),
	)
	_ = srv
}

// ExampleNewClientHandler_external demonstrates tracing outgoing RPCs to
// third-party gRPC services. By default, trace context metadata is not
// injected so internal trace IDs are not leaked outside your infrastructure.
func ExampleNewClientHandler_external() {
	tr := traces.New(traces.DiscardHandler())

	conn, _ := grpc.NewClient("example.com:443",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(grpctraces.NewClientHandler(tr)),
	)
	_ = conn
}

// ExampleNewClientHandler_internal demonstrates tracing outgoing RPCs to
// internal downstream services by opting in to W3C traceparent injection via
// [grpctraces.Handler.WithInject].
func ExampleNewClientHandler_internal() {
	tr := traces.New(traces.DiscardHandler())

	conn, _ := grpc.NewClient("users.internal:9090",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(grpctraces.NewClientHandler(tr).WithInject(traceparent.Inject)),
	)
	_ = conn
}
