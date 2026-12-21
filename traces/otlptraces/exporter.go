package otlptraces

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"mime"
	"net/http"
	"net/textproto"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/klauspost/compress/flate"

	"go.pact.im/x/httpclient"

	"go.pact.im/x/traces"
	"go.pact.im/x/traces/internal/semconv"
)

// DefaultEndpoint is the default OTLP/HTTP traces endpoint URL.
const DefaultEndpoint = "http://localhost:4318/v1/traces"

// SchemaURL is the OpenTelemetry semantic conventions schema URL matched by
// [DefaultResource] and the instrumentation packages in go.pact.im/x/traces.
const SchemaURL = semconv.SchemaURL

const (
	headerContentType     = "Content-Type"
	headerContentEncoding = "Content-Encoding"
	contentTypeProtobuf   = "application/x-protobuf"
	contentEncodingGzip   = "gzip"
	maxResponseBodySize   = 64 << 10
	maxErrorBodySize      = 4 << 10

	// 10-byte RFC 1952 gzip header: ID1=0x1f, ID2=0x8b, CM=8 (deflate),
	// FLG=0, MTIME=0, XFL=0, OS=0xff (unknown).
	gzipHeader = "\x1f\x8b\x08\x00\x00\x00\x00\x00\x00\xff"
)

// Immutable request header value slices (used with full-slice expressions so
// len==cap==1 prevents aliasing if a downstream RoundTripper appends).
var reqHeaderVals = [2]string{contentTypeProtobuf, contentEncodingGzip}

func gzipBody(body []byte) []byte {
	var buf bytes.Buffer
	buf.Grow(len(body)/2 + 64)
	buf.WriteString(gzipHeader)
	// StatelessDeflate only returns errors from out.Write; bytes.Buffer never fails.
	_ = flate.StatelessDeflate(&buf, body, true, nil)

	var trailer [8]byte
	binary.LittleEndian.PutUint32(trailer[0:4], crc32.ChecksumIEEE(body))
	binary.LittleEndian.PutUint32(trailer[4:8], uint32(len(body)))
	buf.Write(trailer[:])
	return buf.Bytes()
}

// Exporter sends span batches to an OTLP/HTTP traces endpoint using protobuf
// encoding. The zero Exporter is ready to use and safe for concurrent use
// provided its fields are not mutated concurrently with [Exporter.Export].
//
// Each [Exporter.Export] call performs a single HTTP POST request; compose
// batching and retries around Exporter as needed.
type Exporter struct {
	// Client specifies the HTTP client to use. If nil, [httpclient.DefaultClient]
	// is used (which has no timeout; supply an *[http.Client] with a Timeout
	// or use ctx deadlines in production).
	Client httpclient.Client

	// Endpoint is the full OTLP/HTTP traces URL.
	// If empty, [DefaultEndpoint] is used.
	Endpoint string

	// Header specifies additional HTTP headers added to every request.
	// Content-Type and Content-Encoding are controlled by Exporter.
	Header http.Header

	// Resource specifies process resource attributes (typically starting from
	// [DefaultResource] with service.name appended). Duplicate keys keep the
	// last value.
	Resource []traces.Attr

	// SchemaURL optionally specifies the OpenTelemetry semantic conventions
	// schema URL attached to exported ResourceSpans.
	SchemaURL string

	// DisableGzip disables gzip compression of request bodies.
	DisableGzip bool
}

// Export encodes batch as OTLP protobuf and POSTs it once to
// [Exporter.Endpoint], returning the accepted span count. Export does not
// modify batch or keep references to it after returning; an empty batch
// returns (0, nil).
//
// On HTTP 2xx with a non-empty partial_success payload, Export returns the
// accepted count and a [*PartialSuccessError]. On non-2xx responses, it
// returns (0, [*HTTPError]). Response close errors may be joined via
// [errors.Join]; inspect error types with [errors.As] or [errors.AsType].
func (e *Exporter) Export(ctx context.Context, batch []traces.Record) (exported int, err error) {
	if len(batch) == 0 {
		return 0, nil
	}

	body := e.encode(batch)
	if !e.DisableGzip {
		body = gzipBody(body)
	}

	endpoint := e.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}

	req, reqErr := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		endpoint,
		bytes.NewReader(body),
	)
	if reqErr != nil {
		return 0, fmt.Errorf("otlptraces: %w", reqErr)
	}
	for k, vs := range e.Header {
		ck := textproto.CanonicalMIMEHeaderKey(k)
		req.Header[ck] = append(req.Header[ck], vs...)
	}
	req.Header[headerContentType] = reqHeaderVals[0:1:1]
	if e.DisableGzip {
		delete(req.Header, headerContentEncoding)
	} else {
		req.Header[headerContentEncoding] = reqHeaderVals[1:2:2]
	}

	client := e.Client
	if client == nil {
		client = httpclient.DefaultClient()
	}
	resp, doErr := client.Do(req)
	if doErr != nil {
		return 0, fmt.Errorf("otlptraces: %w", doErr)
	}
	defer func() {
		if closeErr := resp.Body.Close(); closeErr != nil {
			closeErr = fmt.Errorf("otlptraces: close response: %w", closeErr)
			if err == nil {
				err = closeErr
			} else {
				err = errors.Join(err, closeErr)
			}
		}
	}()

	if resp.StatusCode/100 == 2 {
		if resp.Body == http.NoBody {
			return len(batch), nil
		}
		if !isProtobufContentType(resp.Header) {
			if _, readErr := io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBodySize)); readErr != nil {
				return 0, fmt.Errorf("otlptraces: read response: %w", readErr)
			}
			return len(batch), nil
		}
		respBody, readErr := readResponseBody(resp, maxResponseBodySize)
		if readErr != nil {
			return 0, fmt.Errorf("otlptraces: read response: %w", readErr)
		}
		if len(respBody) > 0 {
			if decoded, ok := decodeExportTraceServiceResponse(respBody); ok {
				ps := decoded.PartialSuccess
				if ps.RejectedSpans > 0 || ps.ErrorMessage != "" {
					n := int64(len(batch))
					rej := min(max(ps.RejectedSpans, 0), n)
					return int(n - rej), &PartialSuccessError{
						RejectedSpans: ps.RejectedSpans,
						Message:       ps.ErrorMessage,
					}
				}
			}
		}
		return len(batch), nil
	}

	limit := int64(maxErrorBodySize)
	if isProtobufContentType(resp.Header) {
		limit = maxResponseBodySize
	}
	respBody, readErr := readResponseBody(resp, limit)
	if limit < maxResponseBodySize {
		// Drain up to maxResponseBodySize so HTTP/1.1 keep-alive connections
		// remain reusable after >4 KiB proxy/gateway error pages before retry.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBodySize-limit))
	}

	httpErr := &HTTPError{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		Body:       string(respBody[:min(len(respBody), maxErrorBodySize)]),
	}
	if readErr == nil && len(respBody) > 0 && limit == maxResponseBodySize {
		var st status.Status
		if proto.Unmarshal(respBody, &st) == nil &&
			(st.GetCode() != 0 || st.GetMessage() != "" || len(st.GetDetails()) > 0) {
			httpErr.Status = &st
		}
	}
	return 0, httpErr
}

// readResponseBody reads up to limit bytes from resp.Body, decompressing gzip
// when Content-Encoding: gzip was not already handled by http.Transport (for
// example with custom Accept-Encoding headers, DisableCompression, or custom
// httpclient.Client implementations). Both compressed and decompressed reads
// are bounded to guard against gzip bombs.
func readResponseBody(resp *http.Response, limit int64) ([]byte, error) {
	r := io.Reader(resp.Body)
	if strings.EqualFold(resp.Header.Get(headerContentEncoding), contentEncodingGzip) {
		gz, err := gzip.NewReader(io.LimitReader(resp.Body, maxResponseBodySize))
		if err != nil {
			return nil, err
		}
		defer func() { _ = gz.Close() }()
		r = gz
	}
	return io.ReadAll(io.LimitReader(r, limit))
}

func isProtobufContentType(h http.Header) bool {
	ct := h.Get(headerContentType)
	if ct == "" {
		return false
	}
	if ct == contentTypeProtobuf {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	return err == nil && mediaType == contentTypeProtobuf
}
