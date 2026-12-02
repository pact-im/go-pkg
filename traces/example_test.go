package traces_test

import (
	"context"
	"fmt"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/tracestest"
)

func Example() {
	rec := &tracestest.Recorder{}
	tr := traces.New(rec).WithScope("example.com/users")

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
