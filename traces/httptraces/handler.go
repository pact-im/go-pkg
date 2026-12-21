package httptraces

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"

	"go.pact.im/x/httpsnoop"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/semconv"
	"go.pact.im/x/traces/tracecontext"
)

const scopeName = "go.pact.im/x/traces/httptraces"

// ExtractTraceContext extracts a W3C Trace Context [traces.SpanRef] from
// r.Header. It returns the zero [traces.SpanRef] if r is nil or has no valid
// traceparent header.
func ExtractTraceContext(r *http.Request) traces.SpanRef {
	if r == nil {
		return traces.SpanRef{}
	}
	return tracecontext.ExtractMIME(r.Header)
}

// InjectTraceContext replaces r.Header with a cloned header map containing W3C
// Trace Context headers for ref and returns r. The previous r.Header map is
// never mutated. It returns r unchanged if r is nil or ref is invalid.
//
// Standalone callers that own r.Header and wish to write headers without
// cloning may call [tracecontext.InjectMIME] directly.
func InjectTraceContext(r *http.Request, ref traces.SpanRef) *http.Request {
	if r == nil || !ref.IsValid() {
		return r
	}
	if len(r.Header) > 0 {
		r.Header = r.Header.Clone()
	} else {
		r.Header = make(http.Header, 2)
	}
	tracecontext.InjectMIME(ref, r.Header)
	return r
}

// Handler is an [http.Handler] that traces incoming HTTP requests using
// [traces.Tracer]. Construct one with [NewHandler]; it is immutable and safe
// for concurrent use.
//
// Incoming trace headers are ignored by default; call [Handler.WithExtract] to
// opt in on trusted endpoints. Handler propagates the active [traces.SpanRef]
// via [traces.NewContext], preserves optional [http.ResponseWriter] interfaces,
// updates the span name once the route pattern is resolved, and marks HTTP 5xx
// responses and panics as span errors.
type Handler struct {
	tracer   *traces.Tracer
	next     http.Handler
	filter   func(*http.Request) bool
	extract  func(*http.Request) traces.SpanRef
	route    func(*http.Request) string
	spanName func(r *http.Request, route string) string
	spanInit func(r *http.Request, s *traces.SpanInit)
	bodySize bool
}

var _ http.Handler = (*Handler)(nil)

// NewHandler returns a new [Handler] instance wrapping next with tr. It panics
// if tr or next is nil.
func NewHandler(tr *traces.Tracer, next http.Handler) *Handler {
	if tr == nil {
		panic("httptraces: nil Tracer")
	}
	if next == nil {
		panic("httptraces: nil Handler")
	}
	return &Handler{
		tracer: tr.WithScope(traces.Scope{Name: scopeName, SchemaURL: semconv.SchemaURL}),
		next:   next,
	}
}

// WithFilter returns a [Handler] that only traces requests for which f returns
// true. Filtered-out requests are passed directly to the wrapped handler
// without creating a span or invoking [Handler.WithExtract]. If f is nil, all
// requests are traced.
func (h *Handler) WithFilter(f func(*http.Request) bool) *Handler {
	c := *h
	c.filter = f
	return &c
}

// WithExtract returns a [Handler] using f to extract the parent [traces.SpanRef]
// from incoming requests (for example [ExtractTraceContext]). If f is nil,
// incoming trace context headers are ignored.
func (h *Handler) WithExtract(
	f func(*http.Request) traces.SpanRef,
) *Handler {
	c := *h
	c.extract = f
	return &c
}

// WithRoute returns a [Handler] using f to extract the low-cardinality route
// pattern after the inner handler runs. If f is nil, it restores deriving the
// route from [http.Request.Pattern].
func (h *Handler) WithRoute(f func(*http.Request) string) *Handler {
	c := *h
	c.route = f
	return &c
}

// WithSpanName returns a [Handler] using f to compute the final span name from
// the request and resolved route. If f is nil or returns "", the default
// "METHOD route" (or "METHOD", using "HTTP" for unknown methods) naming is
// used.
func (h *Handler) WithSpanName(f func(r *http.Request, route string) string) *Handler {
	c := *h
	c.spanName = f
	return &c
}

// WithSpanInit returns a [Handler] calling f during span initialization when
// needed for sampling or recording, after default start attributes are set.
// Use [Handler.WithSpanName] to customize the final span name.
func (h *Handler) WithSpanInit(f func(r *http.Request, s *traces.SpanInit)) *Handler {
	c := *h
	c.spanInit = f
	return &c
}

// WithBodySize returns a [Handler] that records actual request and response
// body byte counts (http.request.body.size, http.response.body.size) when
// enabled.
func (h *Handler) WithBodySize(enabled bool) *Handler {
	c := *h
	c.bodySize = enabled
	return &c
}

// ServeHTTP implements the [http.Handler] interface.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.filter != nil && !h.filter(r) {
		h.next.ServeHTTP(w, r)
		return
	}

	ctx := r.Context()
	if h.tracer.Handler() == traces.DiscardHandler() {
		if h.extract != nil {
			if parent := h.extract(r); parent.IsValid() && parent != traces.FromContext(ctx) {
				r = r.WithContext(traces.NewContext(ctx, parent))
			}
		}
		h.next.ServeHTTP(w, r)
		return
	}

	var parent traces.SpanRef
	if h.extract != nil {
		parent = h.extract(r)
	}

	var spanPrefix string
	sp := h.tracer.StartFunc(ctx, parent, traces.SpanKindServer, func(s *traces.SpanInit) {
		method, origMethod := normalizeHTTPMethod(r.Method)
		spanPrefix = methodSpanPrefix(method)
		s.SetName(spanPrefix)
		var startBuf [10]traces.Attr
		startAttrs := append(startBuf[:0],
			traces.String(semconv.AttrHTTPRequestMethod, method),
		)
		if origMethod != "" {
			startAttrs = append(startAttrs, traces.String(semconv.AttrHTTPRequestMethodOriginal, origMethod))
		}
		if r.URL != nil {
			startAttrs = append(startAttrs, traces.String(semconv.AttrURLPath, r.URL.Path))
			if r.URL.RawQuery != "" {
				startAttrs = append(startAttrs, traces.String(semconv.AttrURLQuery, redactQuery(r.URL.RawQuery)))
			}
		}
		startAttrs = append(startAttrs, traces.String(semconv.AttrURLScheme, requestScheme(r)))
		if host, port := semconv.SplitHostPort(r.Host); host != "" {
			startAttrs = append(startAttrs, traces.String(semconv.AttrServerAddress, host))
			if port > 0 {
				startAttrs = append(startAttrs, traces.Int(semconv.AttrServerPort, port))
			}
		}
		if proto := semconv.HTTPProtocolVersion(r.ProtoMajor, r.ProtoMinor); proto != "" {
			startAttrs = append(startAttrs, traces.String(semconv.AttrNetworkProtocolVersion, proto))
		}
		if ua := r.UserAgent(); ua != "" {
			startAttrs = append(startAttrs, traces.String(semconv.AttrUserAgentOriginal, ua))
		}
		if addr, _ := semconv.SplitHostPort(r.RemoteAddr); addr != "" {
			startAttrs = append(startAttrs, traces.String(semconv.AttrClientAddress, addr))
		}
		s.SetAttrs(startAttrs...)
		if h.spanInit != nil {
			h.spanInit(r, s)
		}
	})
	if !sp.IsRecording() {
		// Unsampled and discarded spans skip httpsnoop, body counting, and defer.
		if ref := sp.Ref(); ref.IsValid() && ref != traces.FromContext(ctx) {
			r = r.WithContext(traces.NewContext(ctx, ref))
		}
		h.next.ServeHTTP(w, r)
		return
	}
	ctx = traces.NewContext(ctx, sp.Ref())
	r = r.WithContext(ctx)

	var reqBytes *atomic.Int64
	if h.bodySize {
		r.Body, reqBytes = wrapCountingBody(r.Body, nil)
	}

	sw, rw := httpsnoop.WrapValue(w, responseWriter{
		w:      w,
		status: http.StatusOK,
	})

	var completed bool
	defer func() {
		var panicVal any
		if !completed {
			panicVal = recover()
		}
		h.finishSpan(ctx, sp, r, spanPrefix, rw, reqBytes, completed, panicVal != nil)
		if panicVal != nil {
			panic(panicVal)
		}
	}()

	h.next.ServeHTTP(sw, r)
	completed = true
}

func (h *Handler) finishSpan(
	ctx context.Context,
	sp *traces.Span,
	r *http.Request,
	spanPrefix string,
	rw *responseWriter,
	reqBytes *atomic.Int64,
	completed, panicked bool,
) {
	// On panic/Goexit avoid invoking user-supplied route/spanName callbacks so
	// a secondary panic cannot mask the original panic; r.Pattern from
	// http.ServeMux is pure string data and safe to read unconditionally.
	var route string
	fromPattern := h.route == nil
	if fromPattern {
		route = routeFromPattern(r.Pattern)
	} else if completed {
		route = h.route(r)
	}
	var name string
	if completed && h.spanName != nil {
		name = h.spanName(r, route)
	}
	if name == "" {
		name = defaultServerSpanName(r, spanPrefix, route, fromPattern)
	}
	if (completed && h.spanName != nil) || name != spanPrefix {
		sp.SetName(name)
	}

	// An HTTP response status was actually sent if headers were written
	// explicitly/implicitly, or if the handler returned normally without
	// hijacking the connection (in which case net/http sends 200 OK).
	hasStatus := rw.wroteHeader || (completed && !rw.hijacked)

	var endBuf [5]traces.Attr
	endAttrs := endBuf[:0]
	if route != "" {
		endAttrs = append(endAttrs, traces.String(semconv.AttrHTTPRoute, route))
	}
	if hasStatus {
		endAttrs = append(endAttrs, traces.Int(semconv.AttrHTTPResponseStatusCode, rw.status))
	}
	if h.bodySize {
		endAttrs = append(endAttrs, traces.Int64(semconv.AttrHTTPRequestBodySize, loadAtomic(reqBytes)))
		if hasStatus && !rw.hijacked && rw.status != http.StatusSwitchingProtocols {
			endAttrs = append(endAttrs, traces.Int64(semconv.AttrHTTPResponseBodySize, rw.respBytes))
		}
	}
	switch {
	case panicked:
		endAttrs = append(endAttrs, traces.String(semconv.AttrErrorType, semconv.ErrorTypePanic))
		sp.SetError(errPanic)
	case hasStatus && rw.status >= http.StatusInternalServerError:
		codeStr, statusErr := statusError(rw.status)
		endAttrs = append(endAttrs, traces.String(semconv.AttrErrorType, codeStr))
		sp.SetError(statusErr)
	}
	if len(endAttrs) > 0 {
		sp.SetAttrs(endAttrs...)
	}
	sp.End(ctx)
}

type responseWriter struct {
	w           http.ResponseWriter
	status      int
	wroteHeader bool
	hijacked    bool
	respBytes   int64
}

func (rw *responseWriter) Header() http.Header {
	return rw.w.Header()
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.w.WriteHeader(code)
	if !rw.wroteHeader && !rw.hijacked && (code < 100 || code >= 200 || code == http.StatusSwitchingProtocols) {
		rw.status = code
		rw.wroteHeader = true
	}
}

func (rw *responseWriter) checkHijacked(err error) bool {
	if rw.hijacked {
		return true
	}
	if errors.Is(err, http.ErrHijacked) {
		rw.hijacked = true
		return true
	}
	return false
}

func (rw *responseWriter) Write(p []byte) (int, error) {
	n, err := rw.w.Write(p)
	if !rw.checkHijacked(err) {
		rw.wroteHeader = true
	}
	if n > 0 {
		rw.respBytes += int64(n)
	}
	return n, err
}

func (rw *responseWriter) WriteString(s string) (int, error) {
	n, err := rw.w.(io.StringWriter).WriteString(s)
	if !rw.checkHijacked(err) {
		rw.wroteHeader = true
	}
	if n > 0 {
		rw.respBytes += int64(n)
	}
	return n, err
}

func (rw *responseWriter) ReadFrom(src io.Reader) (int64, error) {
	n, err := rw.w.(io.ReaderFrom).ReadFrom(src)
	if !rw.checkHijacked(err) && n > 0 {
		rw.wroteHeader = true
		rw.respBytes += n
	}
	return n, err
}

func (rw *responseWriter) Flush() {
	rw.w.(http.Flusher).Flush()
	if !rw.hijacked {
		rw.wroteHeader = true
	}
}

func (rw *responseWriter) FlushError() error {
	// httpsnoop only exposes FlushError when the underlying writer implements it.
	err := rw.w.(interface{ FlushError() error }).FlushError()
	if !rw.checkHijacked(err) && !errors.Is(err, http.ErrNotSupported) {
		rw.wroteHeader = true
	}
	return err
}

func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	// httpsnoop only exposes Hijack when the underlying writer implements it.
	conn, brw, err := rw.w.(http.Hijacker).Hijack()
	if err == nil {
		rw.hijacked = true
	}
	return conn, brw, err
}

var (
	errPanic       = errors.New(semconv.ErrorTypePanic)
	errStatusTable = initErrStatusTable()
)

type httpStatusEntry struct {
	code string
	err  error
}

const (
	minErrorStatusCode = http.StatusBadRequest
	maxErrorStatusCode = 599
)

func initErrStatusTable() [maxErrorStatusCode - minErrorStatusCode + 1]httpStatusEntry {
	var table [maxErrorStatusCode - minErrorStatusCode + 1]httpStatusEntry
	for i := range table {
		code := minErrorStatusCode + i
		text := http.StatusText(code)
		if text == "" {
			continue
		}
		table[i] = httpStatusEntry{
			code: strconv.Itoa(code),
			err:  errors.New(text),
		}
	}
	return table
}

func statusError(code int) (string, error) {
	if i := code - minErrorStatusCode; uint(i) < uint(len(errStatusTable)) {
		if e := errStatusTable[i]; e.err != nil {
			return e.code, e.err
		}
	}
	s := strconv.Itoa(code)
	return s, errors.New(s)
}

func normalizeHTTPMethod(raw string) (method, original string) {
	if semconv.IsKnownHTTPMethod(raw) {
		return raw, ""
	}
	return semconv.ValueOther, raw
}

func methodSpanPrefix(method string) string {
	if method == semconv.ValueOther {
		return semconv.HTTPMethodOtherSpanName
	}
	return method
}

func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return semconv.URLSchemeHTTPS
	}
	return semconv.URLSchemeHTTP
}

func defaultServerSpanName(r *http.Request, prefix, route string, fromPattern bool) string {
	if route == "" {
		return prefix
	}
	// Fast path for Go 1.22+ http.ServeMux patterns such as "GET /users/{id}":
	// because route came from routeFromPattern(r.Pattern), it is already a
	// suffix of r.Pattern, so checking length, space separator, and prefix
	// guarantees r.Pattern == prefix + " " + route without allocating.
	if fromPattern &&
		len(r.Pattern) == len(prefix)+1+len(route) &&
		r.Pattern[len(prefix)] == ' ' &&
		strings.HasPrefix(r.Pattern, prefix) {
		return r.Pattern
	}
	return prefix + " " + route
}

// routeFromPattern turns a ServeMux pattern such as "GET example.com/users/{id}"
// into "/users/{id}". HTTP methods and hostnames in ServeMux patterns cannot
// contain '/', so the first '/' begins the path template.
func routeFromPattern(p string) string {
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[i:]
	}
	return ""
}
