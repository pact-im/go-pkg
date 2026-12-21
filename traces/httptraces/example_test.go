package httptraces_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/httptraces"
	"go.pact.im/x/traces/tracestest"
)

// ExampleNewHandler_public demonstrates tracing a publicly exposed HTTP API.
// By default, incoming trace context headers are ignored so untrusted clients
// cannot forge trace IDs or force sampling; every request starts a fresh root
// trace governed by the server’s own sampler.
func ExampleNewHandler_public() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /public/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := httptraces.NewHandler(tr, mux)
	req := httptest.NewRequest(http.MethodGet, "http://example.com/public/health", nil)
	handler.ServeHTTP(httptest.NewRecorder(), req)

	sp := rec.Records()[0]
	route, _ := tracestest.Attr(sp, "http.route")
	fmt.Println(sp.Name, route)
	// Output:
	// GET /public/health /public/health
}

// ExampleNewHandler_internal demonstrates tracing an internal HTTP API that
// trusts incoming W3C traceparent/tracestate headers from upstream services by
// opting in via [httptraces.Handler.WithExtract] and attaches custom attributes
// via [httptraces.Handler.WithSpanInit].
func ExampleNewHandler_internal() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := httptraces.NewHandler(tr, mux).
		WithExtract(httptraces.ExtractTraceContext).
		WithSpanInit(func(r *http.Request, s *traces.SpanInit) {
			s.SetAttrs(traces.String("tenant", r.Header.Get("X-Tenant")))
		})

	req := httptest.NewRequest(http.MethodGet, "http://example.com/users/42", nil)
	req.Header.Set("X-Tenant", "acme")
	req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	sp := rec.Records()[0]
	tenant, _ := tracestest.Attr(sp, "tenant")
	fmt.Println(sp.Name, sp.Parent.IsValid(), tenant)
	// Output:
	// GET /users/{id} true acme
}

// ExampleNewTransport_external demonstrates tracing outgoing requests to
// third-party HTTP APIs. By default, trace context headers are not injected so
// internal trace IDs are not leaked outside your infrastructure.
func ExampleNewTransport_external() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	var gotTraceparent string
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTraceparent = r.Header.Get("traceparent")
		w.WriteHeader(http.StatusOK)
	})

	client := &http.Client{
		Transport: httptraces.NewTransport(tr, handlerTransport{handler: backend}),
	}
	resp, err := client.Get("https://api.thirdparty.example/v1/items")
	if err != nil {
		panic(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	sp := rec.Records()[0]
	fmt.Println(sp.Name, gotTraceparent == "")
	// Output:
	// GET true
}

// ExampleNewTransport_internal demonstrates tracing outgoing requests to
// internal downstream services by opting in to W3C tracecontext injection via
// [httptraces.Transport.WithInject].
func ExampleNewTransport_internal() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	var gotTraceparent string
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTraceparent = r.Header.Get("traceparent")
		w.WriteHeader(http.StatusOK)
	})

	client := &http.Client{
		Transport: httptraces.NewTransport(tr, handlerTransport{handler: backend}).
			WithInject(httptraces.InjectTraceContext),
	}
	resp, err := client.Get("http://users.internal/v1/users/42")
	if err != nil {
		panic(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()

	sp := rec.Records()[0]
	fmt.Println(sp.Name, gotTraceparent != "")
	// Output:
	// GET true
}
