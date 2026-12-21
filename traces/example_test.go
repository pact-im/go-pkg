package traces_test

import (
	"context"
	"fmt"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/tracestest"
)

func Example() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec).WithScope(traces.Scope{Name: "example.com/users"})

	loadProfile := func(ctx context.Context, parent traces.SpanRef, userID string) (err error) {
		sp := tr.Start(ctx, parent, traces.SpanKindInternal, "loadProfile",
			traces.String("user.id", userID),
		)
		defer traces.EndError(ctx, sp, &err)
		return nil
	}

	ctx := context.Background()
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindServer, "GET /users/{id}")
	_ = loadProfile(ctx, root.Ref(), "42")
	root.End(ctx)

	fmt.Println(len(rec.Records()))
	// Output: 2
}

func ExampleNewContext() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	ctx := context.Background()
	root := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindServer, "handle",
		traces.Int64("attempt", 1),
		traces.Array("ids", func(elem traces.ValueEncoder) {
			elem.Int64(10)
			elem.Int64(20)
		}),
	)
	ctx = traces.NewContext(ctx, root.Ref())

	child := tr.Start(ctx, traces.FromContext(ctx), traces.SpanKindInternal, "child")
	child.End(ctx)
	root.End(ctx)

	gotRoot, _ := rec.Find("handle")
	gotChild, _ := rec.Find("child")
	ids, _ := tracestest.Attr(gotRoot, "ids")
	fmt.Println(tracestest.IsChild(gotRoot, gotChild), ids)
	// Output: true [10 20]
}

func ExampleParseTraceState() {
	ts, _ := traces.ParseTraceState("rojo=00f067aa0ba902b7")
	ts, _ = ts.With("congo", "t61rcWkgMzE")
	v, _ := ts.Get("congo")
	fmt.Println(v, ts.String())
	// Output: t61rcWkgMzE congo=t61rcWkgMzE,rojo=00f067aa0ba902b7
}

func ExampleTracer_StartFunc() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec).WithSampler(traces.NeverSample())

	called := false
	ctx := context.Background()
	sp := tr.StartFunc(ctx, traces.SpanRef{}, traces.SpanKindInternal, func(s *traces.SpanInit) {
		called = true
		s.SetName("expensive")
	})
	sp.End(ctx)

	fmt.Println(called, sp.IsRecording())
	// Output: false false
}
