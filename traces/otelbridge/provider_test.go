package otelbridge_test

import (
	"errors"
	"testing"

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

	// Start a native traces root span.
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindServer, "root")
	ctx = traces.NewContext(ctx, root.Ref())

	// Third-party library using OTel API starts a child span.
	otelTracer := provider.Tracer("thirdparty/redis")
	ctx, otelSpan := otelTracer.Start(ctx, "redis.get",
		oteltrace.WithSpanKind(oteltrace.SpanKindClient),
		oteltrace.WithAttributes(
			attribute.String("db.system.name", "redis"),
			attribute.Int64("db.count", 2),
			attribute.StringSlice("tags", []string{"a", "b"}),
		),
	)
	otelSpan.SetName("GET")
	otelSpan.SetAttributes(attribute.Bool("cache.hit", false))
	otelSpan.RecordError(errors.New("miss"))
	otelSpan.SetStatus(codes.Error, "miss")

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
	if otelRec.Scope.Name != "thirdparty/redis" || otelRec.Kind != traces.SpanKindClient {
		t.Fatalf("unexpected otel span: %+v", otelRec)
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
