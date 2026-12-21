package otelbridge_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/otelbridge"
	"go.pact.im/x/traces/tracestest"
)

func TestProviderInteroperability(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)
	provider := otelbridge.NewProvider(tr)

	ctx := t.Context()

	// Start a native traces root span with TraceState.
	ts, err := traces.ParseTraceState("congo=t61rcWkgMzE")
	if err != nil {
		t.Fatal(err)
	}
	remoteParent := traces.SpanRef{
		TraceID:    traces.TraceID{1},
		SpanID:     traces.SpanID{2},
		Sampled:    true,
		Remote:     true,
		TraceState: ts,
	}
	root := tr.Start(ctx, remoteParent, traces.SpanKindServer, "root")
	ctx = traces.NewContext(ctx, root.Ref())

	// Third-party library using OTel API starts a child span with version and schema URL.
	otelTracer := provider.Tracer("thirdparty/redis",
		oteltrace.WithInstrumentationVersion("2.0.0"),
		oteltrace.WithSchemaURL("https://opentelemetry.io/schemas/1.43.0"),
	)
	ctx, otelSpan := otelTracer.Start(ctx, "redis.get",
		oteltrace.WithSpanKind(oteltrace.SpanKindClient),
		oteltrace.WithAttributes(
			attribute.String("db.system.name", "redis"),
			attribute.Int64("db.count", 2),
			attribute.StringSlice("tags", []string{"a", "b"}),
		),
	)
	otelSpan.SetName("GET")
	otelSpan.AddEvent("ignored-event")
	otelSpan.AddLink(oteltrace.Link{})
	otelSpan.SetAttributes(attribute.Bool("cache.hit", false))
	otelSpan.RecordError(nil)
	otelSpan.SetStatus(codes.Ok, "ok")
	otelSpan.RecordError(errors.New("miss"))
	otelSpan.SetStatus(codes.Error, "") // empty description must not overwrite RecordError

	// Native traces child inside the OTel span sees OTel span as parent.
	leaf := tr.Start(ctx, traces.FromContext(ctx), traces.SpanKindInternal, "fallback")
	leaf.End(ctx)

	otelSpan.End()
	root.End(ctx)

	rootRec, ok1 := rec.Find("root")
	otelRec, ok2 := rec.Find("GET")
	leafRec, ok3 := rec.Find("fallback")
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("missing spans: %+v", rec.Records())
	}
	if !tracestest.IsChild(rootRec, otelRec) || !tracestest.IsChild(otelRec, leafRec) {
		t.Fatalf("broken span tree")
	}
	wantScope := traces.Scope{
		Name:      "thirdparty/redis",
		Version:   "2.0.0",
		SchemaURL: "https://opentelemetry.io/schemas/1.43.0",
	}
	if otelRec.Scope != wantScope || otelRec.Kind != traces.SpanKindClient {
		t.Fatalf("unexpected otel span: %+v", otelRec)
	}
	if otelSpan.SpanContext().TraceState().String() != "congo=t61rcWkgMzE" {
		t.Fatalf("otel SpanContext TraceState = %q", otelSpan.SpanContext().TraceState().String())
	}
	if leafRec.Ref.TraceState != ts {
		t.Fatalf("leaf TraceState = %q, want %q", leafRec.Ref.TraceState, ts)
	}
	if otelRec.Err == nil || otelRec.Err.Error() != "miss" {
		t.Fatalf("err = %v, want miss", otelRec.Err)
	}
	if v, _ := tracestest.Attr(otelRec, "db.system.name"); v != "redis" {
		t.Errorf("db.system.name = %v", v)
	}
	if v, _ := tracestest.Attr(otelRec, "cache.hit"); v != false {
		t.Errorf("cache.hit = %v", v)
	}
	if v, _ := tracestest.Attr(otelRec, "tags"); len(v.([]any)) != 2 || v.([]any)[0] != "a" || v.([]any)[1] != "b" {
		t.Errorf("tags = %#v, want [a b]", v)
	}
}

func TestProvider_WithNewRoot(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)
	provider := otelbridge.NewProvider(tr)

	ctx := t.Context()
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindServer, "root")
	ctx = traces.NewContext(ctx, root.Ref())

	_, detached := provider.Tracer("bg").Start(ctx, "job", oteltrace.WithNewRoot())
	detached.End()
	root.End(ctx)

	jobRec, ok := rec.Find("job")
	if !ok {
		t.Fatal("missing job span")
	}
	if jobRec.Parent.IsValid() || jobRec.Ref.TraceID == root.Ref().TraceID {
		t.Fatalf("expected detached root trace, got %+v", jobRec)
	}
}

func TestProvider_RemoteParentAndAllAttrTypes(t *testing.T) {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)
	provider := otelbridge.NewProvider(tr)

	ots, err := oteltrace.ParseTraceState("rojo=00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	sc := oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
		TraceID:    oteltrace.TraceID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16},
		SpanID:     oteltrace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
		TraceFlags: oteltrace.FlagsSampled,
		TraceState: ots,
		Remote:     true,
	})
	ctx := oteltrace.ContextWithSpanContext(t.Context(), sc)

	customStart := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	_, sp := provider.Tracer("lib").Start(ctx, "work",
		oteltrace.WithTimestamp(customStart),
		oteltrace.WithSpanKind(oteltrace.SpanKindProducer),
		oteltrace.WithAttributes(
			attribute.Bool("b", true),
			attribute.Float64("f", 1.5),
			attribute.BoolSlice("bs", []bool{true, false}),
			attribute.Int64Slice("is", []int64{1, 2}),
			attribute.Float64Slice("fs", []float64{1.1, 2.2}),
			attribute.ByteSlice("bin", []byte{0xde, 0xad}),
			attribute.Slice("sl",
				attribute.Value{},
				attribute.BoolValue(true),
				attribute.Int64Value(9),
				attribute.Float64Value(2.5),
				attribute.StringValue("x"),
				attribute.ByteSliceValue([]byte{1, 2}),
				attribute.StringSliceValue([]string{"s1", "s2"}),
				attribute.MapValue(attribute.String("inner", "ok")),
			),
			attribute.Map("mp",
				attribute.KeyValue{Key: "omit"},
				attribute.Bool("flag", true),
				attribute.Float64("ratio", 0.5),
				attribute.String("k", "v"),
				attribute.Int("n", 3),
				attribute.StringSlice("ss", []string{"p", "q"}),
				attribute.ByteSlice("bb", []byte{1}),
				attribute.Map("nested", attribute.Int("z", 7)),
			),
			attribute.KeyValue{Key: "empty"},
		),
	)
	if !sp.IsRecording() {
		t.Fatal("expected recording span")
	}
	if sp.TracerProvider() != provider {
		t.Fatal("unexpected TracerProvider")
	}
	sp.End()

	// SetStatus(Error, "") on a fresh span sets empty error; non-empty description overrides it.
	_, errEmptySp := provider.Tracer("status").Start(t.Context(), "status-empty")
	errEmptySp.SetStatus(codes.Error, "")
	errEmptySp.End()
	_, errDescSp := provider.Tracer("status").Start(t.Context(), "status-desc")
	errDescSp.SetStatus(codes.Error, "boom")
	errDescSp.End()

	got, ok := rec.Find("work")
	if !ok {
		t.Fatal("missing work span")
	}
	if !got.Start.Equal(customStart) {
		t.Fatalf("start = %v, want %v", got.Start, customStart)
	}
	if !got.Parent.Remote || got.Parent.TraceState.String() != "rojo=00f067aa0ba902b7" {
		t.Fatalf("parent = %+v, want Remote=true and TraceState", got.Parent)
	}
	if got.Kind != traces.SpanKindProducer {
		t.Fatalf("kind = %v, want Producer", got.Kind)
	}
	if v, _ := tracestest.Attr(got, "b"); v != true {
		t.Errorf("b = %v", v)
	}
	if v, _ := tracestest.Attr(got, "f"); v != 1.5 {
		t.Errorf("f = %v", v)
	}
	if _, ok := tracestest.Attr(got, "bs"); !ok {
		t.Error("missing bs attr")
	}
	if _, ok := tracestest.Attr(got, "is"); !ok {
		t.Error("missing is attr")
	}
	if _, ok := tracestest.Attr(got, "fs"); !ok {
		t.Error("missing fs attr")
	}
	if v, _ := tracestest.Attr(got, "bin"); len(v.([]byte)) != 2 {
		t.Errorf("bin = %#v", v)
	}
	if v, _ := tracestest.Attr(got, "sl"); len(v.([]any)) != 7 || v.([]any)[0] != true || v.([]any)[1] != int64(9) || v.([]any)[2] != 2.5 || v.([]any)[3] != "x" {
		t.Errorf("sl = %#v", v)
	}
	mpVal, _ := tracestest.Attr(got, "mp")
	mp := mpVal.(map[string]any)
	if mp["k"] != "v" || mp["n"] != int64(3) || mp["flag"] != true || mp["ratio"] != 0.5 {
		t.Errorf("mp = %#v", mp)
	}
	if _, hasOmit := mp["omit"]; hasOmit {
		t.Errorf("mp should omit EMPTY entry: %#v", mp)
	}
	if nested, ok := mp["nested"].(map[string]any); !ok || nested["z"] != int64(7) {
		t.Errorf("mp.nested = %#v", mp["nested"])
	}
	if v, _ := tracestest.Attr(got, "empty"); v != nil {
		t.Errorf("empty = %#v, want nil", v)
	}
	if esRec, ok := rec.Find("status-empty"); !ok || esRec.Err == nil || esRec.Err.Error() != "" {
		t.Errorf("status-empty = (%+v, %v), want empty error", esRec, ok)
	}
	if dsRec, ok := rec.Find("status-desc"); !ok || dsRec.Err == nil || dsRec.Err.Error() != "boom" {
		t.Errorf("status-desc = (%+v, %v), want boom error", dsRec, ok)
	}

	t.Run("nil tracer panics", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic for nil Tracer")
			}
		}()
		otelbridge.NewProvider(nil)
	})

	// Verify remaining span kind mappings.
	for _, tc := range []struct {
		otelKind oteltrace.SpanKind
		want     traces.SpanKind
	}{
		{oteltrace.SpanKindInternal, traces.SpanKindInternal},
		{oteltrace.SpanKindServer, traces.SpanKindServer},
		{oteltrace.SpanKindConsumer, traces.SpanKindConsumer},
		{oteltrace.SpanKindUnspecified, traces.SpanKindUnspecified},
	} {
		_, ksp := provider.Tracer("kinds").Start(t.Context(), tc.otelKind.String(),
			oteltrace.WithSpanKind(tc.otelKind),
		)
		ksp.SetAttributes()
		ksp.End()
		krec, ok := rec.Find(tc.otelKind.String())
		if !ok || krec.Kind != tc.want {
			t.Fatalf("kind(%v) = %v, want %v", tc.otelKind, krec.Kind, tc.want)
		}
	}
}

func TestProvider_UnsampledOTelParentAndDiscardFastPath(t *testing.T) {
	t.Run("unsampled OTel-only remote parent propagates to native child spans", func(t *testing.T) {
		rec := &tracestest.Recorder{}
		tr := traces.New(rec).WithSampler(traces.ParentBased(traces.AlwaysSample()))
		provider := otelbridge.NewProvider(tr)

		sc := oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
			TraceID: oteltrace.TraceID{9, 8, 7, 6, 5, 4, 3, 2, 1},
			SpanID:  oteltrace.SpanID{1, 2, 3, 4, 5, 6, 7, 8},
			Remote:  true,
		})
		ctx := oteltrace.ContextWithSpanContext(t.Context(), sc)

		ctx, sp := provider.Tracer("lib").Start(ctx, "unsampled-op")
		if sp.IsRecording() {
			t.Fatal("expected non-recording span under unsampled remote parent")
		}
		if gotSC := sp.SpanContext(); gotSC.TraceID() != sc.TraceID() || gotSC.SpanID() != sc.SpanID() || gotSC.IsSampled() {
			t.Fatalf("SpanContext = %+v, want %+v", gotSC, sc)
		}
		// Nested OTel span reuses the same nonRecordingSpan without allocating.
		ctx2, sp2 := provider.Tracer("lib").Start(ctx, "nested-unsampled")
		if sp2 != sp || ctx2 != ctx {
			t.Fatal("nested unsampled OTel span did not reuse nonRecordingSpan")
		}
		// Native child span inside ctx must inherit the unsampled remote parent
		// and also remain unsampled rather than starting a fresh sampled root.
		gotRef := traces.FromContext(ctx)
		if !gotRef.IsValid() || gotRef.Sampled || gotRef.TraceID != traces.TraceID(sc.TraceID()) || gotRef.SpanID != traces.SpanID(sc.SpanID()) {
			t.Fatalf("traces.FromContext(ctx) = %+v, want unsampled remote parent", gotRef)
		}
		nativeChild := tr.Start(ctx, gotRef, traces.SpanKindInternal, "native-child")
		nativeChild.End(ctx)
		sp2.End()
		sp.End()
		if len(rec.Records()) != 0 {
			t.Fatalf("recorded %d spans under unsampled OTel parent, want 0", len(rec.Records()))
		}
	})

	t.Run("DiscardHandler fast path preserves parent, handles WithNewRoot, and reuses noopSpan", func(t *testing.T) {
		provider := otelbridge.NewProvider(traces.New(traces.DiscardHandler()))
		ot := provider.Tracer("discard")

		ctx, sp1 := ot.Start(t.Context(), "op1")
		if sp1.IsRecording() || sp1.SpanContext().IsValid() || sp1.TracerProvider() != provider {
			t.Fatalf("unexpected noop span: recording=%v valid=%v", sp1.IsRecording(), sp1.SpanContext().IsValid())
		}
		ctx2, sp2 := ot.Start(ctx, "op2")
		if sp2 != sp1 || ctx2 != ctx {
			t.Fatal("expected cached noopSpan reuse on DiscardHandler")
		}
		sp2.AddEvent("e")
		sp2.AddLink(oteltrace.Link{})
		sp2.RecordError(errors.New("ignored"))
		sp2.SetStatus(codes.Error, "ignored")
		sp2.SetName("ignored")
		sp2.SetAttributes(attribute.String("k", "v"))
		sp2.End()
		sp1.End()

		// With an existing native parent, DiscardHandler preserves it unless WithNewRoot is set.
		parent := traces.SpanRef{TraceID: traces.TraceID{15: 7}, SpanID: traces.SpanID{7: 8}, Sampled: true}
		pctx := traces.NewContext(t.Context(), parent)
		childCtx, childSp := ot.Start(pctx, "child")
		if childSp.IsRecording() || childSp.SpanContext().TraceID() != oteltrace.TraceID(parent.TraceID) {
			t.Fatalf("childSp did not preserve parent: %+v", childSp.SpanContext())
		}
		rootCtx, rootSp := ot.Start(childCtx, "new-root", oteltrace.WithNewRoot())
		if rootSp != sp1 || traces.FromContext(rootCtx).IsValid() || rootSp.SpanContext().IsValid() {
			t.Fatalf("WithNewRoot under DiscardHandler did not clear parent: ref=%+v sc=%+v", traces.FromContext(rootCtx), rootSp.SpanContext())
		}
		rootSp.End()
		childSp.End()
	})

	t.Run("invalid empty-key attributes are dropped and End passes span context", func(t *testing.T) {
		var endOTelSpan oteltrace.Span
		var gotRec traces.Record
		tr := traces.New(traces.HandlerFunc(func(ctx context.Context, r traces.Record) error {
			endOTelSpan = oteltrace.SpanFromContext(ctx)
			gotRec = r
			return nil
		}))
		provider := otelbridge.NewProvider(tr)
		_, sp := provider.Tracer("lib").Start(t.Context(), "op",
			oteltrace.WithAttributes(attribute.KeyValue{}, attribute.String("", "dropped"), attribute.String("ok", "1")),
		)
		sp.SetAttributes(attribute.KeyValue{}, attribute.String("", "also-dropped"))
		sp.End()

		if endOTelSpan != sp {
			t.Fatalf("Handler ctx SpanFromContext = %v, want %v", endOTelSpan, sp)
		}
		if len(gotRec.Attrs) != 1 || gotRec.Attrs[0].Key != "ok" {
			t.Fatalf("Attrs = %+v, want single 'ok' attr", gotRec.Attrs)
		}
	})
}
