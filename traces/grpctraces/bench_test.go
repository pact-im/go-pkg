package grpctraces_test

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/stats"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/grpctraces"
)

func BenchmarkServerHandler(b *testing.B) {
	tr := traces.New(traces.HandlerFunc(func(context.Context, traces.Record) error { return nil }))
	info := &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/GetUser"}
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 50051}
	end := &stats.End{}

	b.Run("Default", func(b *testing.B) {
		h := grpctraces.NewServerHandler(tr)
		baseCtx := peer.NewContext(b.Context(), &peer.Peer{Addr: addr})
		baseCtx = h.TagConn(baseCtx, &stats.ConnTagInfo{RemoteAddr: addr})
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("WithSpanInit", func(b *testing.B) {
		h := grpctraces.NewServerHandler(tr).WithSpanInit(func(_ context.Context, _ *stats.RPCTagInfo, s *traces.SpanInit) {
			s.SetAttrs(traces.String("tenant", "acme"))
		})
		baseCtx := h.TagConn(b.Context(), &stats.ConnTagInfo{RemoteAddr: addr})
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("WithExtract_HeadersPresent", func(b *testing.B) {
		h := grpctraces.NewServerHandler(tr).WithExtract(grpctraces.ExtractTraceContext)
		inMD := metadata.Pairs(
			"authorization", "Bearer tok",
			"user-agent", "grpc-go/1.85",
			"x-request-id", "req-123",
			"x-tenant", "acme",
			"x-region", "eu-west-1",
			"traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		)
		baseCtx := metadata.NewIncomingContext(b.Context(), inMD)
		baseCtx = h.TagConn(baseCtx, &stats.ConnTagInfo{RemoteAddr: addr})
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("WithExtract_NoTraceparent", func(b *testing.B) {
		h := grpctraces.NewServerHandler(tr).WithExtract(grpctraces.ExtractTraceContext)
		inMD := metadata.Pairs(
			"authorization", "Bearer tok",
			"user-agent", "grpc-go/1.85",
			"x-request-id", "req-123",
			"x-tenant", "acme",
			"x-region", "eu-west-1",
		)
		baseCtx := metadata.NewIncomingContext(b.Context(), inMD)
		baseCtx = h.TagConn(baseCtx, &stats.ConnTagInfo{RemoteAddr: addr})
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("Unsampled", func(b *testing.B) {
		h := grpctraces.NewServerHandler(tr.WithSampler(traces.NeverSample()))
		baseCtx := h.TagConn(b.Context(), &stats.ConnTagInfo{RemoteAddr: addr})
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("Discard", func(b *testing.B) {
		h := grpctraces.NewServerHandler(traces.New(traces.DiscardHandler()))
		baseCtx := h.TagConn(b.Context(), &stats.ConnTagInfo{RemoteAddr: addr})
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, end)
		}
	})
}

func BenchmarkClientHandler(b *testing.B) {
	tr := traces.New(traces.HandlerFunc(func(context.Context, traces.Record) error { return nil }))
	info := &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/GetUser"}
	outHdr := &stats.OutHeader{
		Client:     true,
		Authority:  "api.example.com:443",
		RemoteAddr: &net.TCPAddr{IP: net.IPv4(10, 0, 0, 2), Port: 443},
	}
	end := &stats.End{Client: true}

	b.Run("Default", func(b *testing.B) {
		h := grpctraces.NewClientHandler(tr)
		baseCtx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, outHdr)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("WithSpanInit", func(b *testing.B) {
		h := grpctraces.NewClientHandler(tr).WithSpanInit(func(_ context.Context, _ *stats.RPCTagInfo, s *traces.SpanInit) {
			s.SetAttrs(traces.String("tenant", "acme"))
		})
		baseCtx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, outHdr)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("WithInject_Empty", func(b *testing.B) {
		h := grpctraces.NewClientHandler(tr).WithInject(grpctraces.InjectTraceContext)
		baseCtx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, outHdr)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("WithInject_ExistingHeaders", func(b *testing.B) {
		h := grpctraces.NewClientHandler(tr).WithInject(grpctraces.InjectTraceContext)
		outMD := metadata.Pairs(
			"authorization", "Bearer tok",
			"x-request-id", "req-123",
			"x-tenant", "acme",
			"x-region", "eu-west-1",
			"x-version", "v2",
		)
		baseCtx := metadata.NewOutgoingContext(b.Context(), outMD)
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, outHdr)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("WithInject_ReplaceStale", func(b *testing.B) {
		h := grpctraces.NewClientHandler(tr).WithInject(grpctraces.InjectTraceContext)
		outMD := metadata.Pairs(
			"authorization", "Bearer tok",
			"traceparent", "00-11111111111111111111111111111111-1111111111111111-01",
			"tracestate", "stale=1",
		)
		baseCtx := metadata.NewOutgoingContext(b.Context(), outMD)
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, outHdr)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("Unsampled", func(b *testing.B) {
		h := grpctraces.NewClientHandler(tr.WithSampler(traces.NeverSample()))
		baseCtx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, outHdr)
			h.HandleRPC(ctx, end)
		}
	})

	b.Run("Discard", func(b *testing.B) {
		h := grpctraces.NewClientHandler(traces.New(traces.DiscardHandler()))
		baseCtx := b.Context()
		b.ReportAllocs()
		for b.Loop() {
			ctx := h.TagRPC(baseCtx, info)
			h.HandleRPC(ctx, outHdr)
			h.HandleRPC(ctx, end)
		}
	})
}
