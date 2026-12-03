package otlptraces

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"google.golang.org/protobuf/proto"

	"go.pact.im/x/httpclient"

	"go.pact.im/x/traces"
)

// DefaultEndpoint is the default OTLP/HTTP traces endpoint URL.
const DefaultEndpoint = "http://localhost:4318/v1/traces"

const (
	headerContentType     = "Content-Type"
	headerContentEncoding = "Content-Encoding"
	contentTypeProtobuf   = "application/x-protobuf"
	contentEncodingGzip   = "gzip"
	maxErrorBodySize      = 4 << 10
)

// Exporter sends span batches to an OTLP/HTTP traces endpoint using protobuf
// encoding. It is stateless and safe for concurrent use.
//
// Each [Exporter.Export] call performs a single HTTP POST request; compose
// retries and batching around Exporter as needed.
type Exporter struct {
	// Client specifies the HTTP client to use.
	// Defaults to [httpclient.DefaultClient].
	Client httpclient.Client

	// Endpoint is the full OTLP/HTTP traces URL.
	// Defaults to [DefaultEndpoint].
	Endpoint string

	// Header specifies additional HTTP headers added to every request
	// (such as Authorization or api-key).
	Header http.Header

	// Resource specifies resource attributes describing the process
	// producing the spans (such as service.name and service.version).
	Resource []traces.Attr

	// SchemaURL optionally specifies the OpenTelemetry semantic conventions
	// schema URL attached to exported ResourceSpans and ScopeSpans.
	SchemaURL string

	// DisableGzip disables gzip compression of the OTLP protobuf request body.
	// By default, request bodies are gzip-compressed with Content-Encoding: gzip.
	DisableGzip bool
}

// Export encodes batch as OTLP protobuf and POSTs it once to
// [Exporter.Endpoint]. An empty batch is a no-op and returns nil.
func (e *Exporter) Export(ctx context.Context, batch []traces.Record) (retErr error) {
	if len(batch) == 0 {
		return nil
	}

	// TracesData is wire-identical to ExportTraceServiceRequest (both have
	// "repeated ResourceSpans resource_spans = 1"). Using it avoids
	// importing collector/trace/v1, which pulls in gRPC and grpc-gateway.
	body, err := proto.Marshal(e.encode(batch))
	if err != nil {
		return fmt.Errorf("otlptraces: marshal: %w", err)
	}
	if !e.DisableGzip {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		if _, err := gz.Write(body); err != nil {
			return fmt.Errorf("otlptraces: gzip: %w", err)
		}
		if err := gz.Close(); err != nil {
			return fmt.Errorf("otlptraces: gzip close: %w", err)
		}
		body = buf.Bytes()
	}

	endpoint := e.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		endpoint,
		bytes.NewReader(body),
	)
	if err != nil {
		return fmt.Errorf("otlptraces: %w", err)
	}
	for k, vs := range e.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set(headerContentType, contentTypeProtobuf)
	if !e.DisableGzip {
		req.Header.Set(headerContentEncoding, contentEncodingGzip)
	}

	client := e.Client
	if client == nil {
		client = httpclient.DefaultClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("otlptraces: %w", err)
	}
	defer func() {
		retErr = errors.Join(retErr, resp.Body.Close())
	}()

	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
	if resp.StatusCode/100 == 2 {
		if readErr != nil {
			return fmt.Errorf("otlptraces: read response: %w", readErr)
		}
		return nil
	}

	return &HTTPError{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		Body:       string(respBody),
	}
}
