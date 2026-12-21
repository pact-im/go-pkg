package httptraces

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"go.pact.im/x/traces"
)

// Transport is an [http.RoundTripper] that traces outgoing HTTP requests.
//
// By default, trace context headers are not injected so internal trace IDs are
// not leaked to third-party endpoints; call [Transport.WithInject] to opt in
// for internal or trusted downstream services.
//
// Client spans end when the response body reaches EOF or is closed, or at
// response headers for nil/empty bodies, HEAD requests, errors, and 101
// Switching Protocols responses.
type Transport struct {
	tracer   *traces.Tracer
	base     http.RoundTripper
	filter   func(*http.Request) bool
	inject   func(ref traces.SpanRef, set func(key, value string))
	spanName func(*http.Request) string
	attrs    func(*http.Request) []traces.Attr
}

var _ http.RoundTripper = (*Transport)(nil)

// NewTransport returns a new [Transport] instance wrapping base using tr.
// If base is nil, [http.DefaultTransport] is used.
func NewTransport(tr *traces.Tracer, base http.RoundTripper) *Transport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &Transport{
		tracer:   tr.WithScope(traces.Scope{Name: scopeName}),
		base:     base,
		spanName: defaultClientSpanName,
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
// outgoing request headers (for example [traceparent.Inject]). If f is nil, no
// trace headers are injected.
func (t *Transport) WithInject(
	f func(ref traces.SpanRef, set func(key, value string)),
) *Transport {
	c := *t
	c.inject = f
	return &c
}

// WithSpanName returns a [Transport] using f to compute the span name for each
// outgoing request. If f is nil, it restores using the HTTP request method.
func (t *Transport) WithSpanName(f func(*http.Request) string) *Transport {
	if f == nil {
		f = defaultClientSpanName
	}
	c := *t
	c.spanName = f
	return &c
}

// WithAttrs returns a [Transport] using f to attach additional start-time
// attributes for each outgoing request. If f is nil, only default attributes
// are added.
func (t *Transport) WithAttrs(f func(*http.Request) []traces.Attr) *Transport {
	c := *t
	c.attrs = f
	return &c
}

// RoundTrip implements the [http.RoundTripper] interface.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.filter != nil && !t.filter(req) {
		return t.base.RoundTrip(req)
	}

	ctx := req.Context()
	name := t.spanName(req)
	if name == "" {
		name = req.Method
	}

	attrs := []traces.Attr{
		traces.String(attrHTTPRequestMethod, req.Method),
		traces.String(attrURLFull, req.URL.Redacted()),
	}
	if host, port := splitHostPort(req.URL.Host); host != "" {
		attrs = append(attrs, traces.String(attrServerAddress, host))
		if port > 0 {
			attrs = append(attrs, traces.Int(attrServerPort, port))
		}
	}
	if t.attrs != nil {
		attrs = append(attrs, t.attrs(req)...)
	}

	sp := t.tracer.Start(ctx, traces.FromContext(ctx), traces.SpanKindClient, name, attrs...)

	if t.inject != nil {
		req = req.Clone(ctx)
		t.inject(sp.Ref(), req.Header.Set)
	}

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		sp.SetAttrs(traces.String(attrErrorType, fmt.Sprintf("%T", err)))
		sp.SetError(err)
		sp.End(ctx)
		return nil, err
	}

	sp.SetAttrs(traces.Int(attrHTTPResponseStatusCode, resp.StatusCode))
	if proto := protocolVersion(resp.ProtoMajor, resp.ProtoMinor); proto != "" {
		sp.SetAttrs(traces.String(attrNetworkProtocolVersion, proto))
	}
	if resp.StatusCode >= http.StatusBadRequest {
		sp.SetAttrs(traces.String(attrErrorType, strconv.Itoa(resp.StatusCode)))
		sp.SetError(errors.New(http.StatusText(resp.StatusCode)))
	}

	if resp.Body == nil ||
		resp.Body == http.NoBody ||
		req.Method == http.MethodHead ||
		resp.StatusCode == http.StatusSwitchingProtocols {
		sp.End(ctx)
		return resp, nil
	}

	resp.Body = &spanBody{
		ReadCloser: resp.Body,
		ctx:        ctx,
		sp:         sp,
	}
	return resp, nil
}

func defaultClientSpanName(req *http.Request) string {
	return req.Method
}

type spanBody struct {
	io.ReadCloser
	ctx context.Context
	sp  *traces.Span
}

func (b *spanBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			b.sp.SetError(err)
		}
		b.sp.End(b.ctx)
	}
	return n, err
}

func (b *spanBody) Close() error {
	err := b.ReadCloser.Close()
	if err != nil {
		b.sp.SetError(err)
	}
	b.sp.End(b.ctx)
	return err
}
