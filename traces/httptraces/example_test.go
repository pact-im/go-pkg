package httptraces_test

import (
	"net/http"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/httptraces"
	"go.pact.im/x/traces/traceparent"
)

// ExampleNewHandler_public demonstrates tracing a publicly exposed HTTP API.
// By default, incoming trace context headers are ignored so untrusted clients
// cannot forge trace IDs or force sampling; every request starts a fresh root
// trace governed by the server’s own sampler.
func ExampleNewHandler_public() {
	tr := traces.New(traces.DiscardHandler()).WithSampler(traces.ParentBased(traces.Ratio(0.1)))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /public/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := httptraces.NewHandler(tr, mux)
	_ = handler
}

// ExampleNewHandler_internal demonstrates tracing an internal HTTP API that
// trusts incoming W3C traceparent headers from upstream services by opting in
// via [httptraces.Handler.WithExtract].
func ExampleNewHandler_internal() {
	tr := traces.New(traces.DiscardHandler()).WithSampler(traces.ParentBased(traces.Ratio(0.1)))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	handler := httptraces.NewHandler(tr, mux).WithExtract(traceparent.Extract)
	_ = handler
}

// ExampleNewTransport_external demonstrates tracing outgoing requests to
// third-party HTTP APIs. By default, trace context headers are not injected so
// internal trace IDs are not leaked outside your infrastructure.
func ExampleNewTransport_external() {
	tr := traces.New(traces.DiscardHandler())

	client := &http.Client{
		Transport: httptraces.NewTransport(tr, nil),
	}
	_ = client
}

// ExampleNewTransport_internal demonstrates tracing outgoing requests to
// internal downstream services by opting in to W3C traceparent injection via
// [httptraces.Transport.WithInject].
func ExampleNewTransport_internal() {
	tr := traces.New(traces.DiscardHandler())

	client := &http.Client{
		Transport: httptraces.NewTransport(tr, nil).WithInject(traceparent.Inject),
	}
	_ = client
}
