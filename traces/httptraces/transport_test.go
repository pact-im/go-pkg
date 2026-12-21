package httptraces_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/httptraces"
	"go.pact.im/x/traces/tracecontext"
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

func roundTripClose(rt http.RoundTripper, req *http.Request) error {
	resp, err := rt.RoundTrip(req)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	return err
}

func TestTransport_PropagationAndBodyLifetime(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	serverHandler := httptraces.NewHandler(tr, mux).WithExtract(httptraces.ExtractTraceContext)

	ctx := t.Context()
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "root")
	transport := httptraces.NewTransport(tr, handlerTransport{handler: serverHandler}).
		WithInject(httptraces.InjectTraceContext)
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type plainReader struct {
	r io.Reader
}

func (p plainReader) Read(b []byte) (int, error) { return p.r.Read(b) }

type errBody struct {
	readErr  error
	closeErr error
}

func (e errBody) Read([]byte) (int, error) { return 0, e.readErr }
func (e errBody) Close() error             { return e.closeErr }

func TestTransport_CountingReadAndGetBodyAndErrors(t *testing.T) {
	t.Run("plain ReadCloser without io.WriterTo and GetBody retry", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if _, ok := r.Body.(io.WriterTo); ok {
				t.Error("plain body should not implement io.WriterTo")
			}
			_, _ = io.ReadAll(r.Body)
			// Simulate retry via GetBody.
			rc, err := r.GetBody()
			if err != nil {
				return nil, err
			}
			_, _ = io.ReadAll(rc)
			_ = rc.Close()
			return &http.Response{
				StatusCode: http.StatusOK,
				ProtoMajor: 2,
				ProtoMinor: 0,
				Body:       io.NopCloser(bytes.NewReader([]byte("ok"))),
			}, nil
		})

		tr := httptraces.NewTransport(traces.New(rec), base).
			WithBodySize(true).
			WithSpanName(func(r *http.Request) string { return "custom " + r.Method }).
			WithSpanInit(func(_ *http.Request, s *traces.SpanInit) {
				s.SetAttrs(traces.String("k", "v"))
			})

		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/retry", io.NopCloser(plainReader{r: bytes.NewReader([]byte("abc"))}))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(plainReader{r: bytes.NewReader([]byte("defg"))}), nil
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		sp, ok := rec.Find("custom POST")
		if !ok {
			t.Fatalf("missing custom POST span: %+v", rec.Records())
		}
		if v, _ := tracestest.Attr(sp, "http.request.body.size"); v != int64(7) {
			t.Fatalf("http.request.body.size = %v, want 7", v)
		}
		if v, _ := tracestest.Attr(sp, "network.protocol.version"); v != "2" {
			t.Fatalf("network.protocol.version = %v, want 2", v)
		}
		if v, _ := tracestest.Attr(sp, "k"); v != "v" {
			t.Fatalf("k = %v, want v", v)
		}
	})

	t.Run("GetBody error and WriterTo replay", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		var attempt int
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_, _ = io.Copy(io.Discard, r.Body)
			// First GetBody call succeeds with a WriterTo body.
			rc, err := r.GetBody()
			if err != nil {
				return nil, err
			}
			if _, ok := rc.(io.WriterTo); !ok {
				t.Error("expected replayed WriterTo body to preserve io.WriterTo")
			}
			_, _ = io.Copy(io.Discard, rc)
			_ = rc.Close()
			// Second GetBody call returns an error.
			if _, err := r.GetBody(); err == nil {
				t.Error("expected GetBody error on second call")
			}
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base).WithBodySize(true)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/wt", bytes.NewReader([]byte("abc")))
		req.GetBody = func() (io.ReadCloser, error) {
			attempt++
			if attempt == 1 {
				return io.NopCloser(bytes.NewReader([]byte("defg"))), nil
			}
			return nil, io.ErrUnexpectedEOF
		}
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "http.request.body.size"); v != int64(7) {
			t.Fatalf("http.request.body.size = %v, want 7", v)
		}
		if v, _ := tracestest.Attr(sp, "http.response.body.size"); v != int64(0) {
			t.Fatalf("http.response.body.size = %v, want 0", v)
		}
	})

	t.Run("RoundTrip error without bodySize records error.type only", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, context.Canceled
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/fail", nil)
		if err := roundTripClose(tr, req); err == nil {
			t.Fatal("expected error")
		}
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "error.type"); v != "context.Canceled" {
			t.Fatalf("error.type = %v, want context.Canceled", v)
		}
		if _, ok := tracestest.Attr(sp, "http.request.body.size"); ok {
			t.Fatal("unexpected http.request.body.size when bodySize is false")
		}
	})

	t.Run("immediate end with bodySize for HEAD and 101", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			method   string
			status   int
			wantResp bool
		}{
			{"HEAD records 0 response body size", http.MethodHead, http.StatusOK, true},
			{"101 omits response body size", http.MethodGet, http.StatusSwitchingProtocols, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := &tracestest.Recorder{}
				base := roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.status, Body: http.NoBody}, nil
				})
				tr := httptraces.NewTransport(traces.New(rec), base).WithBodySize(true)
				req, _ := http.NewRequestWithContext(t.Context(), tc.method, "http://example.com/x", nil)
				if err := roundTripClose(tr, req); err != nil {
					t.Fatal(err)
				}
				sp := rec.Records()[0]
				if v, _ := tracestest.Attr(sp, "http.request.body.size"); v != int64(0) {
					t.Fatalf("http.request.body.size = %v, want 0", v)
				}
				_, hasResp := tracestest.Attr(sp, "http.response.body.size")
				if hasResp != tc.wantResp {
					t.Fatalf("http.response.body.size present = %v, want %v", hasResp, tc.wantResp)
				}
			})
		}
	})

	t.Run("unsampled paths: without inject and with unchanged ParentBased parent", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		unsampledParent := traces.SpanRef{
			TraceID: traces.TraceID{1},
			SpanID:  traces.SpanID{2},
			Sampled: false,
		}

		// 1. NeverSample without inject (ctxChanged == true, inject == nil).
		var seenRef traces.SpanRef
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenRef = traces.FromContext(r.Context())
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr1 := httptraces.NewTransport(traces.New(rec).WithSampler(traces.NeverSample()), base)
		req1, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
		if err := roundTripClose(tr1, req1); err != nil {
			t.Fatal(err)
		}
		if !seenRef.IsValid() || seenRef.Sampled {
			t.Fatalf("seenRef = %+v, want valid unsampled", seenRef)
		}

		// 2. ParentBased with unsampled parent + WithInject (ctxChanged == false, inject != nil).
		var gotTP string
		base2 := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotTP = r.Header.Get(tracecontext.ParentHeader)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr2 := httptraces.NewTransport(traces.New(rec).WithSampler(traces.ParentBased(traces.AlwaysSample())), base2).
			WithInject(httptraces.InjectTraceContext)
		req2, _ := http.NewRequestWithContext(traces.NewContext(t.Context(), unsampledParent), http.MethodGet, "http://example.com/", nil)
		if err := roundTripClose(tr2, req2); err != nil {
			t.Fatal(err)
		}
		if gotTP != tracecontext.FormatParent(unsampledParent) {
			t.Fatalf("traceparent = %q, want %q", gotTP, tracecontext.FormatParent(unsampledParent))
		}
		if req2.Header.Get(tracecontext.ParentHeader) != "" {
			t.Fatal("original req2.Header mutated")
		}

		// 3. ParentBased with unsampled parent without inject (ctxChanged == false, inject == nil).
		tr3 := httptraces.NewTransport(traces.New(rec).WithSampler(traces.ParentBased(traces.AlwaysSample())), base)
		req3, _ := http.NewRequestWithContext(traces.NewContext(t.Context(), unsampledParent), http.MethodGet, "http://example.com/", nil)
		if err := roundTripClose(tr3, req3); err != nil {
			t.Fatal(err)
		}
		if seenRef != unsampledParent {
			t.Fatalf("seenRef = %+v, want %+v", seenRef, unsampledParent)
		}
		if len(rec.Records()) != 0 {
			t.Fatalf("recorded %d spans, want 0", len(rec.Records()))
		}
	})

	t.Run("NewTransport nil base defaults to http.DefaultTransport", func(t *testing.T) {
		tr := httptraces.NewTransport(traces.New(traces.DiscardHandler()), nil)
		if tr == nil {
			t.Fatal("NewTransport returned nil")
		}
	})

	t.Run("spanBody read error records span error and error.type", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       errBody{readErr: io.ErrUnexpectedEOF},
			}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/err", nil)
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		sp := rec.Records()[0]
		if sp.Err == nil {
			t.Fatal("expected error from spanBody Read")
		}
		if v, _ := tracestest.Attr(sp, "error.type"); v != "errors.errorString" {
			t.Fatalf("error.type = %v, want errors.errorString", v)
		}
	})

	t.Run("spanBody close error without read error records span error and error.type", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       errBody{readErr: io.EOF, closeErr: context.Canceled},
			}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/close-err", nil)
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		// Close without reading first so Close owns finishing the span.
		_ = resp.Body.Close()

		sp := rec.Records()[0]
		if sp.Err == nil {
			t.Fatal("expected error from spanBody Close")
		}
		if v, _ := tracestest.Attr(sp, "error.type"); v != "context.Canceled" {
			t.Fatalf("error.type = %v, want context.Canceled", v)
		}
	})
}

func TestTransport_ContextPropagationAndBodySize(t *testing.T) {
	t.Run("propagates client SpanRef in req.Context without inject", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		var seenRef traces.SpanRef
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenRef = traces.FromContext(r.Context())
			if r.Body != nil {
				_, _ = io.Copy(io.Discard, r.Body)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				ProtoMajor: 1,
				ProtoMinor: 1,
				Body:       io.NopCloser(bytes.NewReader([]byte("response"))),
			}, nil
		})

		tr := httptraces.NewTransport(traces.New(rec), base).WithBodySize(true)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/upload", bytes.NewReader([]byte("payload")))
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		sp := rec.Records()[0]
		if !seenRef.IsValid() || seenRef != sp.Ref {
			t.Fatalf("downstream RoundTripper saw %+v, want %+v", seenRef, sp.Ref)
		}
		if v, _ := tracestest.Attr(sp, "http.request.body.size"); v != int64(7) {
			t.Fatalf("http.request.body.size = %v, want 7", v)
		}
		if v, _ := tracestest.Attr(sp, "http.response.body.size"); v != int64(8) {
			t.Fatalf("http.response.body.size = %v, want 8", v)
		}
	})

	t.Run("RoundTrip error records error.type and request body size", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_, _ = io.ReadAll(r.Body)
			return nil, context.DeadlineExceeded
		})
		tr := httptraces.NewTransport(traces.New(rec), base).WithBodySize(true)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/x", bytes.NewReader([]byte("abc")))
		if err := roundTripClose(tr, req); err == nil {
			t.Fatal("expected error")
		}
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "error.type"); v != "context.DeadlineExceeded" {
			t.Fatalf("error.type = %v, want context.DeadlineExceeded", v)
		}
		if v, _ := tracestest.Attr(sp, "http.request.body.size"); v != int64(3) {
			t.Fatalf("http.request.body.size = %v, want 3", v)
		}
	})

	t.Run("DiscardHandler with inject propagates parent traceparent", func(t *testing.T) {
		var gotHeader string
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotHeader = r.Header.Get(tracecontext.ParentHeader)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		parent := traces.SpanRef{
			TraceID: traces.TraceID{1},
			SpanID:  traces.SpanID{2},
			Sampled: true,
		}
		tr := httptraces.NewTransport(traces.New(traces.DiscardHandler()), base).
			WithInject(httptraces.InjectTraceContext)
		req, _ := http.NewRequestWithContext(traces.NewContext(t.Context(), parent), http.MethodGet, "http://example.com/", nil)
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		if gotHeader != tracecontext.FormatParent(parent) {
			t.Fatalf("traceparent = %q, want %q", gotHeader, tracecontext.FormatParent(parent))
		}
	})

	t.Run("NeverSample injects unsampled traceparent without wrapping body", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		var gotHeader string
		rawBody := io.NopCloser(bytes.NewReader([]byte("ok")))
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotHeader = r.Header.Get(tracecontext.ParentHeader)
			return &http.Response{StatusCode: http.StatusOK, Body: rawBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec).WithSampler(traces.NeverSample()), base).
			WithInject(httptraces.InjectTraceContext).
			WithBodySize(true)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
		req.Header = nil
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if req.Header != nil {
			t.Fatal("original req.Header was mutated")
		}
		if resp.Body != rawBody {
			t.Fatal("unsampled transport should not wrap resp.Body")
		}
		parsed, err := tracecontext.ParseParent(gotHeader)
		if err != nil || parsed.Sampled {
			t.Fatalf("traceparent = %q (err=%v), want valid unsampled", gotHeader, err)
		}
		if len(rec.Records()) != 0 {
			t.Fatalf("recorded %d spans, want 0", len(rec.Records()))
		}
	})

	t.Run("spanBody does not implement io.WriterTo so local dst.Write error does not mark HTTP span failed", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader([]byte("response-data"))),
			}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base).WithBodySize(true)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/no-wt", nil)
		resp, err := tr.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := resp.Body.(io.WriterTo); ok {
			t.Fatal("spanBody should not implement io.WriterTo")
		}
		var dst bytes.Buffer
		if _, err := io.Copy(&dst, resp.Body); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		sp := rec.Records()[0]
		if sp.Err != nil {
			t.Fatalf("unexpected span err: %v", sp.Err)
		}
		if v, _ := tracestest.Attr(sp, "http.response.body.size"); v != int64(13) {
			t.Fatalf("http.response.body.size = %v, want 13", v)
		}
	})

	t.Run("non-standard 499 status uses code as non-empty error message", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 499, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		sp := rec.Records()[0]
		if sp.Err == nil || sp.Err.Error() != "499" {
			t.Fatalf("err = %v, want %q", sp.Err, "499")
		}
		if v, _ := tracestest.Attr(sp, "error.type"); v != "499" {
			t.Fatalf("error.type = %v, want 499", v)
		}
	})
}

func TestTransport_SemconvV143AndInjectContract(t *testing.T) {
	t.Run("empty Method defaults to GET", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), "", "http://example.com/empty", nil)
		req.Method = ""
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		sp := rec.Records()[0]
		if sp.Name != http.MethodGet {
			t.Errorf("name = %q, want GET", sp.Name)
		}
		if v, _ := tracestest.Attr(sp, "http.request.method"); v != http.MethodGet {
			t.Errorf("http.request.method = %v, want GET", v)
		}
		if _, ok := tracestest.Attr(sp, "http.request.method_original"); ok {
			t.Error("unexpected http.request.method_original for empty method")
		}
		if v, _ := tracestest.Attr(sp, "server.port"); v != int64(80) {
			t.Errorf("server.port = %v, want 80", v)
		}
	})

	t.Run("unknown Method normalizes to _OTHER with method_original and HTTP span name", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), "PURGE", "https://cdn.example.com/cache", nil)
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		sp := rec.Records()[0]
		if sp.Name != "HTTP" {
			t.Errorf("name = %q, want HTTP", sp.Name)
		}
		if v, _ := tracestest.Attr(sp, "http.request.method"); v != "_OTHER" {
			t.Errorf("http.request.method = %v, want _OTHER", v)
		}
		if v, _ := tracestest.Attr(sp, "http.request.method_original"); v != "PURGE" {
			t.Errorf("http.request.method_original = %v, want PURGE", v)
		}
		if v, _ := tracestest.Attr(sp, "server.port"); v != int64(443) {
			t.Errorf("server.port = %v, want 443", v)
		}
	})

	t.Run("nil req.URL does not panic", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req := &http.Request{Method: http.MethodGet}
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		sp := rec.Records()[0]
		if _, ok := tracestest.Attr(sp, "url.full"); ok {
			t.Error("unexpected url.full when req.URL is nil")
		}
		if _, ok := tracestest.Attr(sp, "server.address"); ok {
			t.Error("unexpected server.address when req.URL and req.Host are empty")
		}
	})

	t.Run("req.Host overrides req.URL.Host and fills default port", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://10.0.0.1:8443/v1", nil)
		req.Host = "virtual.example.com"
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "server.address"); v != "virtual.example.com" {
			t.Errorf("server.address = %v, want virtual.example.com", v)
		}
		if v, _ := tracestest.Attr(sp, "server.port"); v != int64(443) {
			t.Errorf("server.port = %v, want 443", v)
		}
	})

	t.Run("empty req.Host falls back to req.URL.Host", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://fallback.example.com:8443/v1", nil)
		req.Host = ""
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "server.address"); v != "fallback.example.com" {
			t.Errorf("server.address = %v, want fallback.example.com", v)
		}
		if v, _ := tracestest.Attr(sp, "server.port"); v != int64(8443) {
			t.Errorf("server.port = %v, want 8443", v)
		}
	})

	t.Run("url.full redacts userinfo and sensitive query params", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		base := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base)
		raw := "https://alice:secret@example.com/dl?a=1&X-Amz-Signature=s1&X-Amz-Credential=c1&X-Amz-Security-Token=t1&sig=s2&X-Goog-Signature=g1&%73ig=enc&flag&b=2"
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		want := "https://REDACTED:REDACTED@example.com/dl?a=1&X-Amz-Signature=REDACTED&X-Amz-Credential=REDACTED&X-Amz-Security-Token=REDACTED&sig=REDACTED&X-Goog-Signature=REDACTED&%73ig=REDACTED&flag&b=2"
		if v, _ := tracestest.Attr(rec.Records()[0], "url.full"); v != want {
			t.Fatalf("url.full = %q,\nwant       %q", v, want)
		}
	})

	t.Run("InjectTraceContext nil/invalid and Header preservation", func(t *testing.T) {
		validRef := traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{2}, Sampled: true}
		if got := httptraces.InjectTraceContext(nil, validRef); got != nil {
			t.Fatalf("InjectTraceContext(nil) = %v, want nil", got)
		}
		orig := &http.Request{Header: http.Header{"X-Keep": {"1"}}}
		if got := httptraces.InjectTraceContext(orig, traces.SpanRef{}); got != orig {
			t.Fatal("invalid ref should return req unchanged")
		}
		if orig.Header.Get(tracecontext.ParentHeader) != "" {
			t.Fatal("invalid ref mutated req.Header")
		}

		// When non-empty Header is injected via Transport, caller's map is never mutated.
		rec := &tracestest.Recorder{}
		var downstreamKeep, downstreamTP string
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			downstreamKeep = r.Header.Get("X-Keep")
			downstreamTP = r.Header.Get(tracecontext.ParentHeader)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base).WithInject(httptraces.InjectTraceContext)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
		req.Header.Set("X-Keep", "yes")
		if err := roundTripClose(tr, req); err != nil {
			t.Fatal(err)
		}
		if downstreamKeep != "yes" || downstreamTP == "" {
			t.Fatalf("downstream headers: keep=%q tp=%q", downstreamKeep, downstreamTP)
		}
		if req.Header.Get(tracecontext.ParentHeader) != "" {
			t.Fatal("caller's req.Header was mutated")
		}
	})

	t.Run("WithInject can skip third-party hosts or replace request", func(t *testing.T) {
		type key struct{}
		rec := &tracestest.Recorder{}
		var seenVal any
		var seenTP string
		base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenVal = r.Context().Value(key{})
			seenTP = r.Header.Get(tracecontext.ParentHeader)
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		})
		tr := httptraces.NewTransport(traces.New(rec), base).WithInject(func(r *http.Request, ref traces.SpanRef) *http.Request {
			if r.URL.Host == "thirdparty.example" {
				return r // skip without cloning Header
			}
			r = httptraces.InjectTraceContext(r, ref)
			return r.WithContext(context.WithValue(r.Context(), key{}, "injected"))
		})

		extReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://thirdparty.example/a", nil)
		if err := roundTripClose(tr, extReq); err != nil {
			t.Fatal(err)
		}
		if seenTP != "" || seenVal != nil {
			t.Fatalf("thirdparty got tp=%q val=%v, want empty/nil", seenTP, seenVal)
		}

		intReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://internal.example/a", nil)
		if err := roundTripClose(tr, intReq); err != nil {
			t.Fatal(err)
		}
		if seenTP == "" || seenVal != "injected" {
			t.Fatalf("internal got tp=%q val=%v, want non-empty/injected", seenTP, seenVal)
		}
	})

	t.Run("nil response, panic, Goexit, and long percent query key", func(t *testing.T) {
		// 1. Misbehaving RoundTripper returning (nil, nil) ends span without panicking.
		rec := &tracestest.Recorder{}
		trNil := httptraces.NewTransport(traces.New(rec), roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, nil
		})).WithBodySize(true)
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/nilresp", nil)
		if resp, err := trNil.RoundTrip(req); resp != nil || err != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			t.Fatalf("RoundTrip = (%v, %v), want (nil, nil)", resp, err)
		}
		if len(rec.Records()) != 1 {
			t.Fatalf("got %d spans for nil resp, want 1", len(rec.Records()))
		}

		// 2. Panic in base.RoundTrip ends span with error.type=panic and re-panics.
		rec.Reset()
		trPanic := httptraces.NewTransport(traces.New(rec), roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_, _ = io.ReadAll(r.Body)
			panic("rt boom")
		})).WithBodySize(true)
		reqP, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/panic", strings.NewReader("abc"))
		var panicVal any
		func() {
			defer func() { panicVal = recover() }()
			_ = roundTripClose(trPanic, reqP)
		}()
		if panicVal != "rt boom" {
			t.Fatalf("panicVal = %v, want rt boom", panicVal)
		}
		sp := rec.Records()[0]
		if v, _ := tracestest.Attr(sp, "error.type"); v != "panic" || sp.Err == nil {
			t.Fatalf("panic span error.type=%v err=%v", v, sp.Err)
		}
		if v, _ := tracestest.Attr(sp, "http.request.body.size"); v != int64(3) {
			t.Fatalf("http.request.body.size = %v, want 3", v)
		}

		// 3. runtime.Goexit inside base.RoundTrip ends span cleanly without panic error.
		rec.Reset()
		trGoexit := httptraces.NewTransport(traces.New(rec), roundTripFunc(func(*http.Request) (*http.Response, error) {
			runtime.Goexit()
			return nil, nil
		}))
		var wg sync.WaitGroup
		wg.Go(func() {
			reqG, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/goexit", nil)
			_ = roundTripClose(trGoexit, reqG)
		})
		wg.Wait()
		if recs := rec.Records(); len(recs) != 1 || recs[0].Err != nil {
			t.Fatalf("Goexit spans = %+v, want 1 span with nil err", recs)
		}

		// 4. Long query key (>60 bytes) containing '%' is left intact without unescaping.
		rec.Reset()
		trOK := httptraces.NewTransport(traces.New(rec), roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}))
		longKey := strings.Repeat("a", 65) + "%20"
		reqL, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/?"+longKey+"=1", nil)
		if err := roundTripClose(trOK, reqL); err != nil {
			t.Fatal(err)
		}
		if v, _ := tracestest.Attr(rec.Records()[0], "url.full"); v != "http://example.com/?"+longKey+"=1" {
			t.Fatalf("url.full = %v", v)
		}
	})
}
