package otlptraces

import (
	"fmt"
	"net/http"
	"strconv"
	"time"
)

const headerRetryAfter = "Retry-After"

// HTTPError is returned by [Exporter.Export] when the collector responds with a
// non-2xx HTTP status code.
type HTTPError struct {
	// StatusCode is the HTTP response status code.
	StatusCode int
	// Header is the HTTP response header.
	Header http.Header
	// Body is a prefix of the response body (up to 4 KiB).
	Body string
}

// Error implements the error interface.
func (e *HTTPError) Error() string {
	return fmt.Sprintf("otlptraces: HTTP %d: %s", e.StatusCode, e.Body)
}

// Retryable reports whether the OTLP specification permits retrying the
// request (429, 502, 503, 504).
func (e *HTTPError) Retryable() bool {
	switch e.StatusCode {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// RetryAfter parses the Retry-After response header relative to now.
// It returns 0 if the header is absent, invalid, or not in the future.
func (e *HTTPError) RetryAfter(now time.Time) time.Duration {
	ra := e.Header.Get(headerRetryAfter)
	if ra == "" {
		return 0
	}
	if secs, err := strconv.Atoi(ra); err == nil {
		if secs > 0 {
			return time.Duration(secs) * time.Second
		}
		return 0
	}
	if t, err := http.ParseTime(ra); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}
