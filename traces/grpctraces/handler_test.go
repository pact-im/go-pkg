package grpctraces_test

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/grpctraces"
	"go.pact.im/x/traces/traceparent"
	"go.pact.im/x/traces/tracestest"
)

func TestHandler_StatusClassification(t *testing.T) {
	tests := []struct {
		name        string
		code        codes.Code
		wantCodeStr string
		serverErr   bool
		clientErr   bool
	}{
		{
			name:        "OK",
			code:        codes.OK,
			wantCodeStr: "OK",
			serverErr:   false,
			clientErr:   false,
		},
		{
			name:        "NotFound",
			code:        codes.NotFound,
			wantCodeStr: "NOT_FOUND",
			serverErr:   false,
			clientErr:   true,
		},
		{
			name:        "InvalidArgument",
			code:        codes.InvalidArgument,
			wantCodeStr: "INVALID_ARGUMENT",
			serverErr:   false,
			clientErr:   true,
		},
		{
			name:        "DeadlineExceeded",
			code:        codes.DeadlineExceeded,
			wantCodeStr: "DEADLINE_EXCEEDED",
			serverErr:   true,
			clientErr:   true,
		},
		{
			name:        "Internal",
			code:        codes.Internal,
			wantCodeStr: "INTERNAL",
			serverErr:   true,
			clientErr:   true,
		},
		{
			name:        "Unavailable",
			code:        codes.Unavailable,
			wantCodeStr: "UNAVAILABLE",
			serverErr:   true,
			clientErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			tr := traces.New(rec)

			client := grpctraces.NewClientHandler(tr).WithInject(traceparent.Inject)
			server := grpctraces.NewServerHandler(tr).WithExtract(traceparent.Extract)

			ctx := t.Context()
			root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "root")

			info := &stats.RPCTagInfo{FullMethodName: "/pkg.EchoService/Echo"}
			cctx := client.TagRPC(traces.NewContext(ctx, root.Ref()), info)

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
			client.HandleRPC(cctx, &stats.End{Error: rpcErr})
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

func TestHandler_FilterAndPeer(t *testing.T) {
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
