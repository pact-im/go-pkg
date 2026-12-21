package otlptraces_test

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/batchtraces"
	"go.pact.im/x/traces/otlptraces"
)

// ExampleExporter demonstrates composing a retry wrapper around Exporter and
// feeding it into batchtraces.Batcher. In applications using go.pact.im/x/flaky,
// replace the loop below with flaky.Retry and mark non-retryable *HTTPError
// values with flaky.Permanent.
func ExampleExporter() {
	exp := &otlptraces.Exporter{
		Client:   &http.Client{Timeout: 10 * time.Second},
		Endpoint: otlptraces.DefaultEndpoint,
		Resource: []traces.Attr{
			traces.String("service.name", "users"),
		},
	}

	withRetry := batchtraces.ExporterFunc(func(ctx context.Context, batch []traces.Record) (int, error) {
		var err error
		for attempt := range 3 {
			err = exp.Export(ctx, batch)
			if err == nil {
				return len(batch), nil
			}
			if herr, ok := errors.AsType[*otlptraces.HTTPError](err); ok && !herr.Retryable() {
				return 0, err
			}
			if attempt == 2 {
				break
			}
		}
		return 0, err
	})

	batcher := batchtraces.NewBatcher(withRetry, batchtraces.Options{})
	tr := traces.New(batcher).WithSampler(traces.ParentBased(traces.Ratio(0.1)))
	_ = tr
}
