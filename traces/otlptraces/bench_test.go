package otlptraces

import (
	"context"
	"net/http"
	"testing"
	"time"

	"go.pact.im/x/traces"
)

func BenchmarkExporter_Encode(b *testing.B) {
	exp := &Exporter{
		Resource:  append(DefaultResource(), traces.String("service.name", "bench")),
		SchemaURL: SchemaURL,
	}
	ids := traces.RandomIDs(nil)
	now := time.Now()
	batch := make([]traces.Record, 64)
	for i := range batch {
		batch[i] = traces.Record{
			Ref: traces.SpanRef{
				TraceID: ids.NewTraceID(),
				SpanID:  ids.NewSpanID(),
				Sampled: true,
			},
			Scope: traces.Scope{Name: "go.pact.im/x/traces/httptraces", SchemaURL: SchemaURL},
			Name:  "GET /users/{id}",
			Kind:  traces.SpanKindServer,
			Start: now,
			End:   now.Add(time.Millisecond),
			Attrs: []traces.Attr{
				traces.String("http.request.method", "GET"),
				traces.Int("http.response.status_code", 200),
				traces.String("http.route", "/users/{id}"),
			},
		}
	}

	b.ReportAllocs()
	for b.Loop() {
		_ = exp.encode(batch)
	}
}

type benchNestedMarshaler struct {
	id    string
	roles []string
}

func (m benchNestedMarshaler) MarshalTrace(e traces.ValueEncoder) {
	e.Map(func(me traces.MapEncoder) {
		me.String("id", m.id)
		me.Int("count", len(m.roles))
		me.Array("roles", func(elem traces.ValueEncoder) {
			for _, r := range m.roles {
				elem.String(r)
			}
		})
	})
}

func BenchmarkWireEncoder_NestedMap(b *testing.B) {
	attr := traces.Marshal("user", benchNestedMarshaler{
		id:    "u_42",
		roles: []string{"admin", "editor"},
	})
	var enc wireEncoder
	enc.buf = make([]byte, 0, 256)
	enc.stack = enc.inlineFrames[:0]

	b.Run("NestedMap", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			enc.buf = enc.buf[:0]
			enc.stack = enc.stack[:0]
			attr.Encode(&enc)
		}
	})
}

func BenchmarkExporter_Encode_MultiScope(b *testing.B) {
	ids := traces.RandomIDs(nil)
	now := time.Now()
	makeBatch := func(nScopes int) []traces.Record {
		batch := make([]traces.Record, 64)
		for i := range batch {
			batch[i] = traces.Record{
				Ref: traces.SpanRef{
					TraceID: ids.NewTraceID(),
					SpanID:  ids.NewSpanID(),
					Sampled: true,
				},
				Scope: traces.Scope{Name: "scope-" + string(rune('a'+(i%nScopes)))},
				Name:  "op",
				Kind:  traces.SpanKindInternal,
				Start: now,
				End:   now.Add(time.Millisecond),
			}
		}
		return batch
	}
	exp := &Exporter{SchemaURL: SchemaURL}
	for _, tc := range []struct {
		name    string
		nScopes int
	}{
		{"Linear_4Scopes", 4},
		{"Map_12Scopes", 12},
	} {
		batch := makeBatch(tc.nScopes)
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = exp.encode(batch)
			}
		})
	}
}

func BenchmarkExporter_Export(b *testing.B) {
	ids := traces.RandomIDs(nil)
	now := time.Now()
	batch := make([]traces.Record, 64)
	for i := range batch {
		batch[i] = traces.Record{
			Ref:   traces.SpanRef{TraceID: ids.NewTraceID(), SpanID: ids.NewSpanID(), Sampled: true},
			Scope: traces.Scope{Name: "bench"},
			Name:  "GET /users/{id}",
			Kind:  traces.SpanKindServer,
			Start: now,
			End:   now.Add(time.Millisecond),
			Attrs: []traces.Attr{
				traces.String("http.request.method", "GET"),
				traces.Int("http.response.status_code", 200),
			},
		}
	}
	okClient := clientFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})
	ctx := context.Background()

	b.Run("Gzip", func(b *testing.B) {
		exp := &Exporter{Client: okClient, SchemaURL: SchemaURL}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := exp.Export(ctx, batch); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("DisableGzip", func(b *testing.B) {
		exp := &Exporter{Client: okClient, SchemaURL: SchemaURL, DisableGzip: true}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := exp.Export(ctx, batch); err != nil {
				b.Fatal(err)
			}
		}
	})
}
