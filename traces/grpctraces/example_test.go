package grpctraces_test

import (
	"context"
	"fmt"

	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/stats"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/grpctraces"
	"go.pact.im/x/traces/tracestest"
)

// ExampleNewServerHandler_public demonstrates tracing a publicly exposed gRPC
// server. By default, incoming trace context metadata is ignored so untrusted
// clients cannot forge trace IDs or force sampling; every RPC starts a fresh
// root trace governed by the server’s own sampler.
func ExampleNewServerHandler_public() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	h := grpctraces.NewServerHandler(tr)
	ctx := h.TagRPC(context.Background(), &stats.RPCTagInfo{FullMethodName: "/pkg.Echo/Ping"})
	h.HandleRPC(ctx, &stats.End{})

	sp := rec.Records()[0]
	statusCode, _ := tracestest.Attr(sp, "rpc.response.status_code")
	fmt.Println(sp.Name, statusCode, sp.Parent.IsValid())
	// Output:
	// pkg.Echo/Ping OK false
}

// ExampleNewServerHandler_internal demonstrates tracing an internal gRPC server
// that trusts incoming W3C tracecontext metadata from upstream services by
// opting in via [grpctraces.ServerHandler.WithExtract] and attaches custom
// attributes via [grpctraces.ServerHandler.WithSpanInit].
func ExampleNewServerHandler_internal() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	h := grpctraces.NewServerHandler(tr).
		WithExtract(grpctraces.ExtractTraceContext).
		WithSpanInit(func(_ context.Context, _ *stats.RPCTagInfo, s *traces.SpanInit) {
			s.SetAttrs(traces.String("service.tier", "internal"))
		})

	md := metadata.Pairs("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	ctx := metadata.NewIncomingContext(context.Background(), md)
	ctx = h.TagRPC(ctx, &stats.RPCTagInfo{FullMethodName: "/pkg.Users/GetUser"})
	h.HandleRPC(ctx, &stats.End{})

	sp := rec.Records()[0]
	tier, _ := tracestest.Attr(sp, "service.tier")
	fmt.Println(sp.Name, sp.Parent.IsValid(), tier)
	// Output:
	// pkg.Users/GetUser true internal
}

// ExampleNewClientHandler_external demonstrates tracing outgoing RPCs to
// third-party gRPC services. By default, trace context metadata is not
// injected so internal trace IDs are not leaked outside your infrastructure.
func ExampleNewClientHandler_external() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	h := grpctraces.NewClientHandler(tr)
	ctx := h.TagRPC(context.Background(), &stats.RPCTagInfo{FullMethodName: "/ext.Billing/Charge"})
	h.HandleRPC(ctx, &stats.OutHeader{Client: true, Authority: "api.example.com:443"})
	h.HandleRPC(ctx, &stats.End{Client: true})

	_, hasOutMD := metadata.FromOutgoingContext(ctx)
	sp := rec.Records()[0]
	fmt.Println(sp.Name, hasOutMD)
	// Output:
	// ext.Billing/Charge false
}

// ExampleNewClientHandler_internal demonstrates tracing outgoing RPCs to
// internal downstream services by opting in to W3C tracecontext injection via
// [grpctraces.ClientHandler.WithInject].
func ExampleNewClientHandler_internal() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	h := grpctraces.NewClientHandler(tr).WithInject(grpctraces.InjectTraceContext)
	ctx := h.TagRPC(context.Background(), &stats.RPCTagInfo{FullMethodName: "/pkg.Users/GetUser"})
	h.HandleRPC(ctx, &stats.OutHeader{Client: true, Authority: "users.internal:9090"})
	h.HandleRPC(ctx, &stats.End{Client: true})

	md, _ := metadata.FromOutgoingContext(ctx)
	sp := rec.Records()[0]
	fmt.Println(sp.Name, len(md.Get("traceparent")) == 1)
	// Output:
	// pkg.Users/GetUser true
}
