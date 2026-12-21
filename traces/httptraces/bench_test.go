package httptraces_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/httptraces"
)

type noopResponseWriter struct {
	header http.Header
}

func (w *noopResponseWriter) Header() http.Header         { return w.header }
func (w *noopResponseWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *noopResponseWriter) WriteHeader(int)             {}

// stdResponseWriter mimics net/http's real *http.response capability set.
type stdResponseWriter struct {
	noopResponseWriter
}

func (w *stdResponseWriter) Flush()                            {}
func (w *stdResponseWriter) FlushError() error                 { return nil }
func (w *stdResponseWriter) WriteString(s string) (int, error) { return len(s), nil }
func (w *stdResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	return io.Copy(io.Discard, r)
}

func BenchmarkHandler(b *testing.B) {
	noop := traces.HandlerFunc(func(context.Context, traces.Record) error { return nil })
	okBody := []byte("ok")
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(okBody)
	})
	rw := &noopResponseWriter{header: make(http.Header)}
	stdRW := &stdResponseWriter{header: make(http.Header)}

	b.Run("Default", func(b *testing.B) {
		h := httptraces.NewHandler(traces.New(noop), inner)
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/users/42", nil)
		b.ReportAllocs()
		for b.Loop() {
			h.ServeHTTP(rw, req)
		}
	})

	b.Run("WithStandardInterfaces", func(b *testing.B) {
		h := httptraces.NewHandler(traces.New(noop), inner)
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/users/42?page=2&sort=asc", nil)
		b.ReportAllocs()
		for b.Loop() {
			h.ServeHTTP(stdRW, req)
		}
	})

	b.Run("WithSpanInit", func(b *testing.B) {
		h := httptraces.NewHandler(traces.New(noop), inner).
			WithSpanInit(func(_ *http.Request, s *traces.SpanInit) {
				s.SetAttrs(traces.String("tenant", "acme"))
			})
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/users/42", nil)
		b.ReportAllocs()
		for b.Loop() {
			h.ServeHTTP(rw, req)
		}
	})

	b.Run("WithBodySize", func(b *testing.B) {
		h := httptraces.NewHandler(traces.New(noop), inner).WithBodySize(true)
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/users/42", http.NoBody)
		b.ReportAllocs()
		for b.Loop() {
			h.ServeHTTP(rw, req)
		}
	})

	b.Run("WithRoute", func(b *testing.B) {
		mux := http.NewServeMux()
		mux.Handle("GET /users/{id}", inner)
		h := httptraces.NewHandler(traces.New(noop), mux)
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/users/42", nil)
		b.ReportAllocs()
		for b.Loop() {
			h.ServeHTTP(rw, req)
		}
	})

	b.Run("Unsampled", func(b *testing.B) {
		h := httptraces.NewHandler(traces.New(noop).WithSampler(traces.NeverSample()), inner)
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/users/42", nil)
		b.ReportAllocs()
		for b.Loop() {
			h.ServeHTTP(rw, req)
		}
	})

	b.Run("Discard", func(b *testing.B) {
		h := httptraces.NewHandler(traces.New(traces.DiscardHandler()), inner)
		req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/users/42", nil)
		b.ReportAllocs()
		for b.Loop() {
			h.ServeHTTP(rw, req)
		}
	})
}

func BenchmarkTransport(b *testing.B) {
	noop := traces.HandlerFunc(func(context.Context, traces.Record) error { return nil })
	okResp := &http.Response{
		StatusCode: http.StatusOK,
		ProtoMajor: 1,
		ProtoMinor: 1,
		Body:       http.NoBody,
	}
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return okResp, nil
	})

	b.Run("Default", func(b *testing.B) {
		rt := httptraces.NewTransport(traces.New(noop), base)
		req, _ := http.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/x", nil)
		b.ReportAllocs()
		for b.Loop() {
			resp, _ := rt.RoundTrip(req)
			_ = resp.Body.Close()
		}
	})

	b.Run("WithResponseBody", func(b *testing.B) {
		payload := []byte("hello world")
		var reader bytes.Reader
		bodyBase := roundTripFunc(func(*http.Request) (*http.Response, error) {
			reader.Reset(payload)
			return &http.Response{
				StatusCode: http.StatusOK,
				ProtoMajor: 1,
				ProtoMinor: 1,
				Body:       io.NopCloser(&reader),
			}, nil
		})
		rt := httptraces.NewTransport(traces.New(noop), bodyBase).WithBodySize(true)
		req, _ := http.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/x", nil)
		var scratch [32]byte
		b.ReportAllocs()
		for b.Loop() {
			resp, _ := rt.RoundTrip(req)
			for {
				if _, err := resp.Body.Read(scratch[:]); err != nil {
					break
				}
			}
			_ = resp.Body.Close()
		}
	})

	b.Run("RedactURL", func(b *testing.B) {
		rt := httptraces.NewTransport(traces.New(noop), base)
		req, _ := http.NewRequestWithContext(b.Context(), http.MethodGet, "https://user:pass@example.com/dl?a=1&b=2&c=3&sig=secret&d=4", nil)
		b.ReportAllocs()
		for b.Loop() {
			resp, _ := rt.RoundTrip(req)
			_ = resp.Body.Close()
		}
	})

	b.Run("WithInjectAndBodySize", func(b *testing.B) {
		rt := httptraces.NewTransport(traces.New(noop), base).
			WithInject(httptraces.InjectTraceContext).
			WithBodySize(true)
		req, _ := http.NewRequestWithContext(b.Context(), http.MethodPost, "http://example.com/x", io.NopCloser(bytes.NewReader(nil)))
		b.ReportAllocs()
		for b.Loop() {
			resp, _ := rt.RoundTrip(req)
			_ = resp.Body.Close()
		}
	})

	b.Run("WithInjectSkipHost", func(b *testing.B) {
		rt := httptraces.NewTransport(traces.New(noop), base).
			WithInject(func(r *http.Request, _ traces.SpanRef) *http.Request { return r })
		req, _ := http.NewRequestWithContext(b.Context(), http.MethodGet, "http://thirdparty.example/x", nil)
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Accept", "application/json")
		b.ReportAllocs()
		for b.Loop() {
			resp, _ := rt.RoundTrip(req)
			_ = resp.Body.Close()
		}
	})

	b.Run("Unsampled", func(b *testing.B) {
		rt := httptraces.NewTransport(traces.New(noop).WithSampler(traces.NeverSample()), base)
		req, _ := http.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/x?a=1", nil)
		b.ReportAllocs()
		for b.Loop() {
			resp, _ := rt.RoundTrip(req)
			_ = resp.Body.Close()
		}
	})

	b.Run("Discard", func(b *testing.B) {
		rt := httptraces.NewTransport(traces.New(traces.DiscardHandler()), base)
		req, _ := http.NewRequestWithContext(b.Context(), http.MethodGet, "http://example.com/x?a=1", nil)
		b.ReportAllocs()
		for b.Loop() {
			resp, _ := rt.RoundTrip(req)
			_ = resp.Body.Close()
		}
	})
}
