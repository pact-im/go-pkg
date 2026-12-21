package otlptraces_test

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"go.pact.im/x/httpclient"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/otlptraces"
)

type clientFunc func(*http.Request) (*http.Response, error)

func (f clientFunc) Do(r *http.Request) (*http.Response, error) {
	return f(r)
}

func clientForHandler(h http.HandlerFunc) httpclient.Client {
	return clientFunc(func(r *http.Request) (*http.Response, error) {
		rw := httptest.NewRecorder()
		h(rw, r)
		return rw.Result(), nil
	})
}

func TestExporter_Export(t *testing.T) {
	var got tracepb.TracesData
	var gotAuth string
	var gotURL string
	var calls int
	client := clientForHandler(func(_ http.ResponseWriter, r *http.Request) {
		calls++
		gotURL = r.URL.String()
		if ct := r.Header.Get("Content-Type"); ct != "application/x-protobuf" {
			t.Errorf("content-type = %q", ct)
		}
		if ce := r.Header.Get("Content-Encoding"); ce != "gzip" {
			t.Errorf("content-encoding = %q, want gzip", ce)
		}
		gotAuth = r.Header.Get("Authorization")
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = gz.Close() }()
		b, _ := io.ReadAll(gz)
		if err := proto.Unmarshal(b, &got); err != nil {
			t.Error(err)
		}
	})

	exp := &otlptraces.Exporter{
		Client:   client,
		Header:   http.Header{"Authorization": {"Bearer secret"}},
		Resource: []traces.Attr{traces.String("service.name", "test")},
	}

	// Empty batch is a no-op.
	if err := exp.Export(t.Context(), nil); err != nil || calls != 0 {
		t.Fatalf("empty batch: err=%v calls=%d", err, calls)
	}

	ids := traces.RandomIDs(nil)
	ref := traces.SpanRef{
		TraceID: ids.NewTraceID(),
		SpanID:  ids.NewSpanID(),
		Sampled: true,
	}
	now := time.Now()
	err := exp.Export(t.Context(), []traces.Record{
		{
			Ref:   ref,
			Scope: traces.Scope{Name: "s"},
			Name:  "op",
			Kind:  traces.SpanKindServer,
			Start: now,
			End:   now.Add(time.Millisecond),
			Attrs: []traces.Attr{
				traces.Int("n", 1),
				traces.Strings("tags", "a", "b"),
			},
			Err: errors.New("failed"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotURL != otlptraces.DefaultEndpoint {
		t.Fatalf("url = %q, want %q", gotURL, otlptraces.DefaultEndpoint)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("auth = %q", gotAuth)
	}
	spans := got.GetResourceSpans()[0].GetScopeSpans()[0].GetSpans()
	if len(spans) != 1 ||
		spans[0].GetName() != "op" ||
		spans[0].GetKind() != tracepb.Span_SPAN_KIND_SERVER {
		t.Fatalf("unexpected %v", spans)
	}
	if v := spans[0].GetAttributes()[1].GetValue().GetArrayValue().GetValues(); len(v) != 2 {
		t.Fatalf("array attr: %v", v)
	}
	if spans[0].GetStatus().GetCode() != tracepb.Status_STATUS_CODE_ERROR {
		t.Fatalf("status = %v", spans[0].GetStatus())
	}
	if spans[0].GetFlags()&uint32(tracepb.SpanFlags_SPAN_FLAGS_CONTEXT_HAS_IS_REMOTE_MASK) != 0 {
		t.Fatalf("root span should not set HAS_IS_REMOTE flag: %#x", spans[0].GetFlags())
	}
}

func TestExporter_DisableGzipAndSchemaURL(t *testing.T) {
	var got tracepb.TracesData
	var gotAPIKey string
	client := clientForHandler(func(_ http.ResponseWriter, r *http.Request) {
		if ce := r.Header.Get("Content-Encoding"); ce != "" {
			t.Errorf("content-encoding = %q, want empty", ce)
		}
		gotAPIKey = r.Header.Get("Api-Key")
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		if err := proto.Unmarshal(b, &got); err != nil {
			t.Errorf("unmarshal: %v", err)
		}
	})

	const schema = "https://opentelemetry.io/schemas/1.30.0"
	exp := &otlptraces.Exporter{
		Client:      client,
		Header:      http.Header{"api-key": {"nr-secret"}},
		SchemaURL:   schema,
		DisableGzip: true,
	}

	ids := traces.RandomIDs(nil)
	parent := traces.SpanRef{TraceID: ids.NewTraceID(), SpanID: ids.NewSpanID(), Sampled: true}
	child := traces.SpanRef{TraceID: parent.TraceID, SpanID: ids.NewSpanID(), Sampled: true}
	now := time.Now()
	err := exp.Export(t.Context(), []traces.Record{
		{
			Ref:    child,
			Parent: parent,
			Scope:  traces.Scope{Name: "s"},
			Name:   "op",
			Kind:   traces.SpanKindServer,
			Start:  now,
			End:    now.Add(time.Millisecond),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotAPIKey != "nr-secret" {
		t.Fatalf("api-key = %q, want nr-secret", gotAPIKey)
	}
	rs := got.GetResourceSpans()[0]
	if rs.GetSchemaUrl() != schema || rs.GetScopeSpans()[0].GetSchemaUrl() != schema {
		t.Fatalf("schema_url mismatch: rs=%q ss=%q", rs.GetSchemaUrl(), rs.GetScopeSpans()[0].GetSchemaUrl())
	}
	sp := rs.GetScopeSpans()[0].GetSpans()[0]
	wantFlags := uint32(0x01) |
		uint32(tracepb.SpanFlags_SPAN_FLAGS_CONTEXT_HAS_IS_REMOTE_MASK) |
		uint32(tracepb.SpanFlags_SPAN_FLAGS_CONTEXT_IS_REMOTE_MASK)
	if sp.GetFlags() != wantFlags {
		t.Fatalf("flags = %#x, want %#x", sp.GetFlags(), wantFlags)
	}
}
