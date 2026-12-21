package grpctraces

import (
	"context"
	"net"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/semconv"
	"go.pact.im/x/traces/internal/spanctx"
	"go.pact.im/x/traces/tracecontext"
)

const scopeName = "go.pact.im/x/traces/grpctraces"

// ExtractTraceContext extracts a W3C Trace Context [traces.SpanRef] from
// incoming gRPC metadata in ctx. It returns the zero [traces.SpanRef] if ctx
// carries no valid traceparent header. ctx must be non-nil.
func ExtractTraceContext(ctx context.Context) traces.SpanRef {
	return tracecontext.Extract(ctx, metadata.ValueFromIncomingContext)
}

// InjectTraceContext injects ref as W3C Trace Context headers into outgoing
// gRPC metadata in ctx, replacing any prior traceparent or tracestate values
// without modifying other outgoing metadata headers. When ref.TraceState is
// empty, any existing outgoing tracestate header is removed. It returns ctx
// unchanged if ref is invalid.
func InjectTraceContext(ctx context.Context, ref traces.SpanRef) context.Context {
	if !ref.IsValid() {
		return ctx
	}
	if len(metadata.ValueFromOutgoingContext(ctx, tracecontext.ParentHeader)) == 0 &&
		len(metadata.ValueFromOutgoingContext(ctx, tracecontext.StateHeader)) == 0 {
		tp := tracecontext.FormatParent(ref)
		if ref.TraceState.IsEmpty() {
			return metadata.AppendToOutgoingContext(ctx, tracecontext.ParentHeader, tp)
		}
		return metadata.AppendToOutgoingContext(ctx,
			tracecontext.ParentHeader, tp,
			tracecontext.StateHeader, ref.TraceState.String(),
		)
	}
	md, _ := metadata.FromOutgoingContext(ctx)
	tracecontext.InjectLower(ref, md)
	return metadata.NewOutgoingContext(ctx, md)
}

type (
	// Single-pointer key structs box into any without heap allocations and
	// isolate spans per handler instance so distinct ServerHandler or
	// ClientHandler instances never observe or end each other's spans.
	serverSpanKey struct{ h *ServerHandler }
	clientSpanKey struct{ h *ClientHandler }
	connPeerKey   struct{ h *ServerHandler }
)

type connPeer struct {
	host string
	port int
}

func endRPCSpan(ctx context.Context, sp *traces.Span, err error, isErr func(codes.Code) bool) {
	code := status.Code(err)
	codeName := grpcStatusCodeName(code)
	if isErr(code) {
		sp.SetAttrs(
			traces.String(semconv.AttrRPCResponseStatusCode, codeName),
			traces.String(semconv.AttrErrorType, codeName),
		)
		sp.SetError(err)
	} else {
		sp.SetAttrs(traces.String(semconv.AttrRPCResponseStatusCode, codeName))
	}
	sp.End(ctx)
}

func isClientError(code codes.Code) bool {
	return code != codes.OK
}

func initRPCSpan(
	ctx context.Context,
	s *traces.SpanInit,
	info *stats.RPCTagInfo,
	spanName func(context.Context, *stats.RPCTagInfo) string,
	spanInit func(context.Context, *stats.RPCTagInfo, *traces.SpanInit),
	peerHost string,
	peerPort int,
) {
	var fullMethod string
	if info != nil {
		fullMethod = info.FullMethodName
	}
	method := strings.TrimPrefix(fullMethod, "/")
	name := method
	if method == "" {
		method = semconv.ValueOther
		name = semconv.RPCSystemGRPC
	}
	if spanName != nil {
		if n := spanName(ctx, info); n != "" {
			name = n
		}
	}
	s.SetName(name)
	var buf [4]traces.Attr
	attrs := append(buf[:0],
		traces.String(semconv.AttrRPCSystemName, semconv.RPCSystemGRPC),
		traces.String(semconv.AttrRPCMethod, method),
	)
	if peerHost != "" {
		attrs = append(attrs, traces.String(semconv.AttrNetworkPeerAddress, peerHost))
		if peerPort > 0 {
			attrs = append(attrs, traces.Int(semconv.AttrNetworkPeerPort, peerPort))
		}
	}
	s.SetAttrs(attrs...)
	if spanInit != nil {
		spanInit(ctx, info, s)
	}
}

// ServerHandler implements [stats.Handler] for tracing incoming gRPC RPCs.
// Construct one with [NewServerHandler]; it is immutable and safe for
// concurrent use.
//
// Incoming metadata is ignored by default; call [ServerHandler.WithExtract] to
// opt in. Only server-side gRPC fault codes (UNKNOWN, DEADLINE_EXCEEDED,
// UNIMPLEMENTED, INTERNAL, UNAVAILABLE, DATA_LOSS) are marked as span errors.
type ServerHandler struct {
	tracer   *traces.Tracer
	filter   func(ctx context.Context, info *stats.RPCTagInfo) bool
	extract  func(context.Context) traces.SpanRef
	spanName func(ctx context.Context, info *stats.RPCTagInfo) string
	spanInit func(ctx context.Context, info *stats.RPCTagInfo, s *traces.SpanInit)
}

var _ stats.Handler = (*ServerHandler)(nil)

// NewServerHandler returns a new [ServerHandler] instance for tracing incoming
// gRPC RPCs. Incoming metadata is ignored by default; call
// [ServerHandler.WithExtract] to opt in to trace context extraction. It panics
// if tr is nil.
func NewServerHandler(tr *traces.Tracer) *ServerHandler {
	if tr == nil {
		panic("grpctraces: nil Tracer")
	}
	return &ServerHandler{
		tracer: tr.WithScope(traces.Scope{Name: scopeName, SchemaURL: semconv.SchemaURL}),
	}
}

// WithFilter returns a [ServerHandler] that only traces RPCs for which f
// returns true. Filtered-out RPCs do not create spans or invoke
// [ServerHandler.WithExtract]. If f is nil, all RPCs are traced.
func (h *ServerHandler) WithFilter(
	f func(ctx context.Context, info *stats.RPCTagInfo) bool,
) *ServerHandler {
	c := *h
	c.filter = f
	return &c
}

// WithExtract returns a [ServerHandler] using f to extract the parent
// [traces.SpanRef] from the incoming RPC context (for example
// [ExtractTraceContext]). If f is nil, incoming metadata is ignored.
func (h *ServerHandler) WithExtract(
	f func(context.Context) traces.SpanRef,
) *ServerHandler {
	c := *h
	c.extract = f
	return &c
}

// WithSpanName returns a [ServerHandler] using f to compute the span name from
// the RPC tag info. If f is nil or returns "", the default rpc.method (or
// "grpc") is used.
func (h *ServerHandler) WithSpanName(
	f func(ctx context.Context, info *stats.RPCTagInfo) string,
) *ServerHandler {
	c := *h
	c.spanName = f
	return &c
}

// WithSpanInit returns a [ServerHandler] calling f during span initialization
// when needed for sampling or recording, after default start attributes are
// set.
func (h *ServerHandler) WithSpanInit(
	f func(ctx context.Context, info *stats.RPCTagInfo, s *traces.SpanInit),
) *ServerHandler {
	c := *h
	c.spanInit = f
	return &c
}

// TagRPC implements the [stats.Handler] interface.
func (h *ServerHandler) TagRPC(ctx context.Context, info *stats.RPCTagInfo) context.Context {
	if h.filter != nil && !h.filter(ctx, info) {
		return ctx
	}
	if h.tracer.Handler() == traces.DiscardHandler() {
		if h.extract != nil {
			if parent := h.extract(ctx); parent.IsValid() && parent != traces.FromContext(ctx) {
				return traces.NewContext(ctx, parent)
			}
		}
		return ctx
	}

	var parent traces.SpanRef
	if h.extract != nil {
		parent = h.extract(ctx)
	}
	sp := h.tracer.StartFunc(ctx, parent, traces.SpanKindServer, func(s *traces.SpanInit) {
		peerHost, peerPort := h.peerHostPort(ctx)
		initRPCSpan(ctx, s, info, h.spanName, h.spanInit, peerHost, peerPort)
	})
	if sp.IsRecording() {
		return spanctx.WithSpan(ctx, serverSpanKey{h: h}, sp)
	}
	if ref := sp.Ref(); ref.IsValid() && ref != traces.FromContext(ctx) {
		return traces.NewContext(ctx, ref)
	}
	return ctx
}

// HandleRPC implements the [stats.Handler] interface, finishing the span on
// [stats.End].
func (h *ServerHandler) HandleRPC(ctx context.Context, s stats.RPCStats) {
	end, ok := s.(*stats.End)
	if !ok || end == nil {
		return
	}
	sp, ok := spanctx.Span[*traces.Span](ctx, serverSpanKey{h: h})
	if !ok || sp == nil {
		return
	}
	endRPCSpan(ctx, sp, end.Error, isServerError)
}

func (h *ServerHandler) peerHostPort(ctx context.Context) (string, int) {
	if cp, ok := ctx.Value(connPeerKey{h: h}).(*connPeer); ok {
		return cp.host, cp.port
	}
	p, ok := peer.FromContext(ctx)
	if !ok || p == nil || p.Addr == nil {
		return "", 0
	}
	return splitNetAddr(p.Addr)
}

// TagConn implements the [stats.Handler] interface.
func (h *ServerHandler) TagConn(ctx context.Context, info *stats.ConnTagInfo) context.Context {
	if h.tracer.Handler() == traces.DiscardHandler() || info == nil || info.RemoteAddr == nil {
		return ctx
	}
	host, port := splitNetAddr(info.RemoteAddr)
	if host == "" {
		return ctx
	}
	return context.WithValue(ctx, connPeerKey{h: h}, &connPeer{
		host: host,
		port: port,
	})
}

// HandleConn implements the [stats.Handler] interface.
func (h *ServerHandler) HandleConn(context.Context, stats.ConnStats) {}

// ClientHandler implements [stats.Handler] for tracing outgoing gRPC RPCs.
// Construct one with [NewClientHandler]; it is immutable and safe for
// concurrent use.
//
// Outgoing metadata is not modified by default; call [ClientHandler.WithInject]
// to opt in. Any non-OK gRPC status code is marked as a span error.
type ClientHandler struct {
	tracer   *traces.Tracer
	filter   func(ctx context.Context, info *stats.RPCTagInfo) bool
	inject   func(context.Context, traces.SpanRef) context.Context
	spanName func(ctx context.Context, info *stats.RPCTagInfo) string
	spanInit func(ctx context.Context, info *stats.RPCTagInfo, s *traces.SpanInit)
}

var _ stats.Handler = (*ClientHandler)(nil)

// NewClientHandler returns a new [ClientHandler] instance for tracing outgoing
// gRPC RPCs. Outgoing metadata is not modified by default; call
// [ClientHandler.WithInject] to opt in to trace context injection. It panics if
// tr is nil.
func NewClientHandler(tr *traces.Tracer) *ClientHandler {
	if tr == nil {
		panic("grpctraces: nil Tracer")
	}
	return &ClientHandler{
		tracer: tr.WithScope(traces.Scope{Name: scopeName, SchemaURL: semconv.SchemaURL}),
	}
}

// WithFilter returns a [ClientHandler] that only traces RPCs for which f
// returns true. Filtered-out RPCs do not create spans or inject trace metadata.
// If f is nil, all RPCs are traced.
func (h *ClientHandler) WithFilter(
	f func(ctx context.Context, info *stats.RPCTagInfo) bool,
) *ClientHandler {
	c := *h
	c.filter = f
	return &c
}

// WithInject returns a [ClientHandler] using f to inject [traces.SpanRef] into
// the outgoing RPC context (for example [InjectTraceContext]). If f is nil, no
// trace metadata is injected. Returning nil keeps ctx unchanged.
func (h *ClientHandler) WithInject(
	f func(context.Context, traces.SpanRef) context.Context,
) *ClientHandler {
	c := *h
	c.inject = f
	return &c
}

// WithSpanName returns a [ClientHandler] using f to compute the span name from
// the RPC tag info. If f is nil or returns "", the default rpc.method (or
// "grpc") is used.
func (h *ClientHandler) WithSpanName(
	f func(ctx context.Context, info *stats.RPCTagInfo) string,
) *ClientHandler {
	c := *h
	c.spanName = f
	return &c
}

// WithSpanInit returns a [ClientHandler] calling f during span initialization
// when needed for sampling or recording, after default start attributes are
// set.
func (h *ClientHandler) WithSpanInit(
	f func(ctx context.Context, info *stats.RPCTagInfo, s *traces.SpanInit),
) *ClientHandler {
	c := *h
	c.spanInit = f
	return &c
}

// TagRPC implements the [stats.Handler] interface.
func (h *ClientHandler) TagRPC(ctx context.Context, info *stats.RPCTagInfo) context.Context {
	if h.filter != nil && !h.filter(ctx, info) {
		return ctx
	}
	if h.tracer.Handler() == traces.DiscardHandler() {
		if h.inject != nil {
			if parent := traces.FromContext(ctx); parent.IsValid() {
				if out := h.inject(ctx, parent); out != nil {
					ctx = out
				}
			}
		}
		return ctx
	}

	parent := traces.FromContext(ctx)
	sp := h.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		initRPCSpan(ctx, s, info, h.spanName, h.spanInit, "", 0)
	})
	ref := sp.Ref()
	if h.inject != nil && ref.IsValid() {
		if out := h.inject(ctx, ref); out != nil {
			ctx = out
		}
	}
	if sp.IsRecording() {
		return spanctx.WithSpan(ctx, clientSpanKey{h: h}, sp)
	}
	if ref != parent {
		ctx = traces.NewContext(ctx, ref)
	}
	return ctx
}

// HandleRPC implements the [stats.Handler] interface, recording server address
// attributes on [stats.OutHeader] and finishing the span on [stats.End].
func (h *ClientHandler) HandleRPC(ctx context.Context, s stats.RPCStats) {
	switch st := s.(type) {
	case *stats.OutHeader:
		if st == nil {
			return
		}
		sp, ok := spanctx.Span[*traces.Span](ctx, clientSpanKey{h: h})
		if !ok || sp == nil {
			return
		}
		host, port := clientServerHostPort(st.Authority, st.RemoteAddr)
		if host == "" {
			return
		}
		if port > 0 {
			sp.SetAttrs(
				traces.String(semconv.AttrServerAddress, host),
				traces.Int(semconv.AttrServerPort, port),
			)
		} else {
			sp.SetAttrs(traces.String(semconv.AttrServerAddress, host))
		}
	case *stats.End:
		if st == nil {
			return
		}
		sp, ok := spanctx.Span[*traces.Span](ctx, clientSpanKey{h: h})
		if !ok || sp == nil {
			return
		}
		endRPCSpan(ctx, sp, st.Error, isClientError)
	}
}

// TagConn implements the [stats.Handler] interface.
func (h *ClientHandler) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

// HandleConn implements the [stats.Handler] interface.
func (h *ClientHandler) HandleConn(context.Context, stats.ConnStats) {}

func clientServerHostPort(authority string, remoteAddr net.Addr) (string, int) {
	host, port := semconv.SplitHostPort(authority)
	if host == "" && remoteAddr != nil {
		return splitNetAddr(remoteAddr)
	}
	if port == 0 && remoteAddr != nil {
		port = netAddrPort(remoteAddr)
	}
	return host, port
}

func netAddrPort(addr net.Addr) int {
	if tcpAddr, ok := addr.(*net.TCPAddr); ok && tcpAddr != nil {
		return max(tcpAddr.Port, 0)
	}
	_, port := splitNetAddr(addr)
	return port
}

func splitNetAddr(addr net.Addr) (string, int) {
	switch a := addr.(type) {
	case *net.TCPAddr:
		if a == nil || len(a.IP) == 0 {
			return "", 0
		}
		return a.IP.String(), max(a.Port, 0)
	case *net.UnixAddr:
		return "", 0
	}
	raw := addr.String()
	// Non-host:port addresses (such as pipe names) return (raw, 0) from
	// SplitHostPort and are omitted rather than recorded as a TCP peer.
	host, port := semconv.SplitHostPort(raw)
	if port == 0 && host == raw {
		return "", 0
	}
	return host, port
}
