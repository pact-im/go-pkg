package otlptraces_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/otlptraces"
)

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
			client := clientForHandler(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "err", tt.code)
			})
			exp := &otlptraces.Exporter{
				Client:   client,
				Endpoint: "http://collector.test/v1/traces",
			}
			err := exp.Export(t.Context(), []traces.Record{{Name: "op"}})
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
