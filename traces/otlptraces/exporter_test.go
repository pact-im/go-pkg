package otlptraces

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"go.pact.im/x/httpclient"

	"go.pact.im/x/traces"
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
	var got decodedTracesData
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
		got, err = decodeTracesData(b)
		if err != nil {
			t.Error(err)
		}
	})

	exp := &Exporter{
		Client:   client,
		Header:   http.Header{"Authorization": {"Bearer secret"}},
		Resource: []traces.Attr{traces.String("service.name", "test")},
	}

	// Empty batch is a no-op.
	if n, err := exp.Export(t.Context(), nil); n != 0 || err != nil || calls != 0 {
		t.Fatalf("empty batch: n=%d err=%v calls=%d", n, err, calls)
	}

	ids := traces.RandomIDs(nil)
	ref := traces.SpanRef{
		TraceID: ids.NewTraceID(),
		SpanID:  ids.NewSpanID(),
		Sampled: true,
	}
	now := time.Now()
	exported, err := exp.Export(t.Context(), []traces.Record{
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
				traces.Bool("ok", true),
				traces.Float64("ratio", 0.5),
				traces.Bytes("raw", []byte{1, 2}),
				traces.Map("meta", traces.String("env", "prod")),
			},
			Err: errors.New("failed"),
		},
	})
	if err != nil || exported != 1 {
		t.Fatalf("Export() = (%d, %v), want (1, nil)", exported, err)
	}
	if gotURL != DefaultEndpoint {
		t.Fatalf("url = %q, want %q", gotURL, DefaultEndpoint)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("auth = %q", gotAuth)
	}
	spans := got.ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 1 ||
		spans[0].Name != "op" ||
		spans[0].Kind != uint64(traces.SpanKindServer) {
		t.Fatalf("unexpected %+v", spans)
	}
	attrs := spans[0].Attributes
	if len(attrs) != 6 ||
		attrs[0].Value.IntVal != 1 ||
		len(attrs[1].Value.ArrayVal) != 2 ||
		!attrs[2].Value.BoolVal ||
		attrs[3].Value.DoubleVal != 0.5 ||
		len(attrs[4].Value.BytesVal) != 2 ||
		attrs[5].Value.KVListVal[0].Key != "env" {
		t.Fatalf("unexpected encoded attrs: %+v", attrs)
	}
	if spans[0].Status == nil || spans[0].Status.Code != statusCodeError {
		t.Fatalf("status = %+v", spans[0].Status)
	}
	if spans[0].Flags&spanFlagsContextHasIsRemoteMask != 0 {
		t.Fatalf("root span should not set HAS_IS_REMOTE flag: %#x", spans[0].Flags)
	}
}

func TestExporter_DisableGzipAndSchemaURL(t *testing.T) {
	var got decodedTracesData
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
		got, err = decodeTracesData(b)
		if err != nil {
			t.Errorf("decode: %v", err)
		}
	})

	const scopeSchema = SchemaURL
	exp := &Exporter{
		Client: client,
		Header: http.Header{"api-key": {"nr-secret"}},
		Resource: []traces.Attr{
			traces.String("service.name", "old"),
			traces.String("service.name", "new"),
		},
		SchemaURL:   SchemaURL,
		DisableGzip: true,
	}

	ts, err := traces.ParseTraceState("rojo=00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}

	ids := traces.RandomIDs(nil)
	remoteParent := traces.SpanRef{
		TraceID:    ids.NewTraceID(),
		SpanID:     ids.NewSpanID(),
		Sampled:    true,
		Remote:     true,
		TraceState: ts,
	}
	child := traces.SpanRef{
		TraceID:    remoteParent.TraceID,
		SpanID:     ids.NewSpanID(),
		Sampled:    true,
		TraceState: ts,
	}
	localChild := traces.SpanRef{
		TraceID:    child.TraceID,
		SpanID:     ids.NewSpanID(),
		Sampled:    true,
		TraceState: ts,
	}
	now := time.Now()
	exported, err := exp.Export(t.Context(), []traces.Record{
		{
			Ref:    child,
			Parent: remoteParent,
			Scope:  traces.Scope{Name: "s", Version: "1.2.3", SchemaURL: scopeSchema},
			Name:   "op-remote",
			Kind:   traces.SpanKindServer,
			Start:  now,
			End:    now.Add(time.Millisecond),
		},
		{
			Ref:    localChild,
			Parent: child,
			Scope:  traces.Scope{Name: "app"},
			Name:   "op-local",
			Kind:   traces.SpanKindInternal,
			Start:  now,
			End:    now.Add(time.Millisecond),
		},
	})
	if err != nil || exported != 2 {
		t.Fatalf("Export() = (%d, %v), want (2, nil)", exported, err)
	}
	if gotAPIKey != "nr-secret" {
		t.Fatalf("api-key = %q, want nr-secret", gotAPIKey)
	}
	rs := got.ResourceSpans[0]
	if len(rs.ResourceAttrs) != 1 || rs.ResourceAttrs[0].Value.StringVal != "new" {
		t.Fatalf("resource dedup mismatch: %+v", rs.ResourceAttrs)
	}
	if rs.SchemaURL != SchemaURL {
		t.Fatalf("rs schema_url = %q, want %q", rs.SchemaURL, SchemaURL)
	}
	if len(rs.ScopeSpans) != 2 {
		t.Fatalf("got %d scope spans, want 2", len(rs.ScopeSpans))
	}
	ss0 := rs.ScopeSpans[0]
	if ss0.SchemaURL != scopeSchema || ss0.ScopeVersion != "1.2.3" {
		t.Fatalf("ss0 = %+v", ss0)
	}
	ss1 := rs.ScopeSpans[1]
	if ss1.SchemaURL != "" {
		t.Fatalf("app scope should have empty schema_url, got %q", ss1.SchemaURL)
	}

	spRemote := ss0.Spans[0]
	if spRemote.TraceState != "rojo=00f067aa0ba902b7" {
		t.Fatalf("trace_state = %q", spRemote.TraceState)
	}
	wantRemoteFlags := flagSampled | spanFlagsContextHasIsRemoteMask | spanFlagsContextIsRemoteMask
	if spRemote.Flags != wantRemoteFlags {
		t.Fatalf("remote flags = %#x, want %#x", spRemote.Flags, wantRemoteFlags)
	}

	spLocal := ss1.Spans[0]
	wantLocalFlags := flagSampled | spanFlagsContextHasIsRemoteMask
	if spLocal.Flags != wantLocalFlags {
		t.Fatalf("local flags = %#x, want %#x", spLocal.Flags, wantLocalFlags)
	}
}

func TestExporter_ManyScopes(t *testing.T) {
	var got decodedTracesData
	client := clientForHandler(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		got, err = decodeTracesData(body)
		if err != nil {
			t.Errorf("decode: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	})

	now := time.Unix(1_700_000_000, 0).UTC()
	batch := make([]traces.Record, 12)
	for i := range batch {
		attrs := make([]traces.Attr, 0, 20)
		for j := range 4 {
			attrs = append(attrs,
				traces.String("s", "val"),
				traces.Int("i", i*10+j),
				traces.Bool("b", j%2 == 0),
				traces.Float64("f", float64(i)+0.5),
				traces.Bytes("bin", []byte{byte(i), byte(j)}),
			)
		}
		batch[i] = traces.Record{
			Ref: traces.SpanRef{
				TraceID: traces.TraceID{byte(i + 1)},
				SpanID:  traces.SpanID{byte(i + 1)},
				Sampled: true,
			},
			Scope: traces.Scope{Name: "scope-" + string(rune('a'+i))},
			Name:  "op",
			Kind:  traces.SpanKindInternal,
			Start: now,
			End:   now.Add(time.Millisecond),
			Attrs: attrs,
		}
	}

	exp := &Exporter{
		Client:      client,
		Endpoint:    "http://collector.test/v1/traces",
		DisableGzip: true,
		Resource:    []traces.Attr{traces.String("service.name", "svc")},
	}
	if n, err := exp.Export(t.Context(), batch); err != nil || n != len(batch) {
		t.Fatalf("Export() = (%d, %v), want (%d, nil)", n, err, len(batch))
	}
	rs := got.ResourceSpans[0]
	if len(rs.ScopeSpans) != 12 {
		t.Fatalf("got %d scope spans, want 12", len(rs.ScopeSpans))
	}
	firstInt := rs.ScopeSpans[0].Spans[0].Attributes[1].Value.IntVal
	lastInt := rs.ScopeSpans[11].Spans[0].Attributes[16].Value.IntVal
	if firstInt != 0 || lastInt != 113 {
		t.Fatalf("int values = (%d, %d), want (0, 113)", firstInt, lastInt)
	}
}

func TestExporter_PartialSuccess(t *testing.T) {
	encodePartial := func(rejected int64, msg string) []byte {
		var inner []byte
		if rejected != 0 {
			inner = protowire.AppendTag(inner, 1, protowire.VarintType)
			inner = protowire.AppendVarint(inner, uint64(rejected))
		}
		if msg != "" {
			inner = protowire.AppendTag(inner, 2, protowire.BytesType)
			inner = protowire.AppendString(inner, msg)
		}
		var out []byte
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		return protowire.AppendBytes(out, inner)
	}

	sampleBatch := []traces.Record{
		{Ref: traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{1}, Sampled: true}, Name: "op1"},
		{Ref: traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{2}, Sampled: true}, Name: "op2"},
		{Ref: traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{3}, Sampled: true}, Name: "op3"},
		{Ref: traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{4}, Sampled: true}, Name: "op4"},
		{Ref: traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{5}, Sampled: true}, Name: "op5"},
	}

	tests := []struct {
		name         string
		contentType  string
		respBody     []byte
		wantExported int
		wantErr      bool
		wantRejected int64
		wantMsg      string
		wantErrStr   string
	}{
		{
			name:         "rejected and message",
			contentType:  "application/x-protobuf",
			respBody:     encodePartial(3, "attribute limit exceeded"),
			wantExported: 2,
			wantErr:      true,
			wantRejected: 3,
			wantMsg:      "attribute limit exceeded",
			wantErrStr:   "otlptraces: partial success: 3 spans rejected: attribute limit exceeded",
		},
		{
			name:         "rejected only with charset param",
			contentType:  "application/x-protobuf; charset=utf-8",
			respBody:     encodePartial(2, ""),
			wantExported: 3,
			wantErr:      true,
			wantRejected: 2,
			wantErrStr:   "otlptraces: partial success: 2 spans rejected",
		},
		{
			name:         "message only",
			contentType:  "application/x-protobuf",
			respBody:     encodePartial(0, "deprecated schema"),
			wantExported: 5,
			wantErr:      true,
			wantMsg:      "deprecated schema",
			wantErrStr:   "otlptraces: partial success: deprecated schema",
		},
		{
			name:         "empty partial_success returns nil",
			contentType:  "application/x-protobuf",
			respBody:     encodePartial(0, ""),
			wantExported: 5,
			wantErr:      false,
		},
		{
			name:         "negative rejected_spans without message returns nil",
			contentType:  "application/x-protobuf",
			respBody:     encodePartial(-1, ""),
			wantExported: 5,
			wantErr:      false,
		},
		{
			name:         "negative rejected_spans with message returns PartialSuccessError",
			contentType:  "application/x-protobuf",
			respBody:     encodePartial(-1, "warning"),
			wantExported: 5,
			wantErr:      true,
			wantRejected: -1,
			wantMsg:      "warning",
			wantErrStr:   "otlptraces: partial success: warning",
		},
		{
			name:         "large partial_success message above 4 KiB not truncated",
			contentType:  "application/x-protobuf",
			respBody:     encodePartial(1, strings.Repeat("m", 5000)),
			wantExported: 4,
			wantErr:      true,
			wantRejected: 1,
			wantMsg:      strings.Repeat("m", 5000),
			wantErrStr:   "otlptraces: partial success: 1 spans rejected: " + strings.Repeat("m", 5000),
		},
		{
			name:         "non-protobuf 200 body ignored",
			contentType:  "text/plain",
			respBody:     []byte("ok"),
			wantExported: 5,
			wantErr:      false,
		},
		{
			name:         "malformed protobuf 200 body ignored",
			contentType:  "application/x-protobuf",
			respBody:     []byte{0x80, 0xff},
			wantExported: 5,
			wantErr:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := &Exporter{
				DisableGzip: true,
				Client: clientForHandler(func(w http.ResponseWriter, _ *http.Request) {
					if tt.contentType != "" {
						w.Header().Set("Content-Type", tt.contentType)
					}
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(tt.respBody)
				}),
			}
			exported, err := exp.Export(t.Context(), sampleBatch)
			if exported != tt.wantExported {
				t.Fatalf("exported = %d, want %d", exported, tt.wantExported)
			}
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("Export() = %v, want nil", err)
				}
				return
			}
			psErr, ok := err.(*PartialSuccessError)
			if !ok {
				t.Fatalf("Export() = %T (%v), want direct *PartialSuccessError", err, err)
			}
			if psErr.RejectedSpans != tt.wantRejected || psErr.Message != tt.wantMsg {
				t.Fatalf("PartialSuccessError = %+v, want rejected=%d msg=%q", psErr, tt.wantRejected, tt.wantMsg)
			}
			if psErr.Error() != tt.wantErrStr {
				t.Fatalf("Error() = %q, want %q", psErr.Error(), tt.wantErrStr)
			}
			// PartialSuccessError must not match *HTTPError.
			if _, ok := errors.AsType[*HTTPError](err); ok {
				t.Fatalf("PartialSuccessError unexpectedly matched *HTTPError")
			}
		})
	}
}

func TestExporter_ErrorStatusAndFailures(t *testing.T) {
	sampleBatch := []traces.Record{{
		Ref:  traces.SpanRef{TraceID: traces.TraceID{1}, SpanID: traces.SpanID{1}, Sampled: true},
		Name: "op",
	}}

	t.Run("protobuf google.rpc.Status with details", func(t *testing.T) {
		detail, err := anypb.New(&errdetails.BadRequest{
			FieldViolations: []*errdetails.BadRequest_FieldViolation{
				{Field: "trace_id", Description: "invalid length"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		rawStatus, err := proto.Marshal(&status.Status{
			Code:    3, // INVALID_ARGUMENT
			Message: "invalid trace payload",
			Details: []*anypb.Any{detail},
		})
		if err != nil {
			t.Fatal(err)
		}

		exp := &Exporter{
			DisableGzip: true,
			Client: clientForHandler(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/x-protobuf")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write(rawStatus)
			}),
		}
		n, err := exp.Export(t.Context(), sampleBatch)
		if n != 0 {
			t.Fatalf("exported = %d, want 0", n)
		}
		httpErr, ok := err.(*HTTPError)
		if !ok {
			t.Fatalf("Export() = %T (%v), want direct *HTTPError", err, err)
		}
		if httpErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("StatusCode = %d", httpErr.StatusCode)
		}
		if httpErr.Status == nil || httpErr.Status.GetCode() != 3 || httpErr.Status.GetMessage() != "invalid trace payload" {
			t.Fatalf("Status = %+v", httpErr.Status)
		}
		if len(httpErr.Status.GetDetails()) != 1 {
			t.Fatalf("Details len = %d, want 1", len(httpErr.Status.GetDetails()))
		}
		var br errdetails.BadRequest
		if err := httpErr.Status.GetDetails()[0].UnmarshalTo(&br); err != nil {
			t.Fatalf("UnmarshalTo BadRequest: %v", err)
		}
		if len(br.FieldViolations) != 1 || br.FieldViolations[0].Field != "trace_id" {
			t.Fatalf("FieldViolations = %+v", br.FieldViolations)
		}
		if want := "otlptraces: HTTP 400: invalid trace payload"; httpErr.Error() != want {
			t.Fatalf("Error() = %q, want %q", httpErr.Error(), want)
		}
	})

	t.Run("protobuf Status with empty Message formats code instead of binary body", func(t *testing.T) {
		rawStatus, err := proto.Marshal(&status.Status{Code: 14}) // UNAVAILABLE
		if err != nil {
			t.Fatal(err)
		}
		exp := &Exporter{
			DisableGzip: true,
			Client: clientForHandler(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/x-protobuf")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write(rawStatus)
			}),
		}
		n, err := exp.Export(t.Context(), sampleBatch)
		if n != 0 {
			t.Fatalf("exported = %d, want 0", n)
		}
		httpErr, ok := err.(*HTTPError)
		if !ok {
			t.Fatalf("Export() = %T (%v), want direct *HTTPError", err, err)
		}
		if httpErr.Status == nil || httpErr.Status.GetCode() != 14 {
			t.Fatalf("Status = %+v", httpErr.Status)
		}
		if want := "otlptraces: HTTP 503: rpc status code 14"; httpErr.Error() != want {
			t.Fatalf("Error() = %q, want %q", httpErr.Error(), want)
		}
	})

	t.Run("plain text error keeps nil Status", func(t *testing.T) {
		exp := &Exporter{
			DisableGzip: true,
			Client: clientForHandler(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				w.Header().Set("Retry-After", "5")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("overloaded"))
			}),
		}
		n, err := exp.Export(t.Context(), sampleBatch)
		if n != 0 {
			t.Fatalf("exported = %d, want 0", n)
		}
		httpErr, ok := err.(*HTTPError)
		if !ok {
			t.Fatalf("Export() = %T (%v), want direct *HTTPError", err, err)
		}
		if httpErr.Status != nil {
			t.Fatalf("expected nil Status, got %+v", httpErr.Status)
		}
		if !httpErr.Retryable() || httpErr.RetryAfter(time.Now()) != 5*time.Second {
			t.Fatalf("retry metadata mismatch: retryable=%v", httpErr.Retryable())
		}
		if want := "otlptraces: HTTP 503: overloaded"; httpErr.Error() != want {
			t.Fatalf("Error() = %q, want %q", httpErr.Error(), want)
		}
	})

	t.Run("malformed protobuf error falls back to raw body", func(t *testing.T) {
		exp := &Exporter{
			DisableGzip: true,
			Client: clientForHandler(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/x-protobuf")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte{0x80, 0xff})
			}),
		}
		n, err := exp.Export(t.Context(), sampleBatch)
		if n != 0 {
			t.Fatalf("exported = %d, want 0", n)
		}
		httpErr, ok := err.(*HTTPError)
		if !ok {
			t.Fatalf("Export() = %T (%v), want direct *HTTPError", err, err)
		}
		if httpErr.Status != nil {
			t.Fatalf("expected nil Status on malformed protobuf, got %+v", httpErr.Status)
		}
	})

	t.Run("invalid endpoint", func(t *testing.T) {
		exp := &Exporter{Endpoint: "://bad-url", DisableGzip: true}
		if n, err := exp.Export(t.Context(), sampleBatch); n != 0 || err == nil {
			t.Fatalf("Export() = (%d, %v), want (0, err)", n, err)
		}
	})

	t.Run("client transport error", func(t *testing.T) {
		wantErr := errors.New("dial failed")
		exp := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return nil, wantErr
			}),
		}
		if n, err := exp.Export(t.Context(), sampleBatch); n != 0 || !errors.Is(err, wantErr) {
			t.Fatalf("Export() = (%d, %v), want (0, %v)", n, err, wantErr)
		}
	})

	t.Run("2xx response body read error", func(t *testing.T) {
		readErr := errors.New("connection reset")
		for _, ct := range []string{"", "application/x-protobuf"} {
			t.Run("ct="+ct, func(t *testing.T) {
				hdr := make(http.Header)
				if ct != "" {
					hdr.Set("Content-Type", ct)
				}
				exp := &Exporter{
					DisableGzip: true,
					Client: clientFunc(func(*http.Request) (*http.Response, error) {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     hdr,
							Body:       errReadCloser{readErr: readErr},
						}, nil
					}),
				}
				n, err := exp.Export(t.Context(), sampleBatch)
				if n != 0 || !errors.Is(err, readErr) || !strings.Contains(err.Error(), "read response") {
					t.Fatalf("Export() = (%d, %v), want (0, wrapped %v)", n, err, readErr)
				}
			})
		}
	})

	t.Run("default client with canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		exp := &Exporter{DisableGzip: true}
		if n, err := exp.Export(ctx, sampleBatch); n != 0 || !errors.Is(err, context.Canceled) {
			t.Fatalf("Export() = (%d, %v), want (0, context.Canceled)", n, err)
		}
	})

	t.Run("204 NoBody response succeeds", func(t *testing.T) {
		exp := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Body:       http.NoBody,
				}, nil
			}),
		}
		if n, err := exp.Export(t.Context(), sampleBatch); n != len(sampleBatch) || err != nil {
			t.Fatalf("Export() = (%d, %v), want (%d, nil)", n, err, len(sampleBatch))
		}
	})

	t.Run("response body close errors on 200 and joined with 500 HTTPError", func(t *testing.T) {
		closeErr := errors.New("close failed")

		expOK := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       errReadCloser{readErr: io.EOF, closeErr: closeErr},
				}, nil
			}),
		}
		if _, err := expOK.Export(t.Context(), sampleBatch); !errors.Is(err, closeErr) {
			t.Fatalf("200 close err = %v, want %v", err, closeErr)
		}

		exp500 := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     make(http.Header),
					Body:       errReadCloser{readErr: io.EOF, closeErr: closeErr},
				}, nil
			}),
		}
		_, err := exp500.Export(t.Context(), sampleBatch)
		if !errors.Is(err, closeErr) {
			t.Fatalf("500 joined err missing closeErr: %v", err)
		}
		if herr, ok := errors.AsType[*HTTPError](err); !ok || herr.StatusCode != http.StatusInternalServerError {
			t.Fatalf("500 joined err missing *HTTPError: %v", err)
		}
	})

	t.Run("PartialSuccessError clamps rejected count exceeding batch length", func(t *testing.T) {
		var ps []byte
		ps = protowire.AppendTag(ps, 1, protowire.VarintType)
		ps = protowire.AppendVarint(ps, 999)
		var resp []byte
		resp = protowire.AppendTag(resp, 1, protowire.BytesType)
		resp = protowire.AppendBytes(resp, ps)

		exp := &Exporter{
			DisableGzip: true,
			Client: clientForHandler(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/x-protobuf")
				_, _ = w.Write(resp)
			}),
		}
		n, err := exp.Export(t.Context(), sampleBatch)
		if n != 0 {
			t.Fatalf("exported = %d, want 0 (clamped)", n)
		}
		if pe, ok := errors.AsType[*PartialSuccessError](err); !ok || pe.RejectedSpans != 999 {
			t.Fatalf("err = %v, want *PartialSuccessError(999)", err)
		}
	})

	t.Run("error body truncated at 4 KiB, drained for keep-alive, and headers protected", func(t *testing.T) {
		bigErr := strings.Repeat("Z", 8192)
		var gotCT, gotCE string
		var gotCustom []string
		var bodyReader *bytes.Reader
		exp := &Exporter{
			DisableGzip: true,
			Header: http.Header{
				"Content-Type":     []string{"text/plain"},
				"Content-Encoding": []string{"gzip"},
				"x-multi":          []string{"a", "b"},
			},
			Client: clientFunc(func(r *http.Request) (*http.Response, error) {
				gotCT = r.Header.Get("Content-Type")
				gotCE = r.Header.Get("Content-Encoding")
				gotCustom = slices.Clone(r.Header.Values("X-Multi"))
				bodyReader = bytes.NewReader([]byte(bigErr))
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(bodyReader),
				}, nil
			}),
		}
		_, err := exp.Export(t.Context(), sampleBatch)
		if gotCT != "application/x-protobuf" {
			t.Fatalf("Content-Type = %q, want application/x-protobuf", gotCT)
		}
		if gotCE != "" {
			t.Fatalf("Content-Encoding = %q, want empty when DisableGzip=true", gotCE)
		}
		if len(gotCustom) != 2 || gotCustom[0] != "a" || gotCustom[1] != "b" {
			t.Fatalf("X-Multi = %v, want [a b]", gotCustom)
		}
		herr, ok := errors.AsType[*HTTPError](err)
		if !ok || len(herr.Body) != maxErrorBodySize {
			t.Fatalf("len(herr.Body) = %d, want %d", len(herr.Body), maxErrorBodySize)
		}
		if bodyReader.Len() != 0 {
			t.Fatalf("non-2xx body not drained: %d unread bytes remaining", bodyReader.Len())
		}
	})

	t.Run("gzip-compressed 2xx PartialSuccess and >4 KiB protobuf error Status", func(t *testing.T) {
		compress := func(raw []byte) []byte {
			var buf bytes.Buffer
			gw := gzip.NewWriter(&buf)
			_, _ = gw.Write(raw)
			_ = gw.Close()
			return buf.Bytes()
		}

		// 2xx gzipped protobuf PartialSuccessResponse.
		var ps []byte
		ps = protowire.AppendTag(ps, 1, protowire.VarintType)
		ps = protowire.AppendVarint(ps, 1)
		ps = protowire.AppendTag(ps, 2, protowire.BytesType)
		ps = protowire.AppendString(ps, "compressed warning")
		var respBytes []byte
		respBytes = protowire.AppendTag(respBytes, 1, protowire.BytesType)
		respBytes = protowire.AppendBytes(respBytes, ps)

		expOK := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header: http.Header{
						"Content-Type":     []string{"application/x-protobuf"},
						"Content-Encoding": []string{"gzip"},
					},
					Body: io.NopCloser(bytes.NewReader(compress(respBytes))),
				}, nil
			}),
		}
		n, err := expOK.Export(t.Context(), sampleBatch)
		pe, ok := errors.AsType[*PartialSuccessError](err)
		if n != 0 || !ok || pe.RejectedSpans != 1 || pe.Message != "compressed warning" {
			t.Fatalf("gzipped 2xx PartialSuccess = (%d, %v)", n, err)
		}

		// 2xx corrupted gzip header returns read error.
		expBadGz := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header: http.Header{
						"Content-Type":     []string{"application/x-protobuf"},
						"Content-Encoding": []string{"gzip"},
					},
					Body: io.NopCloser(bytes.NewReader([]byte("not-gzip"))),
				}, nil
			}),
		}
		if n, err := expBadGz.Export(t.Context(), sampleBatch); n != 0 || err == nil || !strings.Contains(err.Error(), "read response") {
			t.Fatalf("corrupted gzip 2xx = (%d, %v), want read response error", n, err)
		}

		// Non-2xx gzipped protobuf Status > 4 KiB decodes Status intact and caps Body to 4 KiB.
		longMsg := strings.Repeat("E", 5000)
		rawStatus, err := proto.Marshal(&status.Status{Code: 3, Message: longMsg})
		if err != nil {
			t.Fatal(err)
		}
		expErr := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header: http.Header{
						"Content-Type":     []string{"application/x-protobuf"},
						"Content-Encoding": []string{"gzip"},
					},
					Body: io.NopCloser(bytes.NewReader(compress(rawStatus))),
				}, nil
			}),
		}
		n, err = expErr.Export(t.Context(), sampleBatch)
		herr, ok := errors.AsType[*HTTPError](err)
		if n != 0 || !ok || herr.Status == nil || herr.Status.GetMessage() != longMsg {
			t.Fatalf("large gzipped Status = (%d, %v, status=%+v)", n, err, herr)
		}
		if len(herr.Body) != maxErrorBodySize {
			t.Fatalf("len(herr.Body) = %d, want %d", len(herr.Body), maxErrorBodySize)
		}

		// Non-2xx gzipped protobuf with corrupted CRC32 checksum must NOT unmarshal Status.
		corruptGz := compress(rawStatus)
		corruptGz[len(corruptGz)-8] ^= 0xff
		expCorrupt := &Exporter{
			DisableGzip: true,
			Client: clientFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header: http.Header{
						"Content-Type":     []string{"application/x-protobuf"},
						"Content-Encoding": []string{"gzip"},
					},
					Body: io.NopCloser(bytes.NewReader(corruptGz)),
				}, nil
			}),
		}
		_, err = expCorrupt.Export(t.Context(), sampleBatch)
		if herr, ok := errors.AsType[*HTTPError](err); !ok || herr.Status != nil {
			t.Fatalf("corrupt gzip checksum should leave Status nil, got (%v, status=%+v)", err, herr)
		}
	})
}

type errReadCloser struct {
	readErr  error
	closeErr error
}

func (e errReadCloser) Read([]byte) (int, error) { return 0, e.readErr }
func (e errReadCloser) Close() error             { return e.closeErr }

func TestExporter_EndToEndInMemoryServer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gotContentType, gotContentEncoding string
		var gotPayload []byte

		srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotContentType = r.Header.Get("Content-Type")
			gotContentEncoding = r.Header.Get("Content-Encoding")
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read request body: %v", err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			gotPayload = raw
			w.Header().Set("Content-Type", "application/x-protobuf")
			w.WriteHeader(http.StatusOK)
		}))
		client := srv.Client()

		now := time.Unix(1700000000, 0)
		batch := []traces.Record{{
			Ref: traces.SpanRef{
				TraceID: traces.TraceID{15: 7},
				SpanID:  traces.SpanID{7: 9},
				Sampled: true,
			},
			Scope: traces.Scope{Name: "e2e"},
			Name:  "GET /ping",
			Kind:  traces.SpanKindServer,
			Start: now,
			End:   now.Add(time.Millisecond),
			Attrs: []traces.Attr{traces.String("http.request.method", http.MethodGet)},
		}}

		exp := &Exporter{
			Endpoint:  srv.URL + "/v1/traces",
			Client:    client,
			SchemaURL: SchemaURL,
		}
		n, err := exp.Export(t.Context(), batch)
		if err != nil || n != 1 {
			t.Fatalf("Export = (%d, %v), want (1, nil)", n, err)
		}
		if gotContentType != "application/x-protobuf" || gotContentEncoding != "gzip" {
			t.Fatalf("headers = (%q, %q), want (application/x-protobuf, gzip)", gotContentType, gotContentEncoding)
		}

		gr, err := gzip.NewReader(bytes.NewReader(gotPayload))
		if err != nil {
			t.Fatalf("gzip.NewReader: %v", err)
		}
		defer func() { _ = gr.Close() }()
		wire, err := io.ReadAll(gr)
		if err != nil {
			t.Fatalf("read gzipped wire: %v", err)
		}
		decoded, err := decodeTracesData(wire)
		if err != nil {
			t.Fatalf("decodeTracesData: %v", err)
		}
		if len(decoded.ResourceSpans) != 1 || len(decoded.ResourceSpans[0].ScopeSpans) != 1 || len(decoded.ResourceSpans[0].ScopeSpans[0].Spans) != 1 {
			t.Fatalf("unexpected decoded structure: %+v", decoded)
		}
		if got := decoded.ResourceSpans[0].ScopeSpans[0].Spans[0].Name; got != "GET /ping" {
			t.Fatalf("decoded span name = %q, want GET /ping", got)
		}
	})
}
