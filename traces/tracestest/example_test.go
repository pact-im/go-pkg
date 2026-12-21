package tracestest_test

import (
	"context"
	"fmt"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/tracestest"
)

func ExampleRecorder() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec)

	ctx := context.Background()
	sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindInternal, "fetch",
		traces.String("item.id", "42"),
	)
	sp.End(ctx)

	got, ok := rec.Find("fetch")
	val, _ := tracestest.Attr(got, "item.id")
	fmt.Println(ok, val)
	// Output: true 42
}
