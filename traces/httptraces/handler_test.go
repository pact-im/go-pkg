package httptraces_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/httptraces"
	"go.pact.im/x/traces/traceparent"
	"go.pact.im/x/traces/tracestest"
)

func TestHandler_StatusAndErrors(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		wantError bool
	}{
		{name: "200 ok", status: http.StatusOK, wantError: false},
		{name: "404 client error", status: http.StatusNotFound, wantError: false},
		{name: "500 server error", status: http.StatusInternalServerError, wantError: true},
		{name: "503 unavailable", status: http.StatusServiceUnavailable, wantError: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			tr := traces.New(rec)

			mux := http.NewServeMux()
			mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) {
				if _, ok := w.(http.Flusher); !ok {
					t.Error("ResponseWriter does not implement http.Flusher")
				}
				if !traces.FromContext(r.Context()).IsValid() {
					t.Error("missing SpanRef in request context")
				}
				w.WriteHeader(tt.status)
			})

			h := httptraces.NewHandler(tr, mux)
			req := httptest.NewRequest(http.MethodGet, "http://example.com/users/42", nil)
			h.ServeHTTP(httptest.NewRecorder(), req)

			sp, ok := rec.Find("GET /users/{id}")
			if !ok {
				t.Fatalf("missing server span: %+v", rec.Records())
			}
			if (sp.Err != nil) != tt.wantError {
				t.Fatalf("err = %v, wantError = %v", sp.Err, tt.wantError)
			}
			if v, _ := tracestest.Attr(sp, "http.route"); v != "/users/{id}" {
				t.Errorf("http.route = %v", v)
			}
			if v, _ := tracestest.Attr(sp, "http.response.status_code"); v != int64(tt.status) {
				t.Errorf("status = %v, want %d", v, tt.status)
			}
		})
	}
}

func TestHandler_Extraction(t *testing.T) {
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	tests := []struct {
		name       string
		extract    func(func(string) []string) traces.SpanRef
		wantParent bool
	}{
		{name: "default ignores untrusted header", extract: nil, wantParent: false},
		{name: "WithExtract continues trace", extract: traceparent.Extract, wantParent: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			h := httptraces.NewHandler(traces.New(rec), inner).
				WithExtract(tt.extract)

			req := httptest.NewRequest(http.MethodGet, "http://example.com/x", nil)
			req.Header.Set("traceparent", tp)
			h.ServeHTTP(httptest.NewRecorder(), req)

			recs := rec.Records()
			if len(recs) != 1 || recs[0].Parent.IsValid() != tt.wantParent {
				t.Fatalf("records = %+v, wantParent = %v", recs, tt.wantParent)
			}
		})
	}
}

func TestHandler_Panic(t *testing.T) {
	rec := &tracestest.Recorder{}
	panicker := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})
	h := httptraces.NewHandler(traces.New(rec), panicker)

	func() {
		defer func() { _ = recover() }()
		req := httptest.NewRequest(http.MethodGet, "http://example.com/panic", nil)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}()

	recs := rec.Records()
	if len(recs) != 1 || recs[0].Err == nil {
		t.Fatalf("expected error span on panic, got %+v", recs)
	}
	if v, _ := tracestest.Attr(recs[0], "error.type"); v != "panic" {
		t.Errorf("error.type = %v, want panic", v)
	}
}

func TestHandler_FilterAndSemconv(t *testing.T) {
	rec := &tracestest.Recorder{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	h := httptraces.NewHandler(traces.New(rec), inner).
		WithFilter(func(r *http.Request) bool {
			return r.URL.Path != "/healthz"
		})

	healthReq := httptest.NewRequest(http.MethodGet, "http://example.com:8080/healthz", nil)
	h.ServeHTTP(httptest.NewRecorder(), healthReq)
	if len(rec.Records()) != 0 {
		t.Fatalf("expected filtered request to produce no spans, got %+v", rec.Records())
	}

	req := httptest.NewRequest(http.MethodGet, "http://example.com:8080/api", nil)
	req.Header.Set("User-Agent", "test-agent/1.0")
	req.RemoteAddr = "[2001:db8::1]:54321"
	h.ServeHTTP(httptest.NewRecorder(), req)

	recs := rec.Records()
	if len(recs) != 1 {
		t.Fatalf("expected 1 span, got %d", len(recs))
	}
	sp := recs[0]
	if v, _ := tracestest.Attr(sp, "server.address"); v != "example.com" {
		t.Errorf("server.address = %v", v)
	}
	if v, _ := tracestest.Attr(sp, "server.port"); v != int64(8080) {
		t.Errorf("server.port = %v", v)
	}
	if v, _ := tracestest.Attr(sp, "network.protocol.version"); v != "1.1" {
		t.Errorf("network.protocol.version = %v", v)
	}
	if v, _ := tracestest.Attr(sp, "user_agent.original"); v != "test-agent/1.0" {
		t.Errorf("user_agent.original = %v", v)
	}
	if v, _ := tracestest.Attr(sp, "client.address"); v != "2001:db8::1" {
		t.Errorf("client.address = %v", v)
	}
	if v, _ := tracestest.Attr(sp, "error.type"); v != "500" {
		t.Errorf("error.type = %v", v)
	}
}
