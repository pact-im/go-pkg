package httptraces

import (
	"io"
	"net/http"
	"sync/atomic"
)

// wrapCountingBody wraps rc to count bytes read while preserving [io.WriterTo]
// if implemented by rc. When counter is non-nil, reads add into counter (for
// example when net/http invokes req.GetBody to replay a request body);
// otherwise a counter embedded inside the wrapper is used. Nil and
// [http.NoBody] are returned unchanged with a nil counter because net/http
// checks body == http.NoBody by identity.
//
// We intentionally use a local wrapper backed by [atomic.Int64] rather than
// extraio.CountReader: extraio.CountReader wraps io.Reader (not io.ReadCloser)
// and uses a non-atomic counter, whereas net/http.Transport reads req.Body on
// its writeLoop goroutine which can run concurrently with RoundTrip observing
// the count on error or cancellation.
func wrapCountingBody(rc io.ReadCloser, counter *atomic.Int64) (io.ReadCloser, *atomic.Int64) {
	if rc == nil || rc == http.NoBody {
		return rc, nil
	}
	if wt, ok := rc.(io.WriterTo); ok {
		c := &countingReadCloserWriterTo{
			countingReadCloser: countingReadCloser{ReadCloser: rc, bytes: counter},
			wt:                 wt,
		}
		if c.bytes == nil {
			c.bytes = &c.owned
		}
		return c, c.bytes
	}
	c := &countingReadCloser{ReadCloser: rc, bytes: counter}
	if c.bytes == nil {
		c.bytes = &c.owned
	}
	return c, c.bytes
}

type countingReadCloser struct {
	io.ReadCloser
	bytes *atomic.Int64
	owned atomic.Int64
}

func (c *countingReadCloser) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	if n > 0 {
		c.bytes.Add(int64(n))
	}
	return n, err
}

type countingReadCloserWriterTo struct {
	countingReadCloser
	wt io.WriterTo
}

func (c *countingReadCloserWriterTo) WriteTo(w io.Writer) (int64, error) {
	n, err := c.wt.WriteTo(w)
	if n > 0 {
		c.bytes.Add(n)
	}
	return n, err
}

// shallowCopyRequest returns a shallow struct copy of req without copying
// req.Header so callers can replace r.Header safely without mutating the
// caller’s Request struct.
func shallowCopyRequest(req *http.Request) *http.Request {
	r := new(http.Request)
	*r = *req
	return r
}
