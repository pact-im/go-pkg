package otlptraces_test

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.pact.im/x/httpclient"
	"go.pact.im/x/traces"
	"go.pact.im/x/traces/otlptraces"
)

type handlerClient http.HandlerFunc

func (f handlerClient) Do(r *http.Request) (*http.Response, error) {
	rw := httptest.NewRecorder()
	f(rw, r)
	return rw.Result(), nil
}

var _ httpclient.Client = (handlerClient)(nil)

func TestHTTPError_Retryable(t *testing.T) {
	tests := []struct {
		name string
		code int
		want bool
	}{
		{
			name: "400 bad request",
			code: http.StatusBadRequest,
			want: false,
		},
		{
			name: "401 unauthorized",
			code: http.StatusUnauthorized,
			want: false,
		},
		{
			name: "429 too many requests",
			code: http.StatusTooManyRequests,
			want: true,
		},
		{
			name: "500 internal server error",
			code: http.StatusInternalServerError,
			want: false,
		},
		{
			name: "502 bad gateway",
			code: http.StatusBadGateway,
			want: true,
		},
		{
			name: "503 service unavailable",
			code: http.StatusServiceUnavailable,
			want: true,
		},
		{
			name: "504 gateway timeout",
			code: http.StatusGatewayTimeout,
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := handlerClient(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "err", tt.code)
			})
			exp := &otlptraces.Exporter{
				Client:   client,
				Endpoint: "http://collector.test/v1/traces",
			}
			n, err := exp.Export(t.Context(), []traces.Record{{Name: "op"}})
			if n != 0 {
				t.Fatalf("exported = %d, want 0", n)
			}
			herr, ok := errors.AsType[*otlptraces.HTTPError](err)
			if !ok {
				t.Fatalf("expected *HTTPError, got %T: %v", err, err)
			}
			if herr.StatusCode != tt.code || herr.Retryable() != tt.want {
				t.Fatalf(
					"status=%d retryable=%v, want %v",
					herr.StatusCode,
					herr.Retryable(),
					tt.want,
				)
			}
			if herr.Error() == "" {
				t.Fatal("expected non-empty Error() string")
			}
		})
	}
}

func TestHTTPError_RetryAfter(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		header string
		want   time.Duration
	}{
		{
			name:   "absent",
			header: "",
			want:   0,
		},
		{
			name:   "delta seconds",
			header: "12",
			want:   12 * time.Second,
		},
		{
			name:   "zero seconds",
			header: "0",
			want:   0,
		},
		{
			name:   "negative seconds",
			header: "-5",
			want:   0,
		},
		{
			name:   "http date future",
			header: now.Add(30 * time.Second).Format(http.TimeFormat),
			want:   30 * time.Second,
		},
		{
			name:   "http date past",
			header: now.Add(-10 * time.Second).Format(http.TimeFormat),
			want:   0,
		},
		{
			name:   "overflow seconds capped",
			header: "9223372037",
			want:   time.Duration(math.MaxInt64),
		},
		{
			name:   "huge seconds above MaxInt64 capped",
			header: "100000000000000000000",
			want:   time.Duration(math.MaxInt64),
		},
		{
			name:   "leading plus rejected",
			header: "+5",
			want:   0,
		},
		{
			name:   "huge digits with trailing garbage rejected",
			header: "100000000000000000000abc",
			want:   0,
		},
		{
			name:   "invalid",
			header: "not-a-date",
			want:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := http.Header{}
			if tt.header != "" {
				h.Set("Retry-After", tt.header)
			}
			herr := &otlptraces.HTTPError{
				StatusCode: http.StatusTooManyRequests,
				Header:     h,
			}
			if got := herr.RetryAfter(now); got != tt.want {
				t.Fatalf("RetryAfter = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHTTPError_EmptyBodyErrorString(t *testing.T) {
	herr := &otlptraces.HTTPError{StatusCode: http.StatusServiceUnavailable}
	if got := herr.Error(); got != "otlptraces: HTTP 503" {
		t.Fatalf("Error() = %q, want %q", got, "otlptraces: HTTP 503")
	}

	ps := &otlptraces.PartialSuccessError{}
	if got := ps.Error(); got != "otlptraces: partial success" {
		t.Fatalf("zero PartialSuccessError.Error() = %q, want %q", got, "otlptraces: partial success")
	}
}
