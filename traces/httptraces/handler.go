package httptraces

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/felixge/httpsnoop"

	"go.pact.im/x/traces"
)

const scopeName = "go.pact.im/x/traces/httptraces"

const (
	attrHTTPRequestMethod      = "http.request.method"
	attrHTTPResponseStatusCode = "http.response.status_code"
	attrHTTPRoute              = "http.route"
	attrURLPath                = "url.path"
	attrURLFull                = "url.full"
	attrURLScheme              = "url.scheme"
	attrServerAddress          = "server.address"
	attrServerPort             = "server.port"
	attrClientAddress          = "client.address"
	attrUserAgentOriginal      = "user_agent.original"
	attrNetworkProtocolVersion = "network.protocol.version"
	attrErrorType              = "error.type"
	schemeHTTP                 = "http"
	schemeHTTPS                = "https"
	errorTypePanic             = "panic"
)

// Handler is an [http.Handler] that traces incoming HTTP requests using
// [traces.Tracer].
//
// By default, incoming trace context headers are ignored so untrusted clients
// cannot forge trace IDs or force sampling; call [Handler.WithExtract] to opt
// in to header extraction on internal or trusted endpoints. The server span
// reference is propagated via [traces.NewContext], and the span is renamed
// once the route pattern is known after the wrapped handler returns. Response
// writing is wrapped with [httpsnoop.Wrap] so optional [http.ResponseWriter]
// interfaces are preserved.
type Handler struct {
	tracer   *traces.Tracer
	next     http.Handler
	filter   func(*http.Request) bool
	extract  func(get func(key string) []string) traces.SpanRef
	route    func(*http.Request) string
	spanName func(r *http.Request, route string) string
	attrs    func(*http.Request) []traces.Attr
}

var _ http.Handler = (*Handler)(nil)

// NewHandler returns a new [Handler] instance wrapping next with tr.
func NewHandler(tr *traces.Tracer, next http.Handler) *Handler {
	return &Handler{
		tracer:   tr.WithScope(traces.Scope{Name: scopeName}),
		next:     next,
		route:    defaultRoute,
		spanName: defaultServerSpanName,
	}
}

// WithFilter returns a [Handler] that only traces requests for which f returns
// true. Filtered-out requests are passed directly to the wrapped handler
// without creating a span. If f is nil, all requests are traced.
func (h *Handler) WithFilter(f func(*http.Request) bool) *Handler {
	c := *h
	c.filter = f
	return &c
}

// WithExtract returns a [Handler] using f to extract the parent [traces.SpanRef]
// from incoming request headers (for example [traceparent.Extract]). If f is nil,
// incoming headers are ignored.
func (h *Handler) WithExtract(
	f func(get func(key string) []string) traces.SpanRef,
) *Handler {
	c := *h
	c.extract = f
	return &c
}

// WithRoute returns a [Handler] using f to extract the low-cardinality route
// pattern after the inner handler runs. If f is nil, it restores deriving the
// route from [http.Request.Pattern].
func (h *Handler) WithRoute(f func(*http.Request) string) *Handler {
	if f == nil {
		f = defaultRoute
	}
	c := *h
	c.route = f
	return &c
}

// WithSpanName returns a [Handler] using f to compute the final span name from
// the request and resolved route. If f is nil, it restores the default
// "METHOD route" (or "METHOD") naming.
func (h *Handler) WithSpanName(f func(r *http.Request, route string) string) *Handler {
	if f == nil {
		f = defaultServerSpanName
	}
	c := *h
	c.spanName = f
	return &c
}

// WithAttrs returns a [Handler] using f to attach additional start-time
// attributes for each request. If f is nil, only default attributes are added.
func (h *Handler) WithAttrs(f func(*http.Request) []traces.Attr) *Handler {
	c := *h
	c.attrs = f
	return &c
}

// ServeHTTP implements the [http.Handler] interface.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.filter != nil && !h.filter(r) {
		h.next.ServeHTTP(w, r)
		return
	}

	ctx := r.Context()
	var parent traces.SpanRef
	if h.extract != nil {
		parent = h.extract(r.Header.Values)
	}

	attrs := []traces.Attr{
		traces.String(attrHTTPRequestMethod, r.Method),
		traces.String(attrURLPath, r.URL.Path),
		traces.String(attrURLScheme, requestScheme(r)),
	}
	if host, port := splitHostPort(r.Host); host != "" {
		attrs = append(attrs, traces.String(attrServerAddress, host))
		if port > 0 {
			attrs = append(attrs, traces.Int(attrServerPort, port))
		}
	}
	if proto := protocolVersion(r.ProtoMajor, r.ProtoMinor); proto != "" {
		attrs = append(attrs, traces.String(attrNetworkProtocolVersion, proto))
	}
	if ua := r.UserAgent(); ua != "" {
		attrs = append(attrs, traces.String(attrUserAgentOriginal, ua))
	}
	if addr, _ := splitHostPort(r.RemoteAddr); addr != "" {
		attrs = append(attrs, traces.String(attrClientAddress, addr))
	}
	if h.attrs != nil {
		attrs = append(attrs, h.attrs(r)...)
	}

	sp := h.tracer.Start(ctx, parent, traces.SpanKindServer, r.Method, attrs...)
	ctx = traces.NewContext(ctx, sp.Ref())
	r = r.WithContext(ctx)

	status := http.StatusOK
	wroteHeader := false
	sw := httpsnoop.Wrap(w, httpsnoop.Hooks{
		WriteHeader: func(next httpsnoop.WriteHeaderFunc) httpsnoop.WriteHeaderFunc {
			return func(code int) {
				if !wroteHeader {
					status = code
					wroteHeader = true
				}
				next(code)
			}
		},
		Write: func(next httpsnoop.WriteFunc) httpsnoop.WriteFunc {
			return func(p []byte) (int, error) {
				if !wroteHeader {
					wroteHeader = true
				}
				return next(p)
			}
		},
	})

	defer func() {
		if v := recover(); v != nil {
			sp.SetAttrs(traces.String(attrErrorType, errorTypePanic))
			sp.SetError(errPanic)
			sp.End(ctx)
			panic(v)
		}
	}()

	h.next.ServeHTTP(sw, r)

	route := h.route(r)
	if route != "" {
		sp.SetAttrs(traces.String(attrHTTPRoute, route))
	}
	if name := h.spanName(r, route); name != "" && name != r.Method {
		sp.SetName(name)
	}

	sp.SetAttrs(traces.Int(attrHTTPResponseStatusCode, status))
	if status >= http.StatusInternalServerError {
		sp.SetAttrs(traces.String(attrErrorType, strconv.Itoa(status)))
		sp.SetError(errors.New(http.StatusText(status)))
	}
	sp.End(ctx)
}

var errPanic = errors.New(errorTypePanic)

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return schemeHTTPS
	}
	return schemeHTTP
}

func splitHostPort(hostport string) (string, int) {
	if hostport == "" {
		return "", 0
	}
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport, 0
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return host, 0
	}
	return host, port
}

func protocolVersion(major, minor int) string {
	switch {
	case major == 1 && minor == 0:
		return "1.0"
	case major == 1 && minor == 1:
		return "1.1"
	case major == 2 && minor == 0:
		return "2"
	case major == 3 && minor == 0:
		return "3"
	case major > 0:
		return fmt.Sprintf("%d.%d", major, minor)
	default:
		return ""
	}
}

func defaultRoute(r *http.Request) string {
	return routeFromPattern(r.Pattern)
}

func defaultServerSpanName(r *http.Request, route string) string {
	if route == "" {
		return r.Method
	}
	return r.Method + " " + route
}

// routeFromPattern turns a ServeMux pattern such as "GET example.com/users/{id}"
// into "/users/{id}".
func routeFromPattern(p string) string {
	if _, rest, ok := strings.Cut(p, " "); ok {
		p = rest
	}
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[i:]
	}
	return ""
}
