package otlptraces

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"google.golang.org/genproto/googleapis/rpc/status"
)

const headerRetryAfter = "Retry-After"

// HTTPError is returned by [Exporter.Export] when the collector responds with a
// non-2xx HTTP status code.
type HTTPError struct {
	// StatusCode is the HTTP response status code.
	StatusCode int
	// Header is the HTTP response header.
	Header http.Header
	// Body is a prefix of the response body (up to 4 KiB). It is populated even
	// when Status is non-nil (while Error formats Status when present).
	Body string
	// Status is the decoded google.rpc.Status from a protobuf error response,
	// or nil if the response body was not a protobuf Status message.
	Status *status.Status
}

// Error implements the error interface.
func (e *HTTPError) Error() string {
	if e.Status != nil {
		if msg := e.Status.GetMessage(); msg != "" {
			return fmt.Sprintf("otlptraces: HTTP %d: %s", e.StatusCode, msg)
		}
		return fmt.Sprintf("otlptraces: HTTP %d: rpc status code %d", e.StatusCode, e.Status.GetCode())
	}
	if e.Body == "" {
		return fmt.Sprintf("otlptraces: HTTP %d", e.StatusCode)
	}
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

// RetryAfter parses the Retry-After response header (RFC 9110 delta-seconds or
// HTTP-date) relative to now.
//
// It is safe when Header is nil and returns 0 if the header is absent, invalid,
// or not in the future. Very large values saturate to [math.MaxInt64]; callers
// should apply an upper bound before sleeping.
func (e *HTTPError) RetryAfter(now time.Time) time.Duration {
	ra := e.Header.Get(headerRetryAfter)
	if ra == "" {
		return 0
	}
	if isASCIIDigits(ra) {
		const maxSecs = uint64(math.MaxInt64 / time.Second)
		secs, err := strconv.ParseUint(ra, 10, 64)
		if err != nil || secs >= maxSecs {
			return time.Duration(math.MaxInt64)
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(ra); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func isASCIIDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// PartialSuccessError is returned by [Exporter.Export] when the collector
// responds with HTTP 2xx and reports rejected spans or a warning message in
// ExportTracePartialSuccess.
//
// RejectedSpans may be 0 when the collector returns a warning-only Message (in
// which case Export returns len(batch) together with *PartialSuccessError).
// Per the OTLP specification, callers should not retry the batch.
type PartialSuccessError struct {
	// RejectedSpans is the number of spans rejected by the collector.
	RejectedSpans int64
	// Message is the human-readable warning or error message from the collector.
	Message string
}

// Error implements the error interface.
func (e *PartialSuccessError) Error() string {
	switch {
	case e.RejectedSpans > 0 && e.Message != "":
		return fmt.Sprintf("otlptraces: partial success: %d spans rejected: %s", e.RejectedSpans, e.Message)
	case e.RejectedSpans > 0:
		return fmt.Sprintf("otlptraces: partial success: %d spans rejected", e.RejectedSpans)
	case e.Message != "":
		return fmt.Sprintf("otlptraces: partial success: %s", e.Message)
	default:
		return "otlptraces: partial success"
	}
}
