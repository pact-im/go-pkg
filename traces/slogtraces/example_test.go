package slogtraces_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/slogtraces"
)

func ExampleNewHandler() {
	var buf bytes.Buffer
	base := slog.NewTextHandler(&buf, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})
	logger := slog.New(slogtraces.NewHandler(base, "trace")).WithGroup("app")

	ref := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 2},
		Sampled: true,
	}
	ctx := traces.NewContext(context.Background(), ref)
	logger.InfoContext(ctx, "served", slog.Int("status", 200))

	fmt.Println(strings.TrimSpace(buf.String()))
	// Output: level=INFO msg=served trace.trace_id=00000000000000000000000000000001 trace.span_id=0000000000000002 trace.trace_flags=01 app.status=200
}

func ExampleAttr() {
	ref := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 2},
		Sampled: true,
	}
	a := slogtraces.Attr("trace", ref)
	fmt.Println(a.Key, len(a.Value.Group()))
	// Output: trace 3
}
