package grpctraces

import (
	"context"
	"net"
	"strconv"
	"strings"

	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	"go.pact.im/x/traces"
)

const scopeName = "go.pact.im/x/traces/grpctraces"

const (
	attrRPCSystemName         = "rpc.system.name"
	attrRPCMethod             = "rpc.method"
	attrRPCResponseStatusCode = "rpc.response.status_code"
	attrServerAddress         = "server.address"
	attrServerPort            = "server.port"
	attrNetworkPeerAddress    = "network.peer.address"
	attrNetworkPeerPort       = "network.peer.port"
	attrErrorType             = "error.type"
	rpcSystemGRPC             = "grpc"
	rpcMethodOther            = "_OTHER"
)

type spanKey struct{}

// Handler implements the [stats.Handler] interface for gRPC clients and
// servers.
type Handler struct {
	tracer   *traces.Tracer
	filter   func(ctx context.Context, info *stats.RPCTagInfo) bool
	extract  func(get func(key string) []string) traces.SpanRef
	inject   func(ref traces.SpanRef, set func(key, value string))
	spanName func(ctx context.Context, info *stats.RPCTagInfo) string
	attrs    func(ctx context.Context, info *stats.RPCTagInfo) []traces.Attr
	server   bool
}

var _ stats.Handler = (*Handler)(nil)

// NewServerHandler returns a new [Handler] instance for tracing incoming gRPC
// RPCs. Incoming metadata is ignored by default; call [Handler.WithExtract] to
// opt in to trace context extraction.
func NewServerHandler(tr *traces.Tracer) *Handler {
	return &Handler{
		tracer: tr.WithScope(traces.Scope{Name: scopeName}),
		server: true,
	}
}

// NewClientHandler returns a new [Handler] instance for tracing outgoing gRPC
// RPCs. Outgoing metadata is not modified by default; call [Handler.WithInject]
// to opt in to trace context injection.
func NewClientHandler(tr *traces.Tracer) *Handler {
	return &Handler{
		tracer: tr.WithScope(traces.Scope{Name: scopeName}),
		server: false,
	}
}

// WithFilter returns a [Handler] that only traces RPCs for which f returns
// true. Filtered-out RPCs do not create spans or inject trace metadata. If f is
// nil, all RPCs are traced.
func (h *Handler) WithFilter(
	f func(ctx context.Context, info *stats.RPCTagInfo) bool,
) *Handler {
	c := *h
	c.filter = f
	return &c
}

// WithExtract returns a [Handler] using f to extract the parent
// [traces.SpanRef] from incoming metadata (for example [traceparent.Extract]).
// If f is nil, incoming metadata is ignored.
func (h *Handler) WithExtract(
	f func(get func(key string) []string) traces.SpanRef,
) *Handler {
	c := *h
	c.extract = f
	return &c
}

// WithInject returns a [Handler] using f to inject [traces.SpanRef] into
// outgoing metadata (for example [traceparent.Inject]). If f is nil, no trace
// metadata is injected.
func (h *Handler) WithInject(
	f func(ref traces.SpanRef, set func(key, value string)),
) *Handler {
	c := *h
	c.inject = f
	return &c
}

// WithSpanName returns a [Handler] using f to compute the span name from the
// RPC tag info. If f is nil, it restores using rpc.method (falling back to
// "grpc").
func (h *Handler) WithSpanName(
	f func(ctx context.Context, info *stats.RPCTagInfo) string,
) *Handler {
	c := *h
	c.spanName = f
	return &c
}

// WithAttrs returns a [Handler] using f to attach additional start-time
// attributes for each RPC. If f is nil, only default attributes are added.
func (h *Handler) WithAttrs(
	f func(ctx context.Context, info *stats.RPCTagInfo) []traces.Attr,
) *Handler {
	c := *h
	c.attrs = f
	return &c
}

// TagRPC implements the [stats.Handler] interface.
func (h *Handler) TagRPC(ctx context.Context, info *stats.RPCTagInfo) context.Context {
	if h.filter != nil && !h.filter(ctx, info) {
		return ctx
	}

	method := strings.TrimPrefix(info.FullMethodName, "/")
	name := method
	if method == "" {
		method = rpcMethodOther
		name = rpcSystemGRPC
	}
	if h.spanName != nil {
		if n := h.spanName(ctx, info); n != "" {
			name = n
		}
	}

	attrs := []traces.Attr{
		traces.String(attrRPCSystemName, rpcSystemGRPC),
		traces.String(attrRPCMethod, method),
	}
	if h.attrs != nil {
		attrs = append(attrs, h.attrs(ctx, info)...)
	}

	if h.server {
		var parent traces.SpanRef
		if h.extract != nil {
			md, _ := metadata.FromIncomingContext(ctx)
			parent = h.extract(md.Get)
		}
		sp := h.tracer.Start(ctx, parent, traces.SpanKindServer, name, attrs...)
		ctx = context.WithValue(ctx, spanKey{}, sp)
		return traces.NewContext(ctx, sp.Ref())
	}

	sp := h.tracer.Start(ctx, traces.FromContext(ctx), traces.SpanKindClient, name, attrs...)
	if h.inject != nil {
		h.inject(sp.Ref(), func(k, v string) {
			ctx = metadata.AppendToOutgoingContext(ctx, k, v)
		})
	}
	return context.WithValue(ctx, spanKey{}, sp)
}

// HandleRPC implements the [stats.Handler] interface, finishing the span on
// [stats.End].
func (h *Handler) HandleRPC(ctx context.Context, s stats.RPCStats) {
	end, ok := s.(*stats.End)
	if !ok {
		return
	}
	sp, _ := ctx.Value(spanKey{}).(*traces.Span)
	if sp == nil {
		return
	}

	if host, port := peerHostPort(ctx); host != "" {
		if h.server {
			sp.SetAttrs(traces.String(attrNetworkPeerAddress, host))
			if port > 0 {
				sp.SetAttrs(traces.Int(attrNetworkPeerPort, port))
			}
		} else {
			sp.SetAttrs(traces.String(attrServerAddress, host))
			if port > 0 {
				sp.SetAttrs(traces.Int(attrServerPort, port))
			}
		}
	}

	st := status.Convert(end.Error)
	code := st.Code()
	codeName := grpcStatusCodeName(code)
	sp.SetAttrs(traces.String(attrRPCResponseStatusCode, codeName))
	if isError(code, h.server) {
		sp.SetAttrs(traces.String(attrErrorType, codeName))
		sp.SetError(end.Error)
	}
	sp.End(ctx)
}

func peerHostPort(ctx context.Context) (string, int) {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return "", 0
	}
	host, portStr, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return "", 0
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return host, 0
	}
	return host, port
}

// TagConn implements the [stats.Handler] interface.
func (h *Handler) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

// HandleConn implements the [stats.Handler] interface.
func (h *Handler) HandleConn(context.Context, stats.ConnStats) {}
