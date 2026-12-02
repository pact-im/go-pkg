package httptraces_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/httptraces"
	"go.pact.im/x/traces/traceparent"
	"go.pact.im/x/traces/tracestest"
)

type handlerTransport struct {
	handler http.Handler
}

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rw := httptest.NewRecorder()
	t.handler.ServeHTTP(rw, req)
	return rw.Result(), nil
}

func TestTransport_PropagationAndBodyLifetime(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	serverHandler := httptraces.NewHandler(tr, mux).WithExtract(traceparent.Extract)

	ctx := t.Context()
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "root")
	transport := httptraces.NewTransport(tr, handlerTransport{handler: serverHandler}).
		WithInject(traceparent.Inject)
	client := &http.Client{Transport: transport}

	req, err := http.NewRequestWithContext(
		traces.NewContext(ctx, root.Ref()),
		http.MethodGet,
		"http://example.com/users/42",
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	// Client span should not have ended until body is read/closed.
	if _, found := rec.Find("GET"); found {
		t.Fatal("client span ended before body read/close")
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	root.End(ctx)

	rootRec, ok1 := rec.Find("root")
	clientRec, ok2 := rec.Find("GET")
	serverRec, ok3 := rec.Find("GET /users/{id}")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("missing spans: %+v", rec.Records())
	}
	if !tracestest.IsChild(rootRec, clientRec) || !tracestest.IsChild(clientRec, serverRec) {
		t.Fatalf("broken span tree")
	}
}

func TestTransport_ImmediateEndCases(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		status    int
		wantError bool
	}{
		{
			name:   "HEAD request ends at headers",
			method: http.MethodHead,
			status: http.StatusOK,
		},
		{
			name:   "101 switching protocols ends at headers",
			method: http.MethodGet,
			status: http.StatusSwitchingProtocols,
		},
		{
			name:      "400 marks error",
			method:    http.MethodHead,
			status:    http.StatusBadRequest,
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			})
			base := handlerTransport{handler: inner}
			client := &http.Client{
				Transport: httptraces.NewTransport(traces.New(rec), base),
			}
			req, _ := http.NewRequestWithContext(
				t.Context(),
				tt.method,
				"http://example.com/x",
				nil,
			)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()

			recs := rec.Records()
			if len(recs) != 1 || (recs[0].Err != nil) != tt.wantError {
				t.Fatalf("records = %+v, wantError = %v", recs, tt.wantError)
			}
		})
	}
}

func TestTransport_FilterAndSemconv(t *testing.T) {
	rec := &tracestest.Recorder{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	})
	tr := httptraces.NewTransport(traces.New(rec), handlerTransport{handler: inner}).
		WithFilter(func(r *http.Request) bool {
			return r.URL.Path != "/skip"
		})
	client := &http.Client{Transport: tr}

	skipReq, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodHead,
		"http://api.example.com:8443/skip",
		nil,
	)
	resp, err := client.Do(skipReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(rec.Records()) != 0 {
		t.Fatalf("expected filtered request to produce no spans, got %+v", rec.Records())
	}

	req, _ := http.NewRequestWithContext(
		t.Context(),
		http.MethodHead,
		"http://api.example.com:8443/items",
		nil,
	)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	recs := rec.Records()
	if len(recs) != 1 {
		t.Fatalf("expected 1 span, got %d", len(recs))
	}
	sp := recs[0]
	if v, _ := tracestest.Attr(sp, "server.address"); v != "api.example.com" {
		t.Errorf("server.address = %v", v)
	}
	if v, _ := tracestest.Attr(sp, "server.port"); v != int64(8443) {
		t.Errorf("server.port = %v", v)
	}
	if v, _ := tracestest.Attr(sp, "error.type"); v != "502" {
		t.Errorf("error.type = %v", v)
	}
}
