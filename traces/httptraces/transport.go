package httptraces

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/semconv"
)

// Transport is an [http.RoundTripper] that traces outgoing HTTP requests using
// [traces.Tracer]. Construct one with [NewTransport]; it is immutable and safe
// for concurrent use.
//
// Outgoing trace headers are not injected by default; call
// [Transport.WithInject] to opt in for trusted services. Transport marks
// transport errors, HTTP 4xx/5xx responses, and panics as span errors.
// Callers must drain or close resp.Body for the client span to finish (empty
// bodies, HEAD requests, errors, and 101 responses end immediately).
type Transport struct {
	tracer   *traces.Tracer
	base     http.RoundTripper
	filter   func(*http.Request) bool
	inject   func(*http.Request, traces.SpanRef) *http.Request
	spanName func(*http.Request) string
	spanInit func(r *http.Request, s *traces.SpanInit)
	bodySize bool
}

var _ http.RoundTripper = (*Transport)(nil)

// NewTransport returns a new [Transport] instance wrapping base using tr.
// If base is nil, [http.DefaultTransport] is used. It panics if tr is nil.
func NewTransport(tr *traces.Tracer, base http.RoundTripper) *Transport {
	if tr == nil {
		panic("httptraces: nil Tracer")
	}
	if base == nil {
		base = http.DefaultTransport
	}
	return &Transport{
		tracer: tr.WithScope(traces.Scope{Name: scopeName, SchemaURL: semconv.SchemaURL}),
		base:   base,
	}
}

// WithFilter returns a [Transport] that only traces requests for which f
// returns true. Filtered-out requests are passed directly to the wrapped
// transport without creating a span or injecting trace headers. If f is nil,
// all requests are traced.
func (t *Transport) WithFilter(f func(*http.Request) bool) *Transport {
	c := *t
	c.filter = f
	return &c
}

// WithInject returns a [Transport] using f to inject [traces.SpanRef] into
// outgoing requests (for example [InjectTraceContext]). If f is nil, no trace
// headers are injected.
//
// Transport passes f a shallow copy of the request whose Header map is still
// shared with the caller’s request. Implementations that modify headers must
// clone r.Header (as [InjectTraceContext] does) unless the caller guarantees
// single-use requests; implementations that skip injection (for example for
// third-party hosts) can return r unchanged without cloning r.Header. Returning
// a new request replaces the request passed to the wrapped transport; returning
// nil keeps the passed copy.
func (t *Transport) WithInject(
	f func(*http.Request, traces.SpanRef) *http.Request,
) *Transport {
	c := *t
	c.inject = f
	return &c
}

// WithSpanName returns a [Transport] using f to compute the span name for each
// outgoing request. If f is nil or returns "", the HTTP request method (or
// "HTTP" for unknown methods) is used.
func (t *Transport) WithSpanName(f func(*http.Request) string) *Transport {
	c := *t
	c.spanName = f
	return &c
}

// WithSpanInit returns a [Transport] calling f during span initialization when
// needed for sampling or recording, after default start attributes are set.
func (t *Transport) WithSpanInit(f func(r *http.Request, s *traces.SpanInit)) *Transport {
	c := *t
	c.spanInit = f
	return &c
}

// WithBodySize returns a [Transport] that records actual request and response
// body byte counts (http.request.body.size, http.response.body.size) when
// enabled.
func (t *Transport) WithBodySize(enabled bool) *Transport {
	c := *t
	c.bodySize = enabled
	return &c
}

// RoundTrip implements the [http.RoundTripper] interface.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.filter != nil && !t.filter(req) {
		return t.base.RoundTrip(req)
	}

	ctx := req.Context()
	if t.tracer.Handler() == traces.DiscardHandler() {
		if t.inject != nil {
			if parent := traces.FromContext(ctx); parent.IsValid() {
				req = shallowCopyRequest(req)
				if out := t.inject(req, parent); out != nil {
					req = out
				}
			}
		}
		return t.base.RoundTrip(req)
	}

	parent := traces.FromContext(ctx)
	sp := t.tracer.StartFunc(ctx, parent, traces.SpanKindClient, func(s *traces.SpanInit) {
		rawMethod := req.Method
		if rawMethod == "" {
			rawMethod = http.MethodGet
		}
		method, origMethod := normalizeHTTPMethod(rawMethod)
		name := methodSpanPrefix(method)
		if t.spanName != nil {
			if n := t.spanName(req); n != "" {
				name = n
			}
		}
		s.SetName(name)
		var startBuf [5]traces.Attr
		startAttrs := append(startBuf[:0],
			traces.String(semconv.AttrHTTPRequestMethod, method),
		)
		if origMethod != "" {
			startAttrs = append(startAttrs, traces.String(semconv.AttrHTTPRequestMethodOriginal, origMethod))
		}
		if req.URL != nil {
			startAttrs = append(startAttrs, traces.String(semconv.AttrURLFull, redactURL(req.URL)))
		}
		hostPort := req.Host
		if hostPort == "" && req.URL != nil {
			hostPort = req.URL.Host
		}
		if host, port := semconv.SplitHostPort(hostPort); host != "" {
			if port == 0 && req.URL != nil {
				port = semconv.HTTPDefaultPort(req.URL.Scheme)
			}
			startAttrs = append(startAttrs, traces.String(semconv.AttrServerAddress, host))
			if port > 0 {
				startAttrs = append(startAttrs, traces.Int(semconv.AttrServerPort, port))
			}
		}
		s.SetAttrs(startAttrs...)
		if t.spanInit != nil {
			t.spanInit(req, s)
		}
	})

	ref := sp.Ref()
	if !sp.IsRecording() {
		// Unsampled and discarded spans still propagate traceparent when inject
		// is enabled, but skip body-size counting and spanBody wrapping.
		ctxChanged := ref != parent
		needInject := t.inject != nil && ref.IsValid()
		if ctxChanged {
			req = req.WithContext(traces.NewContext(ctx, ref))
		} else if needInject {
			req = shallowCopyRequest(req)
		}
		if needInject {
			if out := t.inject(req, ref); out != nil {
				req = out
			}
		}
		return t.base.RoundTrip(req)
	}

	// Recording spans always have a fresh SpanID, so ref is guaranteed new.
	ctx = traces.NewContext(ctx, ref)
	req = req.WithContext(ctx)

	var reqBytes *atomic.Int64
	var handedOff bool
	defer func() {
		if handedOff {
			return
		}
		v := recover()
		var endBuf [2]traces.Attr
		endAttrs := endBuf[:0]
		if t.bodySize {
			endAttrs = append(endAttrs, traces.Int64(semconv.AttrHTTPRequestBodySize, loadAtomic(reqBytes)))
		}
		if v != nil {
			endAttrs = append(endAttrs, traces.String(semconv.AttrErrorType, semconv.ErrorTypePanic))
			sp.SetError(errPanic)
		}
		if len(endAttrs) > 0 {
			sp.SetAttrs(endAttrs...)
		}
		sp.End(ctx)
		if v != nil {
			panic(v)
		}
	}()

	if t.inject != nil && ref.IsValid() {
		if out := t.inject(req, ref); out != nil {
			req = out
		}
	}

	if t.bodySize && req.Body != nil && req.Body != http.NoBody {
		req.Body, reqBytes = wrapCountingBody(req.Body, nil)
		if origGetBody := req.GetBody; origGetBody != nil {
			req.GetBody = func() (io.ReadCloser, error) {
				rc, err := origGetBody()
				if err != nil {
					return nil, err
				}
				rc, _ = wrapCountingBody(rc, reqBytes)
				return rc, nil
			}
		}
	}

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		if t.bodySize {
			sp.SetAttrs(
				traces.Int64(semconv.AttrHTTPRequestBodySize, loadAtomic(reqBytes)),
				traces.String(semconv.AttrErrorType, semconv.ErrorType(err)),
			)
		} else {
			sp.SetAttrs(traces.String(semconv.AttrErrorType, semconv.ErrorType(err)))
		}
		sp.SetError(err)
		sp.End(ctx)
		handedOff = true
		return nil, err
	}
	if resp == nil {
		if t.bodySize {
			sp.SetAttrs(traces.Int64(semconv.AttrHTTPRequestBodySize, loadAtomic(reqBytes)))
		}
		sp.End(ctx)
		handedOff = true
		return nil, nil
	}

	var respBuf [5]traces.Attr
	respAttrs := respBuf[:0]
	respAttrs = append(respAttrs, traces.Int(semconv.AttrHTTPResponseStatusCode, resp.StatusCode))
	if proto := semconv.HTTPProtocolVersion(resp.ProtoMajor, resp.ProtoMinor); proto != "" {
		respAttrs = append(respAttrs, traces.String(semconv.AttrNetworkProtocolVersion, proto))
	}
	if resp.StatusCode >= http.StatusBadRequest {
		codeStr, statusErr := statusError(resp.StatusCode)
		respAttrs = append(respAttrs, traces.String(semconv.AttrErrorType, codeStr))
		sp.SetError(statusErr)
	}

	if resp.Body == nil ||
		resp.Body == http.NoBody ||
		req.Method == http.MethodHead ||
		resp.StatusCode == http.StatusSwitchingProtocols {
		if t.bodySize {
			respAttrs = append(respAttrs, traces.Int64(semconv.AttrHTTPRequestBodySize, loadAtomic(reqBytes)))
			if resp.StatusCode != http.StatusSwitchingProtocols {
				respAttrs = append(respAttrs, traces.Int64(semconv.AttrHTTPResponseBodySize, 0))
			}
		}
		sp.SetAttrs(respAttrs...)
		sp.End(ctx)
		handedOff = true
		return resp, nil
	}

	sp.SetAttrs(respAttrs...)
	// Intentionally do not implement io.WriterTo on spanBody: WriteTo cannot
	// distinguish a local destination dst.Write error during io.Copy(dst, body)
	// from an HTTP response read error, which would falsely mark the client
	// span as failed. Real net/http response bodies do not implement WriterTo.
	resp.Body = &spanBody{
		ReadCloser: resp.Body,
		ctx:        ctx,
		sp:         sp,
		bodySize:   t.bodySize,
		reqBytes:   reqBytes,
	}
	handedOff = true
	return resp, nil
}

var redactedUser = url.UserPassword(semconv.RedactedValue, semconv.RedactedValue)

// redactURL formats u for url.full according to OpenTelemetry URL sanitization
// conventions: userinfo becomes REDACTED:REDACTED@ and sensitive query
// parameter values become REDACTED. Common URLs without userinfo or sensitive
// query parameters take a zero-extra-allocation fast path.
func redactURL(u *url.URL) string {
	firstSens := findSensitiveQuery(u.RawQuery)
	if u.User == nil && firstSens < 0 {
		return u.String()
	}
	u2 := *u
	if u2.User != nil {
		u2.User = redactedUser
	}
	if firstSens >= 0 {
		u2.RawQuery = redactRawQueryFrom(u2.RawQuery, firstSens)
	}
	return u2.String()
}

// redactQuery redacts sensitive query parameter values in rawQuery for
// url.query, returning rawQuery unchanged with zero allocations when no
// parameter is sensitive.
func redactQuery(rawQuery string) string {
	firstSens := findSensitiveQuery(rawQuery)
	if firstSens < 0 {
		return rawQuery
	}
	return redactRawQueryFrom(rawQuery, firstSens)
}

// maxEncodedSensitiveKeyLen bounds percent-decoding in isSensitiveQueryKey so
// arbitrarily long untrusted query parameter names containing '%' never
// allocate via url.QueryUnescape (the longest sensitive key is
// "X-Amz-Security-Token", 20 bytes = at most 60 bytes percent-encoded).
const maxEncodedSensitiveKeyLen = len("X-Amz-Security-Token") * 3

func isSensitiveQueryKey(key string) bool {
	if semconv.IsSensitiveURLQueryParam(key) {
		return true
	}
	// None of the sensitive query keys contain spaces, so only percent-encoded
	// sequences ('%'), not '+' spaces, can decode to a sensitive key.
	if len(key) <= maxEncodedSensitiveKeyLen && strings.IndexByte(key, '%') >= 0 {
		if unesc, err := url.QueryUnescape(key); err == nil {
			return semconv.IsSensitiveURLQueryParam(unesc)
		}
	}
	return false
}

// findSensitiveQuery returns the byte offset of the first sensitive parameter
// in rawQuery, or -1 if no parameter requires redaction.
func findSensitiveQuery(rawQuery string) int {
	for off := 0; off < len(rawQuery); {
		part, _, found := strings.Cut(rawQuery[off:], "&")
		key, _, hasEq := strings.Cut(part, "=")
		if hasEq && isSensitiveQueryKey(key) {
			return off
		}
		off += len(part)
		if found {
			off++
		}
	}
	return -1
}

func redactRawQueryFrom(rawQuery string, firstSens int) string {
	var b strings.Builder
	b.Grow(len(rawQuery) + 16)
	b.WriteString(rawQuery[:firstSens])
	rem := rawQuery[firstSens:]
	for {
		part, next, found := strings.Cut(rem, "&")
		key, _, hasEq := strings.Cut(part, "=")
		if hasEq && isSensitiveQueryKey(key) {
			b.WriteString(key)
			b.WriteByte('=')
			b.WriteString(semconv.RedactedValue)
		} else {
			b.WriteString(part)
		}
		if !found {
			return b.String()
		}
		b.WriteByte('&')
		rem = next
	}
}

type spanBody struct {
	io.ReadCloser
	ctx       context.Context
	sp        *traces.Span
	bodySize  bool
	reqBytes  *atomic.Int64
	respBytes atomic.Int64
	once      sync.Once
}

func (b *spanBody) finish(err error) {
	b.once.Do(func() {
		var endBuf [3]traces.Attr
		endAttrs := endBuf[:0]
		if err != nil {
			endAttrs = append(endAttrs, traces.String(semconv.AttrErrorType, semconv.ErrorType(err)))
			b.sp.SetError(err)
		}
		if b.bodySize {
			endAttrs = append(endAttrs,
				traces.Int64(semconv.AttrHTTPRequestBodySize, loadAtomic(b.reqBytes)),
				traces.Int64(semconv.AttrHTTPResponseBodySize, b.respBytes.Load()),
			)
		}
		if len(endAttrs) > 0 {
			b.sp.SetAttrs(endAttrs...)
		}
		b.sp.End(b.ctx)
	})
}

func loadAtomic(v *atomic.Int64) int64 {
	if v == nil {
		return 0
	}
	return v.Load()
}

func (b *spanBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.bodySize && n > 0 {
		b.respBytes.Add(int64(n))
	}
	if err != nil {
		if err == io.EOF || errors.Is(err, io.EOF) {
			b.finish(nil)
		} else {
			b.finish(err)
		}
	}
	return n, err
}

func (b *spanBody) Close() error {
	err := b.ReadCloser.Close()
	b.finish(err)
	return err
}
