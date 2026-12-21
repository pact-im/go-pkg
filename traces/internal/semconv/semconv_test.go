package semconv_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	otelsemconv "go.opentelemetry.io/otel/semconv/v1.43.0"

	"go.pact.im/x/traces/internal/semconv"
)

func TestMatchesOTelSemconvV143(t *testing.T) {
	if semconv.SchemaURL != otelsemconv.SchemaURL {
		t.Errorf("SchemaURL = %q, want %q", semconv.SchemaURL, otelsemconv.SchemaURL)
	}

	checks := []struct {
		name string
		got  string
		want string
	}{
		// Shared network / server / client / error keys
		{"AttrServerAddress", semconv.AttrServerAddress, string(otelsemconv.ServerAddressKey)},
		{"AttrServerPort", semconv.AttrServerPort, string(otelsemconv.ServerPortKey)},
		{"AttrClientAddress", semconv.AttrClientAddress, string(otelsemconv.ClientAddressKey)},
		{"AttrNetworkPeerAddress", semconv.AttrNetworkPeerAddress, string(otelsemconv.NetworkPeerAddressKey)},
		{"AttrNetworkPeerPort", semconv.AttrNetworkPeerPort, string(otelsemconv.NetworkPeerPortKey)},
		{"AttrNetworkProtocolVersion", semconv.AttrNetworkProtocolVersion, string(otelsemconv.NetworkProtocolVersionKey)},
		{"AttrErrorType", semconv.AttrErrorType, string(otelsemconv.ErrorTypeKey)},
		{"ValueOther", semconv.ValueOther, otelsemconv.ErrorTypeOther.Value.AsString()},

		// HTTP / URL / User-Agent keys and values
		{"AttrHTTPRequestMethod", semconv.AttrHTTPRequestMethod, string(otelsemconv.HTTPRequestMethodKey)},
		{"AttrHTTPRequestMethodOriginal", semconv.AttrHTTPRequestMethodOriginal, string(otelsemconv.HTTPRequestMethodOriginalKey)},
		{"AttrHTTPResponseStatusCode", semconv.AttrHTTPResponseStatusCode, string(otelsemconv.HTTPResponseStatusCodeKey)},
		{"AttrHTTPRequestBodySize", semconv.AttrHTTPRequestBodySize, string(otelsemconv.HTTPRequestBodySizeKey)},
		{"AttrHTTPResponseBodySize", semconv.AttrHTTPResponseBodySize, string(otelsemconv.HTTPResponseBodySizeKey)},
		{"AttrHTTPRoute", semconv.AttrHTTPRoute, string(otelsemconv.HTTPRouteKey)},
		{"AttrURLPath", semconv.AttrURLPath, string(otelsemconv.URLPathKey)},
		{"AttrURLQuery", semconv.AttrURLQuery, string(otelsemconv.URLQueryKey)},
		{"AttrURLFull", semconv.AttrURLFull, string(otelsemconv.URLFullKey)},
		{"AttrURLScheme", semconv.AttrURLScheme, string(otelsemconv.URLSchemeKey)},
		{"AttrUserAgentOriginal", semconv.AttrUserAgentOriginal, string(otelsemconv.UserAgentOriginalKey)},
		{"HTTPMethodConnect", semconv.HTTPMethodConnect, otelsemconv.HTTPRequestMethodConnect.Value.AsString()},
		{"HTTPMethodDelete", semconv.HTTPMethodDelete, otelsemconv.HTTPRequestMethodDelete.Value.AsString()},
		{"HTTPMethodGet", semconv.HTTPMethodGet, otelsemconv.HTTPRequestMethodGet.Value.AsString()},
		{"HTTPMethodHead", semconv.HTTPMethodHead, otelsemconv.HTTPRequestMethodHead.Value.AsString()},
		{"HTTPMethodOptions", semconv.HTTPMethodOptions, otelsemconv.HTTPRequestMethodOptions.Value.AsString()},
		{"HTTPMethodPatch", semconv.HTTPMethodPatch, otelsemconv.HTTPRequestMethodPatch.Value.AsString()},
		{"HTTPMethodPost", semconv.HTTPMethodPost, otelsemconv.HTTPRequestMethodPost.Value.AsString()},
		{"HTTPMethodPut", semconv.HTTPMethodPut, otelsemconv.HTTPRequestMethodPut.Value.AsString()},
		{"HTTPMethodQuery", semconv.HTTPMethodQuery, otelsemconv.HTTPRequestMethodQuery.Value.AsString()},
		{"HTTPMethodTrace", semconv.HTTPMethodTrace, otelsemconv.HTTPRequestMethodTrace.Value.AsString()},
		{"HTTPMethodOther", semconv.ValueOther, otelsemconv.HTTPRequestMethodOther.Value.AsString()},

		// RPC keys and values
		{"AttrRPCSystemName", semconv.AttrRPCSystemName, string(otelsemconv.RPCSystemNameKey)},
		{"AttrRPCMethod", semconv.AttrRPCMethod, string(otelsemconv.RPCMethodKey)},
		{"AttrRPCResponseStatusCode", semconv.AttrRPCResponseStatusCode, string(otelsemconv.RPCResponseStatusCodeKey)},
		{"RPCSystemGRPC", semconv.RPCSystemGRPC, otelsemconv.RPCSystemNameGRPC.Value.AsString()},

		// DB keys and values
		{"AttrDBSystemName", semconv.AttrDBSystemName, string(otelsemconv.DBSystemNameKey)},
		{"AttrDBNamespace", semconv.AttrDBNamespace, string(otelsemconv.DBNamespaceKey)},
		{"AttrDBOperationName", semconv.AttrDBOperationName, string(otelsemconv.DBOperationNameKey)},
		{"AttrDBQueryText", semconv.AttrDBQueryText, string(otelsemconv.DBQueryTextKey)},
		{"AttrDBQuerySummary", semconv.AttrDBQuerySummary, string(otelsemconv.DBQuerySummaryKey)},
		{"AttrDBCollectionName", semconv.AttrDBCollectionName, string(otelsemconv.DBCollectionNameKey)},
		{"AttrDBOperationBatchSize", semconv.AttrDBOperationBatchSize, string(otelsemconv.DBOperationBatchSizeKey)},
		{"AttrDBResponseReturnedRows", semconv.AttrDBResponseReturnedRows, string(otelsemconv.DBResponseReturnedRowsKey)},
		{"AttrDBResponseStatusCode", semconv.AttrDBResponseStatusCode, string(otelsemconv.DBResponseStatusCodeKey)},
		{"DBSystemPostgreSQL", semconv.DBSystemPostgreSQL, otelsemconv.DBSystemNamePostgreSQL.Value.AsString()},

		// Resource keys and values
		{"AttrTelemetrySDKName", semconv.AttrTelemetrySDKName, string(otelsemconv.TelemetrySDKNameKey)},
		{"AttrTelemetrySDKLanguage", semconv.AttrTelemetrySDKLanguage, string(otelsemconv.TelemetrySDKLanguageKey)},
		{"AttrTelemetrySDKVersion", semconv.AttrTelemetrySDKVersion, string(otelsemconv.TelemetrySDKVersionKey)},
		{"AttrProcessRuntimeName", semconv.AttrProcessRuntimeName, string(otelsemconv.ProcessRuntimeNameKey)},
		{"AttrProcessRuntimeVersion", semconv.AttrProcessRuntimeVersion, string(otelsemconv.ProcessRuntimeVersionKey)},
		{"TelemetrySDKLanguageGo", semconv.TelemetrySDKLanguageGo, otelsemconv.TelemetrySDKLanguageGo.Value.AsString()},
	}

	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %q, want %q", c.name, c.got, c.want)
		}
	}
}

type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "i/o timeout" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }

type ptrNetError struct{ timeout bool }

func (e *ptrNetError) Error() string   { return "ptr net err" }
func (e *ptrNetError) Timeout() bool   { return e.timeout }
func (e *ptrNetError) Temporary() bool { return false }

type customValError struct{}

func (customValError) Error() string { return "val" }

type uncomparableError []string

func (uncomparableError) Error() string { return "uncomparable" }

func TestErrorType(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "nil error",
			err:  nil,
			want: "_OTHER",
		},
		{
			name: "context.Canceled",
			err:  context.Canceled,
			want: "context.Canceled",
		},
		{
			name: "wrapped context.Canceled",
			err:  fmt.Errorf("wrapped: %w", context.Canceled),
			want: "context.Canceled",
		},
		{
			name: "context.DeadlineExceeded",
			err:  context.DeadlineExceeded,
			want: "context.DeadlineExceeded",
		},
		{
			name: "wrapped context.DeadlineExceeded",
			err:  fmt.Errorf("wrapped: %w", context.DeadlineExceeded),
			want: "context.DeadlineExceeded",
		},
		{
			name: "net.Error timeout",
			err:  timeoutNetError{},
			want: "timeout",
		},
		{
			name: "wrapped net.Error timeout",
			err:  fmt.Errorf("dial: %w", timeoutNetError{}),
			want: "timeout",
		},
		{
			name: "wrapped typed nil net.Error does not panic",
			err:  fmt.Errorf("dial: %w", (*ptrNetError)(nil)),
			want: "fmt.wrapError",
		},
		{
			name: "non-timeout net.Error falls through",
			err:  &ptrNetError{timeout: false},
			want: "go.pact.im/x/traces/internal/semconv_test.ptrNetError",
		},
		{
			name: "unnamed error type falls back to Type.String",
			err:  struct{ error }{errors.New("anon")},
			want: "struct { error }",
		},
		{
			name: "pointer error dereferenced to PkgPath.Name",
			err:  &net.OpError{Op: "dial", Net: "tcp", Err: io.EOF},
			want: "net.OpError",
		},
		{
			name: "typed nil net.Error does not panic",
			err:  (*net.OpError)(nil),
			want: "net.OpError",
		},
		{
			name: "value error PkgPath.Name",
			err:  customValError{},
			want: "go.pact.im/x/traces/internal/semconv_test.customValError",
		},
		{
			name: "uncomparable slice error does not panic",
			err:  uncomparableError{"a"},
			want: "go.pact.im/x/traces/internal/semconv_test.uncomparableError",
		},
		{
			name: "errors.New",
			err:  errors.New("boom"),
			want: "errors.errorString",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := semconv.ErrorType(tt.err); got != tt.want {
				t.Fatalf("ErrorType = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSplitHostPort(t *testing.T) {
	tests := []struct {
		in       string
		wantHost string
		wantPort int
	}{
		{"", "", 0},
		{":1", "", 0},
		{"[]:80", "", 0},
		{"example.com", "example.com", 0},
		{"example.com:8080", "example.com", 8080},
		{"example.com:65535", "example.com", 65535},
		{"example.com:65536", "example.com", 0},
		{"example.com:70000", "example.com", 0},
		{"example.com:+80", "example.com", 0},
		{"example.com:0", "example.com", 0},
		{"example.com:-1", "example.com", 0},
		{"example.com:", "example.com", 0},
		{"example.com:abc", "example.com", 0},
		{"[2001:db8::1]", "2001:db8::1", 0},
		{"[2001:db8::1]:443", "2001:db8::1", 443},
		{"2001:db8::1", "2001:db8::1", 0},
		{"[bad:addr", "[bad:addr", 0},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			host, port := semconv.SplitHostPort(tt.in)
			if host != tt.wantHost || port != tt.wantPort {
				t.Fatalf("SplitHostPort(%q) = (%q, %d), want (%q, %d)", tt.in, host, port, tt.wantHost, tt.wantPort)
			}
		})
	}
}

func TestHTTPHelpers(t *testing.T) {
	t.Run("IsKnownHTTPMethod", func(t *testing.T) {
		for _, m := range []string{
			"GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "CONNECT", "TRACE", "QUERY",
		} {
			if !semconv.IsKnownHTTPMethod(m) {
				t.Errorf("IsKnownHTTPMethod(%q) = false, want true", m)
			}
		}
		for _, m := range []string{"", "get", "PROPFIND", "PURGE", "CUSTOM"} {
			if semconv.IsKnownHTTPMethod(m) {
				t.Errorf("IsKnownHTTPMethod(%q) = true, want false", m)
			}
		}
	})

	t.Run("HTTPProtocolVersion", func(t *testing.T) {
		tests := []struct {
			major, minor int
			want         string
		}{
			{1, 0, "1.0"},
			{1, 1, "1.1"},
			{2, 0, "2"},
			{3, 0, "3"},
			{2, 1, "2.1"},
			{1, -1, ""},
			{0, 0, ""},
		}
		for _, tt := range tests {
			if got := semconv.HTTPProtocolVersion(tt.major, tt.minor); got != tt.want {
				t.Errorf("HTTPProtocolVersion(%d, %d) = %q, want %q", tt.major, tt.minor, got, tt.want)
			}
		}
	})

	t.Run("HTTPDefaultPort", func(t *testing.T) {
		tests := []struct {
			scheme string
			want   int
		}{
			{"http", 80},
			{"HTTP", 80},
			{"https", 443},
			{"HTTPS", 443},
			{"ftp", 0},
			{"", 0},
		}
		for _, tt := range tests {
			if got := semconv.HTTPDefaultPort(tt.scheme); got != tt.want {
				t.Errorf("HTTPDefaultPort(%q) = %d, want %d", tt.scheme, got, tt.want)
			}
		}
	})

	t.Run("IsSensitiveURLQueryParam", func(t *testing.T) {
		for _, k := range []string{
			"X-Amz-Signature",
			"X-Amz-Credential",
			"X-Amz-Security-Token",
			"sig",
			"X-Goog-Signature",
		} {
			if !semconv.IsSensitiveURLQueryParam(k) {
				t.Errorf("IsSensitiveURLQueryParam(%q) = false, want true", k)
			}
		}
		for _, k := range []string{"", "SIG", "x-amz-signature", "page", "q"} {
			if semconv.IsSensitiveURLQueryParam(k) {
				t.Errorf("IsSensitiveURLQueryParam(%q) = true, want false", k)
			}
		}
	})
}

func FuzzSplitHostPort(f *testing.F) {
	for _, s := range []string{"", ":1", "[]:80", "example.com", "example.com:8080", "[::1]", "[::1]:443", "2001:db8::1", "[bad:addr"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		host, port := semconv.SplitHostPort(s)
		if port < 0 || port > 65535 {
			t.Fatalf("SplitHostPort(%q) returned out-of-range port %d", s, port)
		}
		if host == "" && port != 0 {
			t.Fatalf("SplitHostPort(%q) returned empty host with port %d", s, port)
		}
	})
}

func BenchmarkSplitHostPort(b *testing.B) {
	b.Run("HostOnly", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = semconv.SplitHostPort("api.example.com")
		}
	})
	b.Run("HostPort", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = semconv.SplitHostPort("api.example.com:8443")
		}
	})
}

func BenchmarkErrorType(b *testing.B) {
	err := errors.New("boom")
	b.ReportAllocs()
	for b.Loop() {
		_ = semconv.ErrorType(err)
	}
}
