package httpsnoop_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"go.pact.im/x/httpsnoop"
)

type statusRecorder struct {
	w      http.ResponseWriter
	status int
	bytes  int64
}

func (r *statusRecorder) Header() http.Header { return r.w.Header() }

func (r *statusRecorder) WriteHeader(code int) {
	r.w.WriteHeader(code)
	if r.status == 0 && (code < 100 || code >= 200 || code == http.StatusSwitchingProtocols) {
		r.status = code
	}
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.w.Write(p)
	r.bytes += int64(n)
	return n, err
}

func (r *statusRecorder) WriteString(s string) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.w.(io.StringWriter).WriteString(s)
	r.bytes += int64(n)
	return n, err
}

func ExampleWrap() {
	rec := httptest.NewRecorder()
	ov := &statusRecorder{w: rec}
	sw := httpsnoop.Wrap(rec, ov)

	sw.WriteHeader(http.StatusCreated)
	_, _ = io.WriteString(sw, "created")

	// Optional interfaces from rec (such as http.Flusher) are preserved on sw.
	_, isFlusher := sw.(http.Flusher)
	fmt.Printf("status=%d bytes=%d flusher=%v\n", ov.status, ov.bytes, isFlusher)
	// Output: status=201 bytes=7 flusher=true
}

func ExampleWrapValue() {
	rec := httptest.NewRecorder()
	sw, ov := httpsnoop.WrapValue(rec, statusRecorder{w: rec})

	_, _ = sw.Write([]byte("hello"))

	fmt.Printf("status=%d bytes=%d\n", ov.status, ov.bytes)
	// Output: status=200 bytes=5
}

func ExampleUnwrap() {
	rec := httptest.NewRecorder()
	sw1 := httpsnoop.Wrap(rec, &statusRecorder{w: rec})
	sw2 := httpsnoop.Wrap(sw1, &statusRecorder{w: sw1})

	_, isRecorder := httpsnoop.Unwrap(sw2).(*httptest.ResponseRecorder)
	fmt.Println(isRecorder)
	// Output: true
}
