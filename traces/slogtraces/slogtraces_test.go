package slogtraces_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"go.pact.im/x/logs"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/slogtraces"
)

func TestHooks(t *testing.T) {
	sampled := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 2},
		Sampled: true,
	}
	unsampled := traces.SpanRef{
		TraceID: traces.TraceID{15: 1},
		SpanID:  traces.SpanID{7: 2},
		Sampled: false,
	}

	tests := []struct {
		name     string
		key      string
		ref      traces.SpanRef
		wantHas  []string
		wantMiss []string
	}{
		{
			name: "grouped sampled",
			key:  "trace",
			ref:  sampled,
			wantHas: []string{
				"trace.trace_id=" + sampled.TraceID.String(),
				"trace.span_id=" + sampled.SpanID.String(),
				"trace.trace_flags=01",
			},
		},
		{
			name: "top-level unsampled",
			key:  "",
			ref:  unsampled,
			wantHas: []string{
				"trace_id=" + unsampled.TraceID.String(),
				"span_id=" + unsampled.SpanID.String(),
				"trace_flags=00",
			},
		},
		{
			name:     "invalid ref omitted",
			key:      "trace",
			ref:      traces.SpanRef{},
			wantMiss: []string{"trace_id", "span_id"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := logs.Wrap(slog.NewTextHandler(&buf, nil), slogtraces.Hooks(tt.key))
			logger := slog.New(h)

			ctx := t.Context()
			if tt.ref.IsValid() {
				ctx = traces.NewContext(ctx, tt.ref)
			}
			logger.InfoContext(ctx, "msg")

			out := buf.String()
			for _, sub := range tt.wantHas {
				if !strings.Contains(out, sub) {
					t.Errorf("output %q missing %q", out, sub)
				}
			}
			for _, sub := range tt.wantMiss {
				if strings.Contains(out, sub) {
					t.Errorf("output %q unexpectedly contains %q", out, sub)
				}
			}
		})
	}
}
