package grpctraces_test

import (
	"context"
	"errors"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/grpctraces"
	"go.pact.im/x/traces/tracecontext"
	"go.pact.im/x/traces/tracestest"
)

func TestNilTracerPanics(t *testing.T) {
	t.Run("NewServerHandler", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil Tracer")
			}
		}()
		grpctraces.NewServerHandler(nil)
	})

	t.Run("NewClientHandler", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil Tracer")
			}
		}()
		grpctraces.NewClientHandler(nil)
	})
}

func TestHandler_StatusClassification(t *testing.T) {
	tests := []struct {
		name        string
		code        codes.Code
		wantCodeStr string
		serverErr   bool
		clientErr   bool
	}{
		{name: "OK", code: codes.OK, wantCodeStr: "OK", serverErr: false, clientErr: false},
		{name: "NotFound", code: codes.NotFound, wantCodeStr: "NOT_FOUND", serverErr: false, clientErr: true},
		{name: "InvalidArgument", code: codes.InvalidArgument, wantCodeStr: "INVALID_ARGUMENT", serverErr: false, clientErr: true},
		{name: "DeadlineExceeded", code: codes.DeadlineExceeded, wantCodeStr: "DEADLINE_EXCEEDED", serverErr: true, clientErr: true},
		{name: "Internal", code: codes.Internal, wantCodeStr: "INTERNAL", serverErr: true, clientErr: true},
		{name: "Unavailable", code: codes.Unavailable, wantCodeStr: "UNAVAILABLE", serverErr: true, clientErr: true},
		{name: "Canceled", code: codes.Canceled, wantCodeStr: "CANCELLED", serverErr: false, clientErr: true}, //nolint:misspell // Canonical gRPC status code name is CANCELLED.
		{name: "Unknown", code: codes.Unknown, wantCodeStr: "UNKNOWN", serverErr: true, clientErr: true},
		{name: "AlreadyExists", code: codes.AlreadyExists, wantCodeStr: "ALREADY_EXISTS", serverErr: false, clientErr: true},
		{name: "PermissionDenied", code: codes.PermissionDenied, wantCodeStr: "PERMISSION_DENIED", serverErr: false, clientErr: true},
		{name: "ResourceExhausted", code: codes.ResourceExhausted, wantCodeStr: "RESOURCE_EXHAUSTED", serverErr: false, clientErr: true},
		{name: "FailedPrecondition", code: codes.FailedPrecondition, wantCodeStr: "FAILED_PRECONDITION", serverErr: false, clientErr: true},
		{name: "Aborted", code: codes.Aborted, wantCodeStr: "ABORTED", serverErr: false, clientErr: true},
		{name: "OutOfRange", code: codes.OutOfRange, wantCodeStr: "OUT_OF_RANGE", serverErr: false, clientErr: true},
		{name: "Unimplemented", code: codes.Unimplemented, wantCodeStr: "UNIMPLEMENTED", serverErr: true, clientErr: true},
		{name: "DataLoss", code: codes.DataLoss, wantCodeStr: "DATA_LOSS", serverErr: true, clientErr: true},
		{name: "Unauthenticated", code: codes.Unauthenticated, wantCodeStr: "UNAUTHENTICATED", serverErr: false, clientErr: true},
		{name: "UnknownNumeric99", code: codes.Code(99), wantCodeStr: "99", serverErr: false, clientErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			tr := traces.New(rec)

			client := grpctraces.NewClientHandler(tr).WithInject(grpctraces.InjectTraceContext)
			server := grpctraces.NewServerHandler(tr).WithExtract(grpctraces.ExtractTraceContext)

			ctx := t.Context()
			root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "root")

			info := &stats.RPCTagInfo{FullMethodName: "/pkg.EchoService/Echo"}
			cctx := client.TagRPC(traces.NewContext(ctx, root.Ref()), info)
			if cref := traces.FromContext(cctx); !cref.IsValid() || cref == root.Ref() {
				t.Fatalf("client TagRPC should propagate client SpanRef in ctx, got %+v", cref)
			}

			outMD, ok := metadata.FromOutgoingContext(cctx)
			if !ok {
				t.Fatal("missing outgoing metadata")
			}
			sctx := server.TagRPC(metadata.NewIncomingContext(ctx, outMD), info)

			var rpcErr error
			if tt.code != codes.OK {
				rpcErr = status.Error(tt.code, "boom")
			}
			server.HandleRPC(sctx, &stats.End{Error: rpcErr})
			client.HandleRPC(cctx, &stats.End{Client: true, Error: rpcErr})
			root.End(ctx)

			recs := rec.Records()
			if len(recs) != 3 {
				t.Fatalf("got %d spans, want 3", len(recs))
			}
			serverRec, clientRec, rootRec := recs[0], recs[1], recs[2]
			if !tracestest.IsChild(rootRec, clientRec) || !tracestest.IsChild(clientRec, serverRec) {
				t.Fatalf("broken span tree")
			}
			if v, _ := tracestest.Attr(serverRec, "rpc.system.name"); v != "grpc" {
				t.Errorf("rpc.system.name = %v", v)
			}
			if v, _ := tracestest.Attr(serverRec, "rpc.response.status_code"); v != tt.wantCodeStr {
				t.Errorf("rpc.response.status_code = %v, want %q", v, tt.wantCodeStr)
			}
			if (serverRec.Err != nil) != tt.serverErr {
				t.Errorf("server err = %v, wantErr = %v", serverRec.Err, tt.serverErr)
			}
			if (clientRec.Err != nil) != tt.clientErr {
				t.Errorf("client err = %v, wantErr = %v", clientRec.Err, tt.clientErr)
			}
			if _, ok := tracestest.Attr(serverRec, "error.type"); ok != tt.serverErr {
				t.Errorf("server error.type present = %v, want %v", ok, tt.serverErr)
			}
			if _, ok := tracestest.Attr(clientRec, "error.type"); ok != tt.clientErr {
				t.Errorf("client error.type present = %v, want %v", ok, tt.clientErr)
			}
		})
	}
}

func TestServerHandler_FilterAndPeer(t *testing.T) {
	rec := &tracestest.Recorder{}
	server := grpctraces.NewServerHandler(traces.New(rec)).
		WithFilter(func(_ context.Context, info *stats.RPCTagInfo) bool {
			return info.FullMethodName != "/grpc.health.v1.Health/Check"
		})

	healthInfo := &stats.RPCTagInfo{FullMethodName: "/grpc.health.v1.Health/Check"}
	hctx := server.TagRPC(t.Context(), healthInfo)
	server.HandleRPC(hctx, &stats.End{})
	if len(rec.Records()) != 0 {
		t.Fatalf("expected filtered RPC to produce no spans, got %+v", rec.Records())
	}

	pctx := peer.NewContext(t.Context(), &peer.Peer{
		Addr: &net.TCPAddr{IP: net.ParseIP("2001:db8::10"), Port: 45678},
	})
	info := &stats.RPCTagInfo{FullMethodName: "/pkg.EchoService/Echo"}
	sctx := server.TagRPC(pctx, info)
	server.HandleRPC(sctx, &stats.End{})

	recs := rec.Records()
	if len(recs) != 1 {
		t.Fatalf("expected 1 span, got %d", len(recs))
	}
	if v, _ := tracestest.Attr(recs[0], "network.peer.address"); v != "2001:db8::10" {
		t.Errorf("network.peer.address = %v", v)
	}
	if v, _ := tracestest.Attr(recs[0], "network.peer.port"); v != int64(45678) {
		t.Errorf("network.peer.port = %v", v)
	}
}

func TestHandler_CustomSpanNameAttrsAndEmptyMethod(t *testing.T) {
	rec := &tracestest.Recorder{}
	server := grpctraces.NewServerHandler(traces.New(rec)).
		WithSpanName(func(_ context.Context, info *stats.RPCTagInfo) string {
			return "rpc:" + info.FullMethodName
		}).
		WithSpanInit(func(_ context.Context, _ *stats.RPCTagInfo, s *traces.SpanInit) {
			s.SetAttrs(traces.String("custom", "yes"))
		})

	sctx := server.TagRPC(t.Context(), &stats.RPCTagInfo{FullMethodName: ""})
	server.HandleRPC(sctx, &stats.InHeader{})
	server.HandleRPC(sctx, &stats.End{Error: errors.New("plain error")})

	sp := rec.Records()[0]
	if sp.Name != "rpc:" {
		t.Fatalf("name = %q, want rpc:", sp.Name)
	}
	if v, _ := tracestest.Attr(sp, "rpc.method"); v != "_OTHER" {
		t.Errorf("rpc.method = %v, want _OTHER", v)
	}
	if v, _ := tracestest.Attr(sp, "custom"); v != "yes" {
		t.Errorf("custom = %v, want yes", v)
	}
	if sp.Err == nil {
		t.Error("expected plain error to mark server span error as UNKNOWN")
	}
	if v, _ := tracestest.Attr(sp, "rpc.response.status_code"); v != "UNKNOWN" {
		t.Errorf("rpc.response.status_code = %v, want UNKNOWN", v)
	}
}

func TestClientHandler_OutHeaderAndMetadataReplacement(t *testing.T) {
	rec := &tracestest.Recorder{}
	client := grpctraces.NewClientHandler(traces.New(rec)).
		WithInject(grpctraces.InjectTraceContext).
		WithSpanName(func(context.Context, *stats.RPCTagInfo) string { return "" }).
		WithSpanInit(func(_ context.Context, _ *stats.RPCTagInfo, s *traces.SpanInit) {
			s.SetAttrs(traces.String("k", "v"))
		})

	// Pre-populate outgoing metadata with stale traceparent and tracestate.
	ctx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs(
		tracecontext.ParentHeader, "00-11111111111111111111111111111111-1111111111111111-01",
		tracecontext.StateHeader, "stale=1",
		"x-keep", "1",
	))
	cctx := client.TagRPC(ctx, &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/Call"})
	md, _ := metadata.FromOutgoingContext(cctx)
	if got := md.Get(tracecontext.ParentHeader); len(got) != 1 {
		t.Fatalf("expected 1 traceparent header, got %v", got)
	}
	if got := md.Get(tracecontext.StateHeader); len(got) != 0 {
		t.Fatalf("expected stale tracestate cleared, got %v", got)
	}
	if got := md.Get("x-keep"); len(got) != 1 || got[0] != "1" {
		t.Fatalf("existing metadata lost: %v", got)
	}
	client.HandleRPC(cctx, &stats.OutHeader{
		Client:     true,
		Authority:  "api.example.com:9090",
		RemoteAddr: &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 9090},
	})
	client.HandleRPC(cctx, &stats.End{Client: true})

	sp := rec.Records()[0]
	if sp.Name != "pkg.Svc/Call" {
		t.Errorf("name = %q, want default fallback pkg.Svc/Call", sp.Name)
	}
	if v, _ := tracestest.Attr(sp, "server.address"); v != "api.example.com" {
		t.Errorf("server.address = %v, want api.example.com", v)
	}
	if v, _ := tracestest.Attr(sp, "server.port"); v != int64(9090) {
		t.Errorf("server.port = %v, want 9090", v)
	}

	// Verify wrapped context + bracketed IPv6 Authority without port falling back to RemoteAddr port.
	cctx2 := client.TagRPC(ctx, &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/CallWrapped"})
	type extraKey struct{}
	wrapped := context.WithValue(cctx2, extraKey{}, "v")
	if !traces.FromContext(wrapped).IsValid() {
		t.Fatal("FromContext(wrapped) returned invalid SpanRef")
	}
	client.HandleRPC(wrapped, &stats.OutHeader{
		Client:     true,
		Authority:  "[2001:db8::5]",
		RemoteAddr: &net.TCPAddr{IP: net.ParseIP("2001:db8::5"), Port: 443},
	})
	client.HandleRPC(wrapped, &stats.End{Client: true})
	recs := rec.Records()
	if len(recs) != 2 {
		t.Fatalf("len(Records) = %d, want 2", len(recs))
	}
	if v, _ := tracestest.Attr(recs[1], "server.address"); v != "2001:db8::5" {
		t.Errorf("server.address = %v, want 2001:db8::5", v)
	}
	if v, _ := tracestest.Attr(recs[1], "server.port"); v != int64(443) {
		t.Errorf("server.port = %v, want 443", v)
	}
}

func TestServerToClientSpanIsolation(t *testing.T) {
	// Regression test: when a gRPC server invokes a downstream gRPC client whose
	// RPC is filtered out, unsampled, or discarded, client.HandleRPC must NOT
	// observe or end the enclosing server span, and must NOT leak the incoming
	// server peer as the downstream client's server.address.
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	srv := grpctraces.NewServerHandler(tr)
	connCtx := srv.TagConn(t.Context(), &stats.ConnTagInfo{
		RemoteAddr: &net.TCPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 54321},
	})
	sctx := srv.TagRPC(connCtx, &stats.RPCTagInfo{FullMethodName: "/pkg.Front/Handle"})

	// 1. Filtered client call.
	filteredCli := grpctraces.NewClientHandler(tr).WithFilter(func(context.Context, *stats.RPCTagInfo) bool {
		return false
	})
	fctx := filteredCli.TagRPC(sctx, &stats.RPCTagInfo{FullMethodName: "/pkg.Back/Skipped"})
	filteredCli.HandleRPC(fctx, &stats.End{Client: true, Error: status.Error(codes.Unavailable, "down")})

	// 2. Unsampled client call.
	unsampledCli := grpctraces.NewClientHandler(tr.WithSampler(traces.NeverSample()))
	uctx := unsampledCli.TagRPC(sctx, &stats.RPCTagInfo{FullMethodName: "/pkg.Back/Unsampled"})
	unsampledCli.HandleRPC(uctx, &stats.End{Client: true, Error: status.Error(codes.Internal, "fail")})

	// 3. Discarded client call.
	discardCli := grpctraces.NewClientHandler(traces.New(traces.DiscardHandler()))
	dctx := discardCli.TagRPC(sctx, &stats.RPCTagInfo{FullMethodName: "/pkg.Back/Discarded"})
	discardCli.HandleRPC(dctx, &stats.End{Client: true, Error: status.Error(codes.DeadlineExceeded, "slow")})

	// Server span must still be open (0 records finished so far).
	if len(rec.Records()) != 0 {
		t.Fatalf("downstream client prematurely ended server span: %+v", rec.Records())
	}

	// 4. Live client call without OutHeader must NOT pick up the incoming server's peer!
	liveCli := grpctraces.NewClientHandler(tr)
	lctx := liveCli.TagRPC(sctx, &stats.RPCTagInfo{FullMethodName: "/pkg.Back/Live"})
	liveCli.HandleRPC(lctx, &stats.End{Client: true})

	// Now finish the outer server RPC cleanly with OK.
	srv.HandleRPC(sctx, &stats.End{})

	recs := rec.Records()
	if len(recs) != 2 {
		t.Fatalf("got %d records, want 2 (live client + server)", len(recs))
	}
	clientRec, serverRec := recs[0], recs[1]
	if _, ok := tracestest.Attr(clientRec, "server.address"); ok {
		t.Fatalf("client span leaked incoming server peer as server.address: %+v", clientRec.Attrs)
	}
	if serverRec.Err != nil {
		t.Fatalf("server span corrupted with client error: %v", serverRec.Err)
	}
	if v, _ := tracestest.Attr(serverRec, "rpc.response.status_code"); v != "OK" {
		t.Fatalf("server status = %v, want OK", v)
	}
}

func TestHandler_DiscardAndUnsampledFastPaths(t *testing.T) {
	parent := traces.SpanRef{
		TraceID: traces.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:  traces.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		Sampled: true,
	}
	info := &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/Call"}

	t.Run("server discard with extract preserves parent when header present and existing ctx when absent", func(t *testing.T) {
		var initCalled bool
		h := grpctraces.NewServerHandler(traces.New(traces.DiscardHandler())).
			WithExtract(grpctraces.ExtractTraceContext).
			WithSpanInit(func(context.Context, *stats.RPCTagInfo, *traces.SpanInit) {
				initCalled = true
			})
		md := metadata.Pairs("traceparent", tracecontext.FormatParent(parent))
		ctx := metadata.NewIncomingContext(t.Context(), md)
		ctx = h.TagRPC(ctx, info)
		if initCalled {
			t.Fatal("WithSpanInit should not be called on DiscardHandler")
		}
		got := traces.FromContext(ctx)
		if got.TraceID != parent.TraceID || got.SpanID != parent.SpanID || !got.Remote {
			t.Fatalf("propagated ref = %+v, want remote %+v", got, parent)
		}
		h.HandleRPC(ctx, &stats.End{})

		// TagConn skips work on DiscardHandler.
		base := t.Context()
		if connCtx := h.TagConn(base, &stats.ConnTagInfo{RemoteAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}}); connCtx != base {
			t.Fatal("DiscardHandler TagConn should return ctx unchanged")
		}

		// Missing incoming header on DiscardHandler must not clobber an existing SpanRef in ctx.
		existingCtx := traces.NewContext(t.Context(), parent)
		afterCtx := h.TagRPC(existingCtx, info)
		if traces.FromContext(afterCtx) != parent {
			t.Fatalf("DiscardHandler clobbered existing SpanRef: got %+v", traces.FromContext(afterCtx))
		}
	})

	t.Run("server unsampled propagates new unsampled ref and preserves existing unsampled parent", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		srv := grpctraces.NewServerHandler(traces.New(rec).WithSampler(traces.NeverSample()))
		uctx := srv.TagRPC(t.Context(), info)
		if ref := traces.FromContext(uctx); !ref.IsValid() || ref.Sampled {
			t.Fatalf("unsampled server ref = %+v, want valid unsampled", ref)
		}
		srv.HandleRPC(uctx, &stats.End{})

		// ParentBased with an unsampled local parent already in ctx returns ctx unchanged.
		unsampledParent := traces.SpanRef{TraceID: parent.TraceID, SpanID: parent.SpanID, Sampled: false}
		pbSrv := grpctraces.NewServerHandler(traces.New(rec).WithSampler(traces.ParentBased(traces.AlwaysSample()))).
			WithExtract(func(context.Context) traces.SpanRef { return unsampledParent })
		base := traces.NewContext(t.Context(), unsampledParent)
		if got := pbSrv.TagRPC(base, info); got != base {
			t.Fatal("expected TagRPC to return ctx unchanged when ref matches existing ctx SpanRef")
		}
		if len(rec.Records()) != 0 {
			t.Fatalf("expected 0 records, got %d", len(rec.Records()))
		}
	})

	t.Run("client discard with inject", func(t *testing.T) {
		h := grpctraces.NewClientHandler(traces.New(traces.DiscardHandler())).
			WithInject(grpctraces.InjectTraceContext)
		ctx := traces.NewContext(t.Context(), parent)
		ctx = h.TagRPC(ctx, info)
		md, _ := metadata.FromOutgoingContext(ctx)
		if got := md.Get("traceparent"); len(got) != 1 || got[0] != tracecontext.FormatParent(parent) {
			t.Fatalf("injected traceparent = %v", got)
		}
		h.HandleRPC(ctx, &stats.End{Client: true})
	})

	t.Run("unsampled skips HandleRPC work", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		tr := traces.New(rec).WithSampler(traces.NeverSample())
		h := grpctraces.NewClientHandler(tr).WithInject(grpctraces.InjectTraceContext)
		ctx := h.TagRPC(t.Context(), info)
		md, _ := metadata.FromOutgoingContext(ctx)
		if len(md.Get("traceparent")) != 1 {
			t.Fatalf("expected unsampled traceparent to be injected, got %v", md)
		}
		h.HandleRPC(ctx, &stats.OutHeader{Client: true, Authority: "example.com:443"})
		h.HandleRPC(ctx, &stats.End{Client: true})
		if len(rec.Records()) != 0 {
			t.Fatalf("expected 0 records, got %d", len(rec.Records()))
		}
	})

	t.Run("TagConn caches server peer host and port", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		tr := traces.New(rec)
		srv := grpctraces.NewServerHandler(tr)
		cli := grpctraces.NewClientHandler(tr)

		base := t.Context()
		if got := cli.TagConn(base, &stats.ConnTagInfo{RemoteAddr: &net.TCPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 80}}); got != base {
			t.Fatal("client TagConn should return ctx unchanged")
		}
		if got := srv.TagConn(base, nil); got != base {
			t.Fatal("server TagConn(nil) should return ctx unchanged")
		}
		if got := srv.TagConn(base, &stats.ConnTagInfo{}); got != base {
			t.Fatal("server TagConn(nil RemoteAddr) should return ctx unchanged")
		}
		if got := srv.TagConn(base, &stats.ConnTagInfo{RemoteAddr: &net.TCPAddr{}}); got != base {
			t.Fatal("server TagConn(empty IP) should return ctx unchanged")
		}

		connCtx := srv.TagConn(base, &stats.ConnTagInfo{
			RemoteAddr: &net.TCPAddr{IP: net.IPv4(10, 20, 30, 40), Port: 54321},
		})
		rpcCtx := srv.TagRPC(connCtx, info)
		srv.HandleRPC(rpcCtx, &stats.End{})
		recs := rec.Records()
		if len(recs) != 1 {
			t.Fatalf("got %d records, want 1", len(recs))
		}
		if addr, _ := tracestest.Attr(recs[0], "network.peer.address"); addr != "10.20.30.40" {
			t.Fatalf("network.peer.address = %v, want 10.20.30.40", addr)
		}
		if port, _ := tracestest.Attr(recs[0], "network.peer.port"); port != int64(54321) {
			t.Fatalf("network.peer.port = %v, want 54321", port)
		}
	})
}

type rawCodec struct{}

func (rawCodec) Marshal(v any) ([]byte, error) { return *v.(*[]byte), nil }
func (rawCodec) Unmarshal(b []byte, v any) error {
	*v.(*[]byte) = append([]byte(nil), b...)
	return nil
}
func (rawCodec) Name() string { return "raw" }

type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	addr   net.Addr
}

func newPipeListener(addr net.Addr) *pipeListener {
	return &pipeListener{
		conns:  make(chan net.Conn, 1),
		closed: make(chan struct{}),
		addr:   addr,
	}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func (l *pipeListener) Addr() net.Addr { return l.addr }

type addrConn struct {
	net.Conn
	local, remote net.Addr
}

func (c addrConn) LocalAddr() net.Addr  { return c.local }
func (c addrConn) RemoteAddr() net.Addr { return c.remote }

func (l *pipeListener) dial(ctx context.Context, _ string) (net.Conn, error) {
	c1, c2 := net.Pipe()
	clientAddr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2), Port: 50001}
	select {
	case l.conns <- addrConn{Conn: c2, local: l.addr, remote: clientAddr}:
		return addrConn{Conn: c1, local: clientAddr, remote: l.addr}, nil
	case <-l.closed:
		_ = c1.Close()
		_ = c2.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		_ = c1.Close()
		_ = c2.Close()
		return nil, ctx.Err()
	}
}

func TestEndToEnd_RealGRPCServerAndClient(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	srvAddr := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50051}
	lis := newPipeListener(srvAddr)
	defer func() { _ = lis.Close() }()

	srv := grpc.NewServer(
		grpc.StatsHandler(grpctraces.NewServerHandler(tr).WithExtract(grpctraces.ExtractTraceContext)),
		grpc.ForceServerCodec(rawCodec{}),
	)
	srv.RegisterService(&grpc.ServiceDesc{
		ServiceName: "pkg.Echo",
		HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{{
			MethodName: "Ping",
			Handler: func(_ any, _ context.Context, dec func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
				var in []byte
				if err := dec(&in); err != nil {
					return nil, err
				}
				return &in, nil
			},
		}},
	}, struct{}{})

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = srv.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		"passthrough:///echo.internal:50051",
		grpc.WithContextDialer(lis.dial),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithStatsHandler(grpctraces.NewClientHandler(tr).WithInject(grpctraces.InjectTraceContext)),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(rawCodec{})),
	)
	if err != nil {
		t.Fatal(err)
	}

	in := []byte("ping")
	var out []byte
	if err := conn.Invoke(t.Context(), "/pkg.Echo/Ping", &in, &out); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	_ = conn.Close()
	srv.GracefulStop()
	<-serveDone

	recs := rec.Records()
	if len(recs) != 2 {
		t.Fatalf("got %d spans, want 2: %+v", len(recs), recs)
	}
	var clientRec, serverRec traces.Record
	for _, r := range recs {
		switch r.Kind {
		case traces.SpanKindClient:
			clientRec = r
		case traces.SpanKindServer:
			serverRec = r
		}
	}
	if !tracestest.IsChild(clientRec, serverRec) {
		t.Fatalf("server span is not child of client span: client=%+v server=%+v", clientRec.Ref, serverRec.Parent)
	}
	if v, _ := tracestest.Attr(clientRec, "server.address"); v != "echo.internal" {
		t.Errorf("client server.address = %v, want echo.internal", v)
	}
	if v, _ := tracestest.Attr(clientRec, "server.port"); v != int64(50051) {
		t.Errorf("client server.port = %v, want 50051", v)
	}
	if v, _ := tracestest.Attr(serverRec, "network.peer.address"); v != "127.0.0.2" {
		t.Errorf("server network.peer.address = %v, want 127.0.0.2", v)
	}
	if v, _ := tracestest.Attr(serverRec, "network.peer.port"); v != int64(50001) {
		t.Errorf("server network.peer.port = %v, want 50001", v)
	}
}

func TestTraceContextHelpersAndEdgeCases(t *testing.T) {
	t.Run("InjectTraceContext fast path with TraceState and existing headers", func(t *testing.T) {
		ts, err := traces.ParseTraceState("rojo=00f067aa0ba902b7")
		if err != nil {
			t.Fatal(err)
		}
		ref := traces.SpanRef{
			TraceID:    traces.TraceID{15: 1},
			SpanID:     traces.SpanID{7: 2},
			Sampled:    true,
			TraceState: ts,
		}
		base := metadata.NewOutgoingContext(t.Context(), metadata.Pairs("x-auth", "tok", "x-req", "42"))
		out := grpctraces.InjectTraceContext(base, ref)
		md, ok := metadata.FromOutgoingContext(out)
		if !ok {
			t.Fatal("missing outgoing metadata")
		}
		if got := md.Get(tracecontext.ParentHeader); len(got) != 1 || got[0] != tracecontext.FormatParent(ref) {
			t.Fatalf("traceparent = %v", got)
		}
		if got := md.Get(tracecontext.StateHeader); len(got) != 1 || got[0] != "rojo=00f067aa0ba902b7" {
			t.Fatalf("tracestate = %v", got)
		}
		if got := md.Get("x-auth"); len(got) != 1 || got[0] != "tok" {
			t.Fatalf("x-auth = %v, want tok", got)
		}

		// Invalid ref returns ctx unchanged.
		if got := grpctraces.InjectTraceContext(base, traces.SpanRef{}); got != base {
			t.Fatal("invalid ref should return ctx unchanged")
		}
	})

	t.Run("ExtractTraceContext without and with traceparent", func(t *testing.T) {
		noTrace := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-a", "1", "x-b", "2"))
		if got := grpctraces.ExtractTraceContext(noTrace); got.IsValid() {
			t.Fatalf("ExtractTraceContext without traceparent = %+v, want zero", got)
		}
		ref := traces.SpanRef{TraceID: traces.TraceID{15: 3}, SpanID: traces.SpanID{7: 4}, Sampled: true}
		withTrace := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
			"x-a", "1",
			tracecontext.ParentHeader, tracecontext.FormatParent(ref),
			tracecontext.StateHeader, "k=v",
		))
		got := grpctraces.ExtractTraceContext(withTrace)
		if !got.IsValid() || !got.Remote || got.TraceID != ref.TraceID || got.SpanID != ref.SpanID || got.TraceState.String() != "k=v" {
			t.Fatalf("ExtractTraceContext = %+v, want %+v", got, ref)
		}
	})

	t.Run("nil RPCTagInfo does not panic", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		tr := traces.New(rec)
		srv := grpctraces.NewServerHandler(tr)
		cli := grpctraces.NewClientHandler(tr)

		sctx := srv.TagRPC(t.Context(), nil)
		srv.HandleRPC(sctx, &stats.End{})
		cctx := cli.TagRPC(t.Context(), nil)
		cli.HandleRPC(cctx, &stats.End{Client: true})

		recs := rec.Records()
		if len(recs) != 2 {
			t.Fatalf("got %d spans, want 2", len(recs))
		}
		for _, sp := range recs {
			if sp.Name != "grpc" {
				t.Errorf("name = %q, want grpc", sp.Name)
			}
			if v, _ := tracestest.Attr(sp, "rpc.method"); v != "_OTHER" {
				t.Errorf("rpc.method = %v, want _OTHER", v)
			}
		}
	})

	t.Run("Unix socket and custom net.Addr edge cases", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		tr := traces.New(rec)
		srv := grpctraces.NewServerHandler(tr)
		base := t.Context()

		// UnixAddr (including paths containing ':') must never be parsed as host:port.
		for _, path := range []string{"/tmp/grpc.sock", "/tmp/svc:1.sock"} {
			unixAddr := &net.UnixAddr{Name: path, Net: "unix"}
			if got := srv.TagConn(base, &stats.ConnTagInfo{RemoteAddr: unixAddr}); got != base {
				t.Fatalf("TagConn(%q) should return ctx unchanged", path)
			}
			cli := grpctraces.NewClientHandler(tr)
			cctx := cli.TagRPC(base, &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/Unix"})
			cli.HandleRPC(cctx, &stats.OutHeader{Client: true, RemoteAddr: unixAddr})
			cli.HandleRPC(cctx, &stats.End{Client: true})
		}

		// Authority without port and nil RemoteAddr records server.address without server.port.
		cli := grpctraces.NewClientHandler(tr)
		cctx := cli.TagRPC(base, &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/NoPort"})
		cli.HandleRPC(cctx, &stats.OutHeader{Client: true, Authority: "service.internal"})
		cli.HandleRPC(cctx, &stats.End{Client: true})

		// Non-TCPAddr with host:port fills missing port from RemoteAddr via splitNetAddr.
		cctx2 := cli.TagRPC(base, &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/CustomAddr"})
		cli.HandleRPC(cctx2, &stats.OutHeader{
			Client:     true,
			Authority:  "service.internal",
			RemoteAddr: stringAddr{network: "custom", addr: "10.0.0.2:9090"},
		})
		cli.HandleRPC(cctx2, &stats.End{Client: true})

		// Non-TCPAddr without host:port (e.g. pipe name) is omitted.
		cctx3 := cli.TagRPC(base, &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/PipeAddr"})
		cli.HandleRPC(cctx3, &stats.OutHeader{
			Client:     true,
			RemoteAddr: stringAddr{network: "pipe", addr: "pipe"},
		})
		cli.HandleRPC(cctx3, &stats.End{Client: true})

		recs := rec.Records()
		if len(recs) != 5 {
			t.Fatalf("got %d spans, want 5", len(recs))
		}
		for i := range 2 {
			if _, ok := tracestest.Attr(recs[i], "server.address"); ok {
				t.Fatalf("span %d: unexpected server.address for UnixAddr", i)
			}
		}
		if v, _ := tracestest.Attr(recs[2], "server.address"); v != "service.internal" {
			t.Fatalf("NoPort server.address = %v, want service.internal", v)
		}
		if _, ok := tracestest.Attr(recs[2], "server.port"); ok {
			t.Fatal("NoPort unexpected server.port")
		}
		if v, _ := tracestest.Attr(recs[3], "server.port"); v != int64(9090) {
			t.Fatalf("CustomAddr server.port = %v, want 9090", v)
		}
		if _, ok := tracestest.Attr(recs[4], "server.address"); ok {
			t.Fatal("PipeAddr unexpected server.address")
		}
	})

	t.Run("typed-nil net.Addr/stats and high uint32 gRPC status code do not panic", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		tr := traces.New(rec)
		srv := grpctraces.NewServerHandler(tr)
		cli := grpctraces.NewClientHandler(tr)
		base := t.Context()

		var nilTCP *net.TCPAddr
		if got := srv.TagConn(base, &stats.ConnTagInfo{RemoteAddr: nilTCP}); got != base {
			t.Fatal("TagConn with typed-nil *net.TCPAddr should return ctx unchanged")
		}

		sctx := srv.TagRPC(peer.NewContext(base, nil), &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/Hi"})
		srv.HandleRPC(sctx, (*stats.End)(nil))
		srv.HandleRPC(sctx, &stats.End{Error: status.Error(codes.Code(1<<31), "high")})

		cctx := cli.TagRPC(base, &stats.RPCTagInfo{FullMethodName: "/pkg.Svc/Hi"})
		cli.HandleRPC(cctx, (*stats.OutHeader)(nil))
		cli.HandleRPC(cctx, (*stats.End)(nil))
		cli.HandleRPC(cctx, &stats.OutHeader{Client: true, Authority: "svc.internal", RemoteAddr: nilTCP})
		cli.HandleRPC(cctx, &stats.End{Client: true, Error: status.Error(codes.Code(1<<31), "high")})

		recs := rec.Records()
		if len(recs) != 2 {
			t.Fatalf("got %d spans, want 2", len(recs))
		}
		for i, sp := range recs {
			if v, _ := tracestest.Attr(sp, "rpc.response.status_code"); v != "2147483648" {
				t.Errorf("span %d status_code = %v, want 2147483648", i, v)
			}
		}
		if _, ok := tracestest.Attr(recs[1], "server.port"); ok {
			t.Error("unexpected server.port for typed-nil *net.TCPAddr")
		}
	})
}

type stringAddr struct {
	network string
	addr    string
}

func (a stringAddr) Network() string { return a.network }
func (a stringAddr) String() string  { return a.addr }

var _ encoding.Codec = rawCodec{}
