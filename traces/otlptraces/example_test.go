package otlptraces_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/batchtraces"
	"go.pact.im/x/traces/otlptraces"
)

type exampleClient http.HandlerFunc

func (f exampleClient) Do(r *http.Request) (*http.Response, error) {
	rw := httptest.NewRecorder()
	f(rw, r)
	return rw.Result(), nil
}

// ExampleExporter demonstrates composing a retry wrapper around Exporter and
// feeding it into batchtraces.Batcher. In production, replace exampleClient
// with &http.Client{Timeout: 10 * time.Second} and the retry loop with
// go.pact.im/x/flaky.Retry.
func ExampleExporter() {
	var requests int
	exp := &otlptraces.Exporter{
		Client: exampleClient(func(w http.ResponseWriter, _ *http.Request) {
			requests++
			w.WriteHeader(http.StatusOK)
		}),
		Endpoint:  otlptraces.DefaultEndpoint,
		SchemaURL: otlptraces.SchemaURL,
		Resource: append(otlptraces.DefaultResource(),
			traces.String("service.name", "users"),
		),
	}

	withRetry := batchtraces.ExporterFunc(func(ctx context.Context, batch []traces.Record) (int, error) {
		var exported int
		var err error
		for attempt := range 3 {
			exported, err = exp.Export(ctx, batch)
			if err == nil {
				return exported, nil
			}
			if _, ok := errors.AsType[*otlptraces.PartialSuccessError](err); ok {
				return exported, err
			}
			if herr, ok := errors.AsType[*otlptraces.HTTPError](err); ok && !herr.Retryable() {
				return exported, err
			}
			if attempt == 2 {
				break
			}
		}
		return exported, err
	})

	batcher := batchtraces.NewBatcher(withRetry, batchtraces.Options{})
	tr := traces.New(batcher)
	_ = batcher.Run(context.Background(), func(ctx context.Context) error {
		sp := tr.Start(ctx, traces.SpanRef{}, traces.SpanKindServer, "GET /users")
		sp.End(ctx)
		return nil
	})

	fmt.Println(requests, batcher.Stats().Exported)
	// Output: 1 1
}
