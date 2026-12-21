package httptraces_test

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/httptraces"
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
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/users/42", nil)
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
		extract    func(*http.Request) traces.SpanRef
		wantParent bool
	}{
		{name: "default ignores untrusted header", extract: nil, wantParent: false},
		{name: "WithExtract continues trace", extract: httptraces.ExtractTraceContext, wantParent: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &tracestest.Recorder{}
			inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			h := httptraces.NewHandler(traces.New(rec), inner).
				WithExtract(tt.extract)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/x", nil)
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
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/panic", nil)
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

	healthReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com:8080/healthz", nil)
	h.ServeHTTP(httptest.NewRecorder(), healthReq)
	if len(rec.Records()) != 0 {
		t.Fatalf("expected filtered request to produce no spans, got %+v", rec.Records())
	}

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com:8080/api", nil)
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

func TestHandler_InformationalStatusAndWriteHooks(t *testing.T) {
	t.Run("103 Early Hints followed by 500 records 500 error", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusInternalServerError)
		})
		h := httptraces.NewHandler(traces.New(rec), inner)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))

		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "http.response.status_code"); v != int64(http.StatusInternalServerError) {
			t.Fatalf("status = %v, want 500", v)
		}
		if sp.Err == nil {
			t.Fatal("expected error on 500 after 103")
		}
	})

	t.Run("101 Switching Protocols is captured", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusSwitchingProtocols)
			w.WriteHeader(http.StatusInternalServerError) // ignored after 101
		})
		h := httptraces.NewHandler(traces.New(rec), inner).WithBodySize(true)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/ws", nil))

		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "http.response.status_code"); v != int64(http.StatusSwitchingProtocols) {
			t.Fatalf("status = %v, want 101", v)
		}
		if _, ok := tracestest.Attr(sp, "http.response.body.size"); ok {
			t.Fatal("101 should not record http.response.body.size")
		}
	})

	t.Run("Header, WriteString, ReadFrom, and FlushError lock status and count body size", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		fw := &fullResponseWriter{header: make(http.Header)}
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Test", "ok")
			if _, ok := r.Body.(io.WriterTo); !ok {
				t.Error("expected counting request body to preserve io.WriterTo")
			}
			var buf bytes.Buffer
			_, _ = io.Copy(&buf, r.Body)
			_, _ = io.WriteString(w, "hello ")
			if _, ok := w.(io.ReaderFrom); !ok {
				t.Error("expected wrapped ResponseWriter to preserve io.ReaderFrom")
			}
			_, _ = io.Copy(w, plainReader{r: strings.NewReader("world")})
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("FlushError: %v", err)
			}
			w.WriteHeader(http.StatusInternalServerError) // must be ignored since body already written
		})
		h := httptraces.NewHandler(traces.New(rec), inner).WithBodySize(true)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/echo", io.NopCloser(bytes.NewReader([]byte("abcdef"))))
		h.ServeHTTP(fw, req)

		if fw.header.Get("X-Test") != "ok" {
			t.Fatalf("X-Test = %q, want ok", fw.header.Get("X-Test"))
		}
		if !fw.readFromCalled {
			t.Fatal("expected io.ReaderFrom.ReadFrom to be called")
		}
		if !fw.flushErrCalled {
			t.Fatal("expected FlushError to be called")
		}
		if fw.buf.String() != "hello world" {
			t.Fatalf("body = %q, want %q", fw.buf.String(), "hello world")
		}

		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "http.response.status_code"); v != int64(http.StatusOK) {
			t.Fatalf("status = %v, want 200", v)
		}
		if sp.Err != nil {
			t.Fatalf("unexpected err: %v", sp.Err)
		}
		if v, _ := tracestest.Attr(sp, "http.request.body.size"); v != int64(6) {
			t.Fatalf("http.request.body.size = %v, want 6", v)
		}
		if v, _ := tracestest.Attr(sp, "http.response.body.size"); v != int64(11) {
			t.Fatalf("http.response.body.size = %v, want 11", v)
		}
	})

	t.Run("http.NoBody is not wrapped", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != http.NoBody {
				t.Errorf("expected http.NoBody identity preserved, got %T", r.Body)
			}
			w.WriteHeader(http.StatusNoContent)
		})
		h := httptraces.NewHandler(traces.New(rec), inner).WithBodySize(true)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "http://example.com/x", http.NoBody)
		h.ServeHTTP(httptest.NewRecorder(), req)
	})
}

func TestHandler_CustomHooksTLSAndProtocols(t *testing.T) {
	rec := &tracestest.Recorder{}
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := httptraces.NewHandler(traces.New(rec), inner).
		WithRoute(func(*http.Request) string { return "/custom/{id}" }).
		WithSpanName(func(r *http.Request, route string) string { return r.Method + ":" + route }).
		WithSpanInit(func(_ *http.Request, s *traces.SpanInit) {
			s.SetAttrs(traces.String("env", "test"))
		})

	for _, proto := range [][2]int{{1, 0}, {2, 0}, {3, 0}, {4, 1}} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com/custom/1", nil)
		req.TLS = &tls.ConnectionState{}
		req.ProtoMajor, req.ProtoMinor = proto[0], proto[1]
		h.ServeHTTP(httptest.NewRecorder(), req)
	}

	recs := rec.Records()
	if len(recs) != 4 {
		t.Fatalf("got %d records, want 4", len(recs))
	}
	wantProtos := []string{"1.0", "2", "3", "4.1"}
	for i, want := range wantProtos {
		if recs[i].Name != "GET:/custom/{id}" {
			t.Errorf("name = %q", recs[i].Name)
		}
		if v, _ := tracestest.Attr(recs[i], "url.scheme"); v != "https" {
			t.Errorf("url.scheme = %v, want https", v)
		}
		if v, _ := tracestest.Attr(recs[i], "network.protocol.version"); v != want {
			t.Errorf("proto = %v, want %q", v, want)
		}
		if v, _ := tracestest.Attr(recs[i], "env"); v != "test" {
			t.Errorf("env = %v", v)
		}
	}
}

func TestHandler_DiscardAndUnsampledFastPaths(t *testing.T) {
	t.Run("DiscardHandler without extract passes through", func(t *testing.T) {
		called := false
		h := httptraces.NewHandler(traces.New(traces.DiscardHandler()), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusNoContent)
		}))
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))
		if !called || rw.Code != http.StatusNoContent {
			t.Fatalf("called=%v code=%d", called, rw.Code)
		}
	})

	t.Run("DiscardHandler with extract propagates parent SpanRef", func(t *testing.T) {
		var seen traces.SpanRef
		h := httptraces.NewHandler(traces.New(traces.DiscardHandler()), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = traces.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		})).WithExtract(httptraces.ExtractTraceContext)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
		req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
		h.ServeHTTP(httptest.NewRecorder(), req)
		if !seen.IsValid() || !seen.Remote {
			t.Fatalf("seen = %+v, want valid remote parent", seen)
		}
	})

	t.Run("NeverSample propagates unsampled SpanRef without recording", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		var seen traces.SpanRef
		h := httptraces.NewHandler(traces.New(rec).WithSampler(traces.NeverSample()), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = traces.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))
		if !seen.IsValid() || seen.Sampled {
			t.Fatalf("seen = %+v, want valid unsampled SpanRef", seen)
		}
		if len(rec.Records()) != 0 {
			t.Fatalf("recorded %d spans, want 0", len(rec.Records()))
		}
	})
}

func TestHandler_FlushCommits200AndInvalidWriteHeader(t *testing.T) {
	t.Run("Flush commits 200 before subsequent WriteHeader(500)", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
			w.WriteHeader(http.StatusInternalServerError)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))
		recs := rec.Records()
		if len(recs) != 1 {
			t.Fatalf("got %d spans, want 1", len(recs))
		}
		if recs[0].Err != nil {
			t.Fatalf("expected nil Err after Flush committed 200, got %v", recs[0].Err)
		}
		if v, _ := tracestest.Attr(recs[0], "http.response.status_code"); v != int64(http.StatusOK) {
			t.Fatalf("status = %v, want 200", v)
		}
	})

	t.Run("recovered invalid WriteHeader(0) does not lock status", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			func() {
				defer func() { _ = recover() }()
				w.WriteHeader(0)
			}()
			w.WriteHeader(http.StatusInternalServerError)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))
		recs := rec.Records()
		if len(recs) != 1 {
			t.Fatalf("got %d spans, want 1", len(recs))
		}
		if v, _ := tracestest.Attr(recs[0], "http.response.status_code"); v != int64(http.StatusInternalServerError) {
			t.Fatalf("status = %v, want 500", v)
		}
	})
}

func TestHandler_EdgeCases(t *testing.T) {
	t.Run("nil constructor arguments panic", func(t *testing.T) {
		noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
		for _, tc := range []struct {
			name string
			fn   func()
		}{
			{"NewHandler nil tracer", func() { httptraces.NewHandler(nil, noop) }},
			{"NewHandler nil next", func() { httptraces.NewHandler(traces.New(traces.DiscardHandler()), nil) }},
			{"NewTransport nil tracer", func() { httptraces.NewTransport(nil, nil) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				defer func() {
					if recover() == nil {
						t.Fatal("expected panic")
					}
				}()
				tc.fn()
			})
		}
	})

	t.Run("bracketed IPv6 Host without port strips brackets", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://[2001:db8::1]/v6", nil)
		h.ServeHTTP(httptest.NewRecorder(), req)
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "server.address"); v != "2001:db8::1" {
			t.Fatalf("server.address = %v, want 2001:db8::1", v)
		}
		if _, ok := tracestest.Attr(sp, "server.port"); ok {
			t.Fatal("unexpected server.port for host without port")
		}
	})

	t.Run("WithSpanName empty string falls back to METHOD route", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		h := httptraces.NewHandler(traces.New(rec), mux).
			WithSpanName(func(*http.Request, string) string { return "" })
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/items/1", nil))
		if got := rec.Records()[0].Name; got != "GET /items/{id}" {
			t.Fatalf("name = %q, want GET /items/{id}", got)
		}
	})

	t.Run("DiscardHandler with extract does not clobber existing ctx SpanRef on missing header", func(t *testing.T) {
		existing := traces.SpanRef{
			TraceID: traces.TraceID{15: 9},
			SpanID:  traces.SpanID{7: 9},
			Sampled: true,
		}
		var seen traces.SpanRef
		h := httptraces.NewHandler(traces.New(traces.DiscardHandler()), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seen = traces.FromContext(r.Context())
			w.WriteHeader(http.StatusOK)
		})).WithExtract(httptraces.ExtractTraceContext)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
		req = req.WithContext(traces.NewContext(req.Context(), existing))
		h.ServeHTTP(httptest.NewRecorder(), req)
		if seen != existing {
			t.Fatalf("seen = %+v, want existing %+v", seen, existing)
		}
	})

	t.Run("non-standard 599 status uses code as non-empty error message", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(599)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))
		sp := rec.Records()[0]
		if sp.Err == nil || sp.Err.Error() != "599" {
			t.Fatalf("err = %v, want %q", sp.Err, "599")
		}
		if v, _ := tracestest.Attr(sp, "error.type"); v != "599" {
			t.Fatalf("error.type = %v, want 599", v)
		}
	})

	t.Run("ExtractTraceContext(nil) returns zero SpanRef", func(t *testing.T) {
		if got := httptraces.ExtractTraceContext(nil); got.IsValid() {
			t.Fatalf("ExtractTraceContext(nil) = %+v, want zero", got)
		}
	})

	t.Run("unknown HTTP method normalizes to _OTHER and HTTP span prefix", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		mux := http.NewServeMux()
		mux.HandleFunc("/dav/{id}", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		h := httptraces.NewHandler(traces.New(rec), mux)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "PROPFIND", "http://example.com/dav/7", nil))

		noRoute := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		noRoute.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "PROPFIND", "http://example.com/raw", nil))

		recs := rec.Records()
		if len(recs) != 2 {
			t.Fatalf("got %d spans, want 2", len(recs))
		}
		if recs[0].Name != "HTTP /dav/{id}" {
			t.Errorf("routed span name = %q, want %q", recs[0].Name, "HTTP /dav/{id}")
		}
		if v, _ := tracestest.Attr(recs[0], "http.request.method"); v != "_OTHER" {
			t.Errorf("http.request.method = %v, want _OTHER", v)
		}
		if v, _ := tracestest.Attr(recs[0], "http.request.method_original"); v != "PROPFIND" {
			t.Errorf("http.request.method_original = %v, want PROPFIND", v)
		}
		if recs[1].Name != "HTTP" {
			t.Errorf("unrouted span name = %q, want %q", recs[1].Name, "HTTP")
		}
		if v, _ := tracestest.Attr(recs[1], "http.request.method_original"); v != "PROPFIND" {
			t.Errorf("http.request.method_original = %v, want PROPFIND", v)
		}
	})

	t.Run("nil r.URL does not panic and omits url.path", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := &http.Request{Method: http.MethodGet, Host: "example.com"}
		h.ServeHTTP(httptest.NewRecorder(), req)
		sp := rec.Records()[0]
		if _, ok := tracestest.Attr(sp, "url.path"); ok {
			t.Fatal("unexpected url.path when r.URL is nil")
		}
	})

	t.Run("host-prefixed ServeMux pattern strips host into http.route", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		mux := http.NewServeMux()
		mux.HandleFunc("GET example.com/users/{id}", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		h := httptraces.NewHandler(traces.New(rec), mux)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/users/99", nil))
		sp := rec.Records()[0]
		if sp.Name != "GET /users/{id}" {
			t.Errorf("name = %q, want %q", sp.Name, "GET /users/{id}")
		}
		if v, _ := tracestest.Attr(sp, "http.route"); v != "/users/{id}" {
			t.Errorf("http.route = %v, want /users/{id}", v)
		}
	})

	t.Run("url.query is recorded and sensitive params are redacted", func(t *testing.T) {
		tests := []struct {
			name      string
			target    string
			wantQuery string
			wantFound bool
		}{
			{
				name:      "no query omits url.query",
				target:    "http://example.com/search",
				wantFound: false,
			},
			{
				name:      "clean query kept verbatim",
				target:    "http://example.com/search?q=go&page=2",
				wantQuery: "q=go&page=2",
				wantFound: true,
			},
			{
				name:      "sensitive params redacted and trailing ampersand preserved",
				target:    "http://example.com/dl?a=1&sig=secret&%73ig=enc&b=2&",
				wantQuery: "a=1&sig=REDACTED&%73ig=REDACTED&b=2&",
				wantFound: true,
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rec := &tracestest.Recorder{}
				h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusOK)
				}))
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.target, nil))
				sp := rec.Records()[0]
				got, ok := tracestest.Attr(sp, "url.query")
				if ok != tt.wantFound {
					t.Fatalf("url.query present = %v (%v), want %v", ok, got, tt.wantFound)
				}
				if tt.wantFound && got != tt.wantQuery {
					t.Fatalf("url.query = %q, want %q", got, tt.wantQuery)
				}
			})
		}
	})

	t.Run("pattern without slash produces empty route", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Pattern = "example.com"
			w.WriteHeader(http.StatusOK)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))
		sp := rec.Records()[0]
		if sp.Name != http.MethodGet {
			t.Fatalf("name = %q, want GET", sp.Name)
		}
		if _, ok := tracestest.Attr(sp, "http.route"); ok {
			t.Fatal("unexpected http.route for pattern without slash")
		}
	})

	t.Run("Hijack without WriteHeader omits status and response body size even if later writes occur", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if _, _, err := w.(http.Hijacker).Hijack(); err != nil {
				t.Errorf("Hijack: %v", err)
			}
			// Subsequent writes/flushes from deferred middleware after Hijack must
			// not flip wroteHeader or record a bogus status/error.
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("x"))
			_, _ = io.WriteString(w, "y")
			w.(http.Flusher).Flush()
			_ = http.NewResponseController(w).Flush()
		})).WithBodySize(true)
		fw := &fullResponseWriter{header: make(http.Header)}
		h.ServeHTTP(fw, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/ws", nil))
		if !fw.hijackCalled {
			t.Fatal("Hijack was not forwarded")
		}
		sp := rec.Records()[0]
		if sp.Err != nil {
			t.Fatalf("unexpected span err after post-hijack WriteHeader(500): %v", sp.Err)
		}
		if _, ok := tracestest.Attr(sp, "http.response.status_code"); ok {
			t.Fatal("unexpected http.response.status_code after raw Hijack")
		}
		if _, ok := tracestest.Attr(sp, "http.response.body.size"); ok {
			t.Fatal("unexpected http.response.body.size after raw Hijack")
		}
		if v, ok := tracestest.Attr(sp, "http.request.body.size"); !ok || v != int64(0) {
			t.Fatalf("http.request.body.size = (%v, %v), want (0, true)", v, ok)
		}
	})

	t.Run("WriteHeader(101) followed by Hijack records 101 and omits response body size", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusSwitchingProtocols)
			_, _, _ = w.(http.Hijacker).Hijack()
		})).WithBodySize(true)
		fw := &fullResponseWriter{header: make(http.Header)}
		h.ServeHTTP(fw, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/ws", nil))
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "http.response.status_code"); v != int64(http.StatusSwitchingProtocols) {
			t.Fatalf("status = %v, want 101", v)
		}
		if _, ok := tracestest.Attr(sp, "http.response.body.size"); ok {
			t.Fatal("unexpected http.response.body.size for 101 + Hijack")
		}
	})

	t.Run("ErrHijacked from bypassed hijack latches hijacked state across write and flush paths", func(t *testing.T) {
		cases := []struct {
			name           string
			call           func(w http.ResponseWriter)
			wantReadFrom   bool
			wantFlushError bool
		}{
			{
				name: "Write",
				call: func(w http.ResponseWriter) { _, _ = w.Write([]byte("x")) },
			},
			{
				name: "WriteString",
				call: func(w http.ResponseWriter) { _, _ = io.WriteString(w, "x") },
			},
			{
				name:         "ReadFrom",
				call:         func(w http.ResponseWriter) { _, _ = io.Copy(w, plainReader{r: strings.NewReader("x")}) },
				wantReadFrom: true,
			},
			{
				name:           "FlushError",
				call:           func(w http.ResponseWriter) { _ = http.NewResponseController(w).Flush() },
				wantFlushError: true,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := &tracestest.Recorder{}
				h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					tc.call(w)
					// Subsequent header/flush calls must stay no-ops once ErrHijacked is seen.
					w.WriteHeader(http.StatusInternalServerError)
					w.(http.Flusher).Flush()
				})).WithBodySize(true)
				fw := &fullResponseWriter{
					header:   make(http.Header),
					writeErr: http.ErrHijacked,
					flushErr: http.ErrHijacked,
				}
				h.ServeHTTP(fw, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/ws", nil))
				if fw.readFromCalled != tc.wantReadFrom {
					t.Fatalf("readFromCalled = %v, want %v", fw.readFromCalled, tc.wantReadFrom)
				}
				if fw.flushErrCalled != tc.wantFlushError {
					t.Fatalf("flushErrCalled = %v, want %v", fw.flushErrCalled, tc.wantFlushError)
				}
				sp := rec.Records()[0]
				if sp.Err != nil {
					t.Fatalf("unexpected span err: %v", sp.Err)
				}
				if _, ok := tracestest.Attr(sp, "http.response.status_code"); ok {
					t.Fatal("unexpected http.response.status_code after ErrHijacked")
				}
				if _, ok := tracestest.Attr(sp, "http.response.body.size"); ok {
					t.Fatal("unexpected http.response.body.size after ErrHijacked")
				}
			})
		}
	})

	t.Run("FlushError returning ErrNotSupported does not lock status to 200", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = http.NewResponseController(w).Flush()
			w.WriteHeader(http.StatusNotFound)
		}))
		fw := &fullResponseWriter{header: make(http.Header), flushErr: http.ErrNotSupported}
		h.ServeHTTP(fw, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/missing", nil))
		if v, _ := tracestest.Attr(rec.Records()[0], "http.response.status_code"); v != int64(http.StatusNotFound) {
			t.Fatalf("status = %v, want 404", v)
		}
	})

	t.Run("panic after ServeMux route and WriteHeader preserves route, status, and body size", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /stream/{id}", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("partial"))
			panic(http.ErrAbortHandler)
		})
		h := httptraces.NewHandler(traces.New(rec), mux).WithBodySize(true)

		var panicVal any
		func() {
			defer func() { panicVal = recover() }()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/stream/42", nil))
		}()
		if panicVal != http.ErrAbortHandler {
			t.Fatalf("panicVal = %v, want ErrAbortHandler", panicVal)
		}
		sp := rec.Records()[0]
		if sp.Name != "GET /stream/{id}" {
			t.Errorf("name = %q, want GET /stream/{id}", sp.Name)
		}
		if v, _ := tracestest.Attr(sp, "http.route"); v != "/stream/{id}" {
			t.Errorf("http.route = %v, want /stream/{id}", v)
		}
		if v, _ := tracestest.Attr(sp, "http.response.status_code"); v != int64(http.StatusOK) {
			t.Errorf("status = %v, want 200", v)
		}
		if v, _ := tracestest.Attr(sp, "http.response.body.size"); v != int64(7) {
			t.Errorf("http.response.body.size = %v, want 7", v)
		}
		if v, _ := tracestest.Attr(sp, "error.type"); v != "panic" || sp.Err == nil {
			t.Errorf("error.type=%v err=%v, want panic", v, sp.Err)
		}
	})

	t.Run("runtime.Goexit finishes server span cleanly without panic error", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		mux := http.NewServeMux()
		mux.HandleFunc("GET /goexit", func(http.ResponseWriter, *http.Request) {
			runtime.Goexit()
		})
		h := httptraces.NewHandler(traces.New(rec), mux)

		var wg sync.WaitGroup
		wg.Go(func() {
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/goexit", nil))
		})
		wg.Wait()

		recs := rec.Records()
		if len(recs) != 1 {
			t.Fatalf("got %d spans, want 1", len(recs))
		}
		sp := recs[0]
		if sp.Err != nil {
			t.Fatalf("unexpected err on Goexit: %v", sp.Err)
		}
		if sp.Name != "GET /goexit" {
			t.Errorf("name = %q, want GET /goexit", sp.Name)
		}
		if _, ok := tracestest.Attr(sp, "http.response.status_code"); ok {
			t.Error("unexpected status_code on Goexit before WriteHeader")
		}
	})

	t.Run("WithSpanName overrides name set by WithSpanInit even when equal to method prefix", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		h := httptraces.NewHandler(traces.New(rec), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})).
			WithSpanInit(func(_ *http.Request, s *traces.SpanInit) {
				s.SetName("from-init")
			}).
			WithSpanName(func(*http.Request, string) string {
				return http.MethodGet
			})
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil))
		if got := rec.Records()[0].Name; got != http.MethodGet {
			t.Fatalf("name = %q, want GET", got)
		}
	})
}

// fullResponseWriter implements the optional ResponseWriter interfaces that
// net/http provides on real connections so WriteString, ReadFrom, Flush,
// FlushError, and Hijack hooks are all exercised.
type fullResponseWriter struct {
	header         http.Header
	buf            bytes.Buffer
	status         int
	readFromCalled bool
	flushErrCalled bool
	writeErr       error
	flushErr       error
	hijackCalled   bool
}

func (w *fullResponseWriter) Header() http.Header { return w.header }

func (w *fullResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
}

func (w *fullResponseWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.Write(p)
}

func (w *fullResponseWriter) WriteString(s string) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.WriteString(s)
}

func (w *fullResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	w.readFromCalled = true
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.ReadFrom(r)
}

func (w *fullResponseWriter) Flush() {}

func (w *fullResponseWriter) FlushError() error {
	w.flushErrCalled = true
	return w.flushErr
}

func (w *fullResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.hijackCalled = true
	return nil, nil, nil
}

func TestEndToEnd_InMemoryServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := &tracestest.Recorder{}
		tr := traces.New(rec)

		mux := http.NewServeMux()
		mux.HandleFunc("POST /items/{id}", func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read request body: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("echo:"))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			_, _ = w.Write(body)
		})

		h := httptraces.NewHandler(tr, mux).
			WithExtract(httptraces.ExtractTraceContext).
			WithBodySize(true)
		serverDone := make(chan struct{})
		srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(serverDone)
			h.ServeHTTP(w, r)
		}))

		client := srv.Client()
		client.Transport = httptraces.NewTransport(tr, client.Transport).
			WithInject(httptraces.InjectTraceContext).
			WithBodySize(true)

		ts, err := traces.ParseTraceState("vendor=abc")
		if err != nil {
			t.Fatal(err)
		}
		root := traces.SpanRef{
			TraceID:    traces.TraceID{15: 1},
			SpanID:     traces.SpanID{7: 1},
			Sampled:    true,
			TraceState: ts,
		}

		req, err := http.NewRequestWithContext(
			traces.NewContext(t.Context(), root),
			http.MethodPost,
			srv.URL+"/items/42",
			strings.NewReader("payload"),
		)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		gotBody, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		<-serverDone

		if resp.StatusCode != http.StatusCreated || string(gotBody) != "echo:payload" {
			t.Fatalf("response = (%d, %q), want (201, %q)", resp.StatusCode, string(gotBody), "echo:payload")
		}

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
		if serverRec.Ref.TraceState.String() != "vendor=abc" {
			t.Errorf("server tracestate = %q, want vendor=abc", serverRec.Ref.TraceState)
		}
		if serverRec.Name != "POST /items/{id}" {
			t.Errorf("server name = %q, want POST /items/{id}", serverRec.Name)
		}
		if v, _ := tracestest.Attr(clientRec, "http.request.body.size"); v != int64(7) {
			t.Errorf("client request body size = %v, want 7", v)
		}
		if v, _ := tracestest.Attr(clientRec, "http.response.body.size"); v != int64(12) {
			t.Errorf("client response body size = %v, want 12", v)
		}
		if v, _ := tracestest.Attr(serverRec, "http.request.body.size"); v != int64(7) {
			t.Errorf("server request body size = %v, want 7", v)
		}
		if v, _ := tracestest.Attr(serverRec, "http.response.body.size"); v != int64(12) {
			t.Errorf("server response body size = %v, want 12", v)
		}
	})
}
