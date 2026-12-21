// Package semconv provides OpenTelemetry Semantic Conventions v1.43.0 constants
// and stdlib-only helpers shared across go.pact.im/x/traces packages.
package semconv

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strconv"
	"strings"
)

// SchemaURL is the OpenTelemetry semantic conventions schema URL matched by
// go.pact.im/x/traces instrumentation and resource helpers.
const SchemaURL = "https://opentelemetry.io/schemas/1.43.0"

// Shared OpenTelemetry semantic convention attribute keys.
const (
	AttrServerAddress          = "server.address"
	AttrServerPort             = "server.port"
	AttrClientAddress          = "client.address"
	AttrNetworkPeerAddress     = "network.peer.address"
	AttrNetworkPeerPort        = "network.peer.port"
	AttrNetworkProtocolVersion = "network.protocol.version"
	AttrErrorType              = "error.type"
)

// Shared OpenTelemetry semantic convention attribute values.
const (
	ValueOther                = "_OTHER"
	ErrorTypeCanceled         = "context.Canceled"
	ErrorTypeDeadlineExceeded = "context.DeadlineExceeded"
	ErrorTypeTimeout          = "timeout"
	ErrorTypePanic            = "panic"
)

// ErrorType returns a low-cardinality OpenTelemetry error.type value for err.
// A nil error returns [ValueOther]; standard context cancellation/deadline and
// network timeout errors are normalized; other errors fall back to their
// dereferenced Go type name (PkgPath.Name, or Type.String for unnamed/builtin
// types).
func ErrorType(err error) string {
	if err == nil {
		return ValueOther
	}
	switch err {
	case context.Canceled:
		return ErrorTypeCanceled
	case context.DeadlineExceeded:
		return ErrorTypeDeadlineExceeded
	}
	if !isNilPointer(err) {
		switch {
		case errors.Is(err, context.Canceled):
			return ErrorTypeCanceled
		case errors.Is(err, context.DeadlineExceeded):
			return ErrorTypeDeadlineExceeded
		}
		if ne, ok := errors.AsType[net.Error](err); ok && !isNilPointer(ne) && ne.Timeout() {
			return ErrorTypeTimeout
		}
	}
	t := reflect.TypeOf(err)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.PkgPath() == "" || t.Name() == "" {
		return t.String()
	}
	return t.PkgPath() + "." + t.Name()
}

func isNilPointer(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

// SplitHostPort splits a host or host:port authority/address string without
// allocating a *net.AddrError for the common host-only, bare IPv6, and
// bracketed IPv6-without-port cases. Invalid ports or ports outside 1..65535
// return 0.
func SplitHostPort(hostport string) (string, int) {
	if hostport == "" {
		return "", 0
	}
	lastColon := strings.LastIndexByte(hostport, ':')
	if lastColon < 0 {
		return hostport, 0
	}
	if hostport[0] == '[' && hostport[len(hostport)-1] == ']' {
		return hostport[1 : len(hostport)-1], 0
	}
	// Bare IPv6 address without brackets (multiple colons, e.g. "2001:db8::1").
	if hostport[0] != '[' && strings.IndexByte(hostport, ':') != lastColon {
		return hostport, 0
	}
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport, 0
	}
	if host == "" {
		return "", 0
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || port == 0 {
		return host, 0
	}
	return host, int(port)
}
