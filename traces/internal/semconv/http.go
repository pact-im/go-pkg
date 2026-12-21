package semconv

import (
	"strconv"
	"strings"
)

// HTTP, URL, and user-agent OpenTelemetry semantic convention attribute keys.
const (
	AttrHTTPRequestMethod         = "http.request.method"
	AttrHTTPRequestMethodOriginal = "http.request.method_original"
	AttrHTTPResponseStatusCode    = "http.response.status_code"
	AttrHTTPRequestBodySize       = "http.request.body.size"
	AttrHTTPResponseBodySize      = "http.response.body.size"
	AttrHTTPRoute                 = "http.route"
	AttrURLPath                   = "url.path"
	AttrURLQuery                  = "url.query"
	AttrURLFull                   = "url.full"
	AttrURLScheme                 = "url.scheme"
	AttrUserAgentOriginal         = "user_agent.original"
)

// Standard HTTP and URL semantic convention values.
const (
	URLSchemeHTTP  = "http"
	URLSchemeHTTPS = "https"

	HTTPMethodConnect = "CONNECT"
	HTTPMethodDelete  = "DELETE"
	HTTPMethodGet     = "GET"
	HTTPMethodHead    = "HEAD"
	HTTPMethodOptions = "OPTIONS"
	HTTPMethodPatch   = "PATCH"
	HTTPMethodPost    = "POST"
	HTTPMethodPut     = "PUT"
	HTTPMethodQuery   = "QUERY"
	HTTPMethodTrace   = "TRACE"

	// HTTPMethodOtherSpanName is the span name prefix used when
	// http.request.method is normalized to [ValueOther].
	HTTPMethodOtherSpanName = "HTTP"

	HTTPProtocolVersion10 = "1.0"
	HTTPProtocolVersion11 = "1.1"
	HTTPProtocolVersion2  = "2"
	HTTPProtocolVersion3  = "3"

	// RedactedValue is the replacement string specified by OTel URL
	// sanitization conventions for redacted credentials and sensitive query
	// parameters.
	RedactedValue = "REDACTED"
)

// IsKnownHTTPMethod reports whether method is one of the case-sensitive HTTP
// methods defined by OpenTelemetry HTTP semantic conventions (RFC 9110,
// RFC 5789 PATCH, and QUERY).
func IsKnownHTTPMethod(method string) bool {
	switch method {
	case HTTPMethodGet,
		HTTPMethodPost,
		HTTPMethodPut,
		HTTPMethodDelete,
		HTTPMethodPatch,
		HTTPMethodHead,
		HTTPMethodOptions,
		HTTPMethodConnect,
		HTTPMethodTrace,
		HTTPMethodQuery:
		return true
	default:
		return false
	}
}

// HTTPProtocolVersion formats an HTTP major/minor protocol version according to
// OpenTelemetry network.protocol.version conventions ("1.0", "1.1", "2", "3").
func HTTPProtocolVersion(major, minor int) string {
	switch {
	case major == 1 && minor == 0:
		return HTTPProtocolVersion10
	case major == 1 && minor == 1:
		return HTTPProtocolVersion11
	case major == 2 && minor == 0:
		return HTTPProtocolVersion2
	case major == 3 && minor == 0:
		return HTTPProtocolVersion3
	case major > 0 && minor >= 0:
		return strconv.Itoa(major) + "." + strconv.Itoa(minor)
	default:
		return ""
	}
}

// HTTPDefaultPort returns the default TCP port for http (80) or https (443),
// matching scheme case-insensitively, or 0 for other schemes.
func HTTPDefaultPort(scheme string) int {
	switch scheme {
	case URLSchemeHTTP:
		return 80
	case URLSchemeHTTPS:
		return 443
	}
	switch {
	case strings.EqualFold(scheme, URLSchemeHTTP):
		return 80
	case strings.EqualFold(scheme, URLSchemeHTTPS):
		return 443
	default:
		return 0
	}
}

// IsSensitiveURLQueryParam reports whether key matches one of the default
// case-sensitive sensitive query parameters specified by OpenTelemetry url.full
// sanitization conventions.
func IsSensitiveURLQueryParam(key string) bool {
	switch key {
	case "X-Amz-Signature",
		"X-Amz-Credential",
		"X-Amz-Security-Token",
		"sig",
		"X-Goog-Signature":
		return true
	default:
		return false
	}
}
