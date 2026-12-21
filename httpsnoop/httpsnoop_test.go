package httpsnoop

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/netchan"
)

type httpDeadliner interface {
	httpReadDeadliner
	httpWriteDeadliner
}

type fullRW struct {
	header           http.Header
	code             int
	buf              bytes.Buffer
	flushed          int
	flushErrCalls    int
	closeNotifyCalls int
	hijackCalls      int
	readFromCalls    int
	readDeadline     time.Time
	writeDeadline    time.Time
	fullDuplexCalls  int
	pushTarget       string
	writeStringCalls int
}

func newFullRW() *fullRW {
	return &fullRW{header: make(http.Header)}
}

func (f *fullRW) Header() http.Header         { return f.header }
func (f *fullRW) WriteHeader(code int)        { f.code = code }
func (f *fullRW) Write(p []byte) (int, error) { return f.buf.Write(p) }
func (f *fullRW) Flush()                      { f.flushed++ }
func (f *fullRW) FlushError() error           { f.flushErrCalls++; return nil }
func (f *fullRW) CloseNotify() <-chan bool    { f.closeNotifyCalls++; return nil }
func (f *fullRW) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	f.hijackCalls++
	return nil, nil, nil
}

func (f *fullRW) ReadFrom(src io.Reader) (int64, error) {
	f.readFromCalls++
	return io.Copy(&f.buf, src)
}
func (f *fullRW) SetReadDeadline(d time.Time) error  { f.readDeadline = d; return nil }
func (f *fullRW) SetWriteDeadline(d time.Time) error { f.writeDeadline = d; return nil }
func (f *fullRW) EnableFullDuplex() error            { f.fullDuplexCalls++; return nil }
func (f *fullRW) Push(target string, _ *http.PushOptions) error {
	f.pushTarget = target
	return nil
}

func (f *fullRW) WriteString(s string) (int, error) {
	f.writeStringCalls++
	return f.buf.WriteString(s)
}

type minimalOverlay struct {
	w      http.ResponseWriter
	status int
	bytes  int64
}

func (m *minimalOverlay) Header() http.Header  { return m.w.Header() }
func (m *minimalOverlay) WriteHeader(code int) { m.status = code; m.w.WriteHeader(code) }
func (m *minimalOverlay) Write(p []byte) (int, error) {
	n, err := m.w.Write(p)
	m.bytes += int64(n)
	return n, err
}

type flushOnlyOverlay struct {
	minimalOverlay
	flushed int
}

func (f *flushOnlyOverlay) Flush() {
	f.flushed++
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
}

type fullOverlay struct {
	minimalOverlay
	writeStrings int
	readFroms    int
	flushes      int
	flushErrs    int
	closeNotifs  int
	hijacks      int
	readDL       int
	writeDL      int
	fullDuplex   int
	pushes       int
}

func (o *fullOverlay) WriteString(s string) (int, error) {
	o.writeStrings++
	n, err := o.w.(io.StringWriter).WriteString(s)
	o.bytes += int64(n)
	return n, err
}

func (o *fullOverlay) ReadFrom(r io.Reader) (int64, error) {
	o.readFroms++
	n, err := o.w.(io.ReaderFrom).ReadFrom(r)
	o.bytes += n
	return n, err
}
func (o *fullOverlay) Flush()            { o.flushes++; o.w.(http.Flusher).Flush() }
func (o *fullOverlay) FlushError() error { o.flushErrs++; return o.w.(httpFlushError).FlushError() }
func (o *fullOverlay) CloseNotify() <-chan bool {
	o.closeNotifs++
	return o.w.(http.CloseNotifier).CloseNotify() //nolint:staticcheck // Test preservation of deprecated http.CloseNotifier.
}

func (o *fullOverlay) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	o.hijacks++
	return o.w.(http.Hijacker).Hijack()
}

func (o *fullOverlay) SetReadDeadline(d time.Time) error {
	o.readDL++
	return o.w.(httpDeadliner).SetReadDeadline(d)
}

func (o *fullOverlay) SetWriteDeadline(d time.Time) error {
	o.writeDL++
	return o.w.(httpDeadliner).SetWriteDeadline(d)
}

func (o *fullOverlay) EnableFullDuplex() error {
	o.fullDuplex++
	return o.w.(httpFullDuplexEnabler).EnableFullDuplex()
}

func (o *fullOverlay) Push(t string, opts *http.PushOptions) error {
	o.pushes++
	return o.w.(http.Pusher).Push(t, opts)
}

func TestAll512Combinations(t *testing.T) {
	base := newFullRW()
	ov := &minimalOverlay{w: base}
	dl := time.Unix(1, 0)
	for combo := range uint16(512) {
		core := &rwCore{
			next:    base,
			base:    base,
			overlay: ov,
			combo:   combo,
		}
		sw := dispatchWrap(core, combo)

		if u, ok := sw.(Unwrapper); !ok || u.Unwrap() != base {
			t.Fatalf("combo %d: Unwrap() mismatch", combo)
		}

		check := func(name string, bit uint16, got bool) {
			want := combo&bit != 0
			if got != want {
				t.Fatalf("combo %d (%09b): %s = %v, want %v", combo, combo, name, got, want)
			}
		}
		fl, hasFlusher := sw.(http.Flusher)
		fle, hasFlushErr := sw.(httpFlushError)
		cn, hasClose := sw.(http.CloseNotifier) //nolint:staticcheck // Test preservation of deprecated http.CloseNotifier.
		hj, hasHijack := sw.(http.Hijacker)
		rf, hasRF := sw.(io.ReaderFrom)
		dler, hasDL := sw.(httpDeadliner)
		fd, hasFD := sw.(httpFullDuplexEnabler)
		pu, hasPush := sw.(http.Pusher)
		ws, hasWS := sw.(io.StringWriter)

		check("Flusher", bitFlusher, hasFlusher)
		check("FlushError", bitFlushError, hasFlushErr)
		check("CloseNotifier", bitCloseNotifier, hasClose)
		check("Hijacker", bitHijacker, hasHijack)
		check("ReaderFrom", bitReaderFrom, hasRF)
		check("Deadliner", bitDeadliner, hasDL)
		check("FullDuplex", bitFullDuplexEnabler, hasFD)
		check("Pusher", bitPusher, hasPush)
		check("StringWriter", bitStringWriter, hasWS)

		// Exercise every exposed generated forwarding stub so all 511 wrapper
		// types are verified to delegate cleanly without panic or recursion.
		if hasFlusher {
			fl.Flush()
		}
		if hasFlushErr {
			_ = fle.FlushError()
		}
		if hasClose {
			_ = cn.CloseNotify()
		}
		if hasHijack {
			_, _, _ = hj.Hijack()
		}
		if hasRF {
			_, _ = rf.ReadFrom(strings.NewReader(""))
		}
		if hasDL {
			_ = dler.SetReadDeadline(dl)
			_ = dler.SetWriteDeadline(dl)
		}
		if hasFD {
			_ = fd.EnableFullDuplex()
		}
		if hasPush {
			_ = pu.Push("/p", nil)
		}
		if hasWS {
			_, _ = ws.WriteString("")
		}
	}
	if base.flushed != 256 || base.flushErrCalls != 256 || base.closeNotifyCalls != 256 ||
		base.hijackCalls != 256 || base.readFromCalls != 256 || base.fullDuplexCalls != 256 {
		t.Fatalf("delegation counts across 512 combos mismatch: %+v", base)
	}
}

func TestWrapAndWrapValue_FullInterfaceDelegation(t *testing.T) {
	t.Run("WrapValue minimal overlay forwards unhooked and falls back WriteString", func(t *testing.T) {
		base := newFullRW()
		sw, ov := WrapValue(base, minimalOverlay{w: base})

		sw.Header().Set("X-Test", "1")
		sw.WriteHeader(http.StatusCreated)
		_, _ = sw.Write([]byte("hi "))
		_, _ = io.WriteString(sw, "there") // falls back to overlay.Write
		_, _ = io.Copy(sw, struct{ io.Reader }{strings.NewReader("!")})
		sw.(http.Flusher).Flush()
		_ = sw.(httpFlushError).FlushError()
		_ = sw.(http.CloseNotifier).CloseNotify() //nolint:staticcheck // Test preservation of deprecated http.CloseNotifier.
		_, _, _ = sw.(http.Hijacker).Hijack()
		dl := time.Unix(100, 0)
		_ = sw.(httpDeadliner).SetReadDeadline(dl)
		_ = sw.(httpDeadliner).SetWriteDeadline(dl)
		_ = sw.(httpFullDuplexEnabler).EnableFullDuplex()
		_ = sw.(http.Pusher).Push("/a.css", nil)

		if ov.status != http.StatusCreated || ov.bytes != 8 {
			t.Fatalf("overlay = %+v, want status=201 bytes=8", ov)
		}
		if base.buf.String() != "hi there!" || base.writeStringCalls != 0 {
			t.Fatalf("base buf=%q writeStringCalls=%d", base.buf.String(), base.writeStringCalls)
		}
		if base.flushed != 1 || base.flushErrCalls != 1 || base.closeNotifyCalls != 1 ||
			base.hijackCalls != 1 || base.readFromCalls != 1 || base.fullDuplexCalls != 1 ||
			base.pushTarget != "/a.css" || !base.readDeadline.Equal(dl) || !base.writeDeadline.Equal(dl) {
			t.Fatalf("base optional calls mismatch: %+v", base)
		}
		if Unwrap(sw) != base {
			t.Fatalf("Unwrap(sw) != base")
		}
	})

	t.Run("Wrap full overlay intercepts all optional interfaces", func(t *testing.T) {
		base := newFullRW()
		ov := &fullOverlay{w: base}
		sw := Wrap(base, ov)

		_, _ = io.WriteString(sw, "abc")
		_, _ = io.Copy(sw, struct{ io.Reader }{strings.NewReader("def")})
		sw.(http.Flusher).Flush()
		_ = sw.(httpFlushError).FlushError()
		_ = sw.(http.CloseNotifier).CloseNotify() //nolint:staticcheck // Test preservation of deprecated http.CloseNotifier.
		_, _, _ = sw.(http.Hijacker).Hijack()
		dl := time.Unix(200, 0)
		_ = sw.(httpDeadliner).SetReadDeadline(dl)
		_ = sw.(httpDeadliner).SetWriteDeadline(dl)
		_ = sw.(httpFullDuplexEnabler).EnableFullDuplex()
		_ = sw.(http.Pusher).Push("/b.js", nil)

		if ov.bytes != 6 || ov.writeStrings != 1 || ov.readFroms != 1 ||
			ov.flushes != 1 || ov.flushErrs != 1 || ov.closeNotifs != 1 ||
			ov.hijacks != 1 || ov.readDL != 1 || ov.writeDL != 1 ||
			ov.fullDuplex != 1 || ov.pushes != 1 {
			t.Fatalf("fullOverlay counts mismatch: %+v", ov)
		}
		if base.buf.String() != "abcdef" || base.writeStringCalls != 1 {
			t.Fatalf("base buf=%q writeStringCalls=%d", base.buf.String(), base.writeStringCalls)
		}
	})

	t.Run("FlushError falls back to overlay.Flush when overlay implements only Flusher", func(t *testing.T) {
		base := newFullRW()
		sw, ov := WrapValue(base, flushOnlyOverlay{w: base})
		if err := sw.(httpFlushError).FlushError(); err != nil {
			t.Fatal(err)
		}
		if ov.flushed != 1 || base.flushed != 1 || base.flushErrCalls != 0 {
			t.Fatalf("flush fallback mismatch: ov.flushed=%d base.flushed=%d base.flushErr=%d",
				ov.flushed, base.flushed, base.flushErrCalls)
		}
	})
}

func TestNestedWrapAndResponseController(t *testing.T) {
	base := newFullRW()

	// Layer 1 (inner): minimal overlay
	sw1, ov1 := WrapValue(base, minimalOverlay{w: base})
	// Layer 2 (middle): intercepts Flush
	sw2, ov2 := WrapValue(sw1, flushOnlyOverlay{w: sw1})
	// Layer 3 (outer): minimal overlay
	sw3, ov3 := WrapValue(sw2, minimalOverlay{w: sw2})

	if Unwrap(sw3) != base {
		t.Fatal("Unwrap(sw3) != base")
	}

	// Write flows through all 3 layers.
	sw3.WriteHeader(http.StatusAccepted)
	_, _ = sw3.Write([]byte("hello"))
	if ov1.status != http.StatusAccepted || ov2.status != http.StatusAccepted || ov3.status != http.StatusAccepted {
		t.Fatalf("statuses = (%d, %d, %d)", ov1.status, ov2.status, ov3.status)
	}
	if ov1.bytes != 5 || ov2.bytes != 5 || ov3.bytes != 5 {
		t.Fatalf("bytes = (%d, %d, %d)", ov1.bytes, ov2.bytes, ov3.bytes)
	}

	// Flush on outer layer must still hit middle layer ov2 (hooked bit set), then base.
	sw3.(http.Flusher).Flush()
	if ov2.flushed != 1 || base.flushed != 1 {
		t.Fatalf("nested Flush: ov2.flushed=%d base.flushed=%d", ov2.flushed, base.flushed)
	}

	// Unhooked Push on outer layer bypasses straight to base in O(1).
	_ = sw3.(http.Pusher).Push("/fast", nil)
	if base.pushTarget != "/fast" {
		t.Fatalf("base.pushTarget = %q", base.pushTarget)
	}

	// http.ResponseController works seamlessly through the 3-layer chain.
	rc := http.NewResponseController(sw3)
	if err := rc.EnableFullDuplex(); err != nil {
		t.Fatalf("ResponseController.EnableFullDuplex: %v", err)
	}
	if base.fullDuplexCalls != 1 {
		t.Fatalf("base.fullDuplexCalls = %d, want 1", base.fullDuplexCalls)
	}
}

type nilUnwrapper struct {
	http.ResponseWriter
}

func (nilUnwrapper) Unwrap() http.ResponseWriter { return nil }

type writeDeadlineOnlyOverlay struct {
	minimalOverlay
	writeDL time.Time
}

func (o *writeDeadlineOnlyOverlay) SetWriteDeadline(d time.Time) error {
	o.writeDL = d
	return o.w.(httpWriteDeadliner).SetWriteDeadline(d)
}

func TestUnwrap_NonWrappedAndNil(t *testing.T) {
	if Unwrap(nil) != nil {
		t.Fatal("Unwrap(nil) should return nil")
	}
	nu := nilUnwrapper{}
	if Unwrap(nu) != nu {
		t.Fatal("Unwrap on nil-returning Unwrapper should stop and return itself")
	}
	rec := httptest.NewRecorder()
	if Unwrap(rec) != rec {
		t.Fatal("Unwrap on non-wrapped writer should return itself")
	}
	if Wrap(rec, nil) != rec {
		t.Fatal("Wrap(rec, nil) should return rec unchanged")
	}
	// Repeat Wrap on the same types to cover both cold and warm capsCache paths.
	for range 2 {
		if _, ok := Unwrap(Wrap(rec, &minimalOverlay{w: rec})).(*httptest.ResponseRecorder); !ok {
			t.Fatal("Unwrap on Wrap(rec) should return *httptest.ResponseRecorder")
		}
	}
	if _, ok := Unwrap(Wrap(Wrap(rec, &minimalOverlay{w: rec}), &minimalOverlay{w: rec})).(*httptest.ResponseRecorder); !ok {
		t.Fatal("Unwrap on double Wrap should return *httptest.ResponseRecorder")
	}
}

func TestEdgeCases_PartialDeadlineAndFlushErrorSymmetry(t *testing.T) {
	t.Run("overlay implementing only SetWriteDeadline is invoked", func(t *testing.T) {
		base := newFullRW()
		sw1, ov := WrapValue(base, writeDeadlineOnlyOverlay{w: base})
		sw2, _ := WrapValue(sw1, minimalOverlay{w: sw1})

		dl := time.Unix(300, 0)
		rc := http.NewResponseController(sw2)
		if err := rc.SetWriteDeadline(dl); err != nil {
			t.Fatal(err)
		}
		if !ov.writeDL.Equal(dl) || !base.writeDeadline.Equal(dl) {
			t.Fatalf("write deadline mismatch: ov=%v base=%v", ov.writeDL, base.writeDeadline)
		}
		if err := rc.SetReadDeadline(dl); err != nil {
			t.Fatal(err)
		}
		if !base.readDeadline.Equal(dl) {
			t.Fatalf("read deadline mismatch: base=%v", base.readDeadline)
		}
	})

	t.Run("FlushError-only overlay is invoked via Flusher.Flush", func(t *testing.T) {
		base := &flushErrRW{}
		sw1, ov := WrapValue(base, flushErrOverlay{w: base})
		sw2 := Wrap(sw1, &minimalOverlay{w: sw1})

		sw2.(http.Flusher).Flush()
		if !ov.called {
			t.Fatal("FlushError-only overlay was not invoked via Flusher.Flush")
		}
	})

	t.Run("Wrap(nil, overlay) and ResponseController ErrNotSupported", func(t *testing.T) {
		sw, _ := WrapValue(nil, minimalOverlay{})
		if Unwrap(sw) != sw {
			t.Fatal("Unwrap on nil-wrapped writer should return sw")
		}
		if err := http.NewResponseController(sw).Flush(); !errors.Is(err, http.ErrNotSupported) {
			t.Fatalf("Flush on combo=0 writer = %v, want ErrNotSupported", err)
		}
	})

	t.Run("overlay implementing only SetReadDeadline is invoked", func(t *testing.T) {
		base := newFullRW()
		sw1, ov := WrapValue(base, readDeadlineOnlyOverlay{w: base})
		sw2 := Wrap(sw1, &minimalOverlay{w: sw1})

		dl := time.Unix(400, 0)
		rc := http.NewResponseController(sw2)
		if err := rc.SetReadDeadline(dl); err != nil {
			t.Fatal(err)
		}
		if !ov.readDL.Equal(dl) || !base.readDeadline.Equal(dl) {
			t.Fatalf("read deadline mismatch: ov=%v base=%v", ov.readDL, base.readDeadline)
		}
		if err := rc.SetWriteDeadline(dl); err != nil {
			t.Fatal(err)
		}
		if !base.writeDeadline.Equal(dl) {
			t.Fatalf("write deadline mismatch: base=%v", base.writeDeadline)
		}
	})

	t.Run("nested fullOverlay inner + minimalOverlay outer forwards all hooked methods via next", func(t *testing.T) {
		base := newFullRW()
		inner := &fullOverlay{w: base}
		sw1 := Wrap(base, inner)
		sw2, _ := WrapValue(sw1, minimalOverlay{w: sw1})

		_, _ = io.Copy(sw2, struct{ io.Reader }{strings.NewReader("xyz")})
		sw2.(http.Flusher).Flush()
		_ = sw2.(httpFlushError).FlushError()
		_ = sw2.(http.CloseNotifier).CloseNotify() //nolint:staticcheck // Test preservation of deprecated http.CloseNotifier.
		_, _, _ = sw2.(http.Hijacker).Hijack()
		dl := time.Unix(500, 0)
		_ = sw2.(httpDeadliner).SetReadDeadline(dl)
		_ = sw2.(httpDeadliner).SetWriteDeadline(dl)
		_ = sw2.(httpFullDuplexEnabler).EnableFullDuplex()
		_ = sw2.(http.Pusher).Push("/nested", nil)

		if inner.readFroms != 1 || inner.flushes != 1 || inner.flushErrs != 1 ||
			inner.closeNotifs != 1 || inner.hijacks != 1 || inner.readDL != 1 ||
			inner.writeDL != 1 || inner.fullDuplex != 1 || inner.pushes != 1 {
			t.Fatalf("inner fullOverlay missed hooked calls: %+v", inner)
		}
	})

	t.Run("external Unwrapper in chain and single-deadline base via ResponseController", func(t *testing.T) {
		base := &singleReadDeadlineRW{}
		ext := &extUnwrapper{w: base}
		sw1 := Wrap(ext, &minimalOverlay{w: ext})
		extMid := &extUnwrapper{w: sw1}
		sw2, _ := WrapValue(extMid, minimalOverlay{w: extMid})

		if Unwrap(sw2) != base {
			t.Fatal("Unwrap did not reach base through external Unwrappers")
		}
		dl := time.Unix(600, 0)
		if err := http.NewResponseController(sw2).SetReadDeadline(dl); err != nil {
			t.Fatalf("ResponseController.SetReadDeadline: %v", err)
		}
		if !base.readDL.Equal(dl) {
			t.Fatalf("base.readDL = %v, want %v", base.readDL, dl)
		}
	})
}

type readDeadlineOnlyOverlay struct {
	minimalOverlay
	readDL time.Time
}

func (o *readDeadlineOnlyOverlay) SetReadDeadline(d time.Time) error {
	o.readDL = d
	return o.w.(httpReadDeadliner).SetReadDeadline(d)
}

type extUnwrapper struct {
	w http.ResponseWriter
}

func (e *extUnwrapper) Header() http.Header         { return e.w.Header() }
func (e *extUnwrapper) WriteHeader(code int)        { e.w.WriteHeader(code) }
func (e *extUnwrapper) Write(p []byte) (int, error) { return e.w.Write(p) }
func (e *extUnwrapper) Unwrap() http.ResponseWriter { return e.w }

type baseOnlyRW struct{}

func (baseOnlyRW) Header() http.Header         { return make(http.Header) }
func (baseOnlyRW) WriteHeader(int)             {}
func (baseOnlyRW) Write(p []byte) (int, error) { return len(p), nil }

type singleReadDeadlineRW struct {
	baseOnlyRW
	readDL time.Time
}

func (s *singleReadDeadlineRW) SetReadDeadline(d time.Time) error { s.readDL = d; return nil }

type singleFlusherRW struct{ baseOnlyRW }

func (singleFlusherRW) Flush() {}

type singleFlushErrRW struct{ baseOnlyRW }

func (singleFlushErrRW) FlushError() error { return nil }

type singleCloseRW struct{ baseOnlyRW }

func (singleCloseRW) CloseNotify() <-chan bool { return nil }

type singleHijackRW struct{ baseOnlyRW }

func (singleHijackRW) Hijack() (net.Conn, *bufio.ReadWriter, error) { return nil, nil, nil }

type singleReaderFromRW struct{ baseOnlyRW }

func (singleReaderFromRW) ReadFrom(io.Reader) (int64, error) { return 0, nil }

type singleDeadlinerRW struct{ baseOnlyRW }

func (singleDeadlinerRW) SetReadDeadline(time.Time) error  { return nil }
func (singleDeadlinerRW) SetWriteDeadline(time.Time) error { return nil }

type singleFullDuplexRW struct{ baseOnlyRW }

func (singleFullDuplexRW) EnableFullDuplex() error { return nil }

type singlePusherRW struct{ baseOnlyRW }

func (singlePusherRW) Push(string, *http.PushOptions) error { return nil }

type singleStringWriterRW struct{ baseOnlyRW }

func (singleStringWriterRW) WriteString(s string) (int, error) { return len(s), nil }

func TestDetectCombo_EachOptionalInterfaceViaWrap(t *testing.T) {
	tests := []struct {
		name string
		w    http.ResponseWriter
		want uint16
	}{
		{"none", baseOnlyRW{}, 0},
		{"Flusher", singleFlusherRW{}, bitFlusher},
		{"FlushError", singleFlushErrRW{}, bitFlushError},
		{"CloseNotifier", singleCloseRW{}, bitCloseNotifier},
		{"Hijacker", singleHijackRW{}, bitHijacker},
		{"ReaderFrom", singleReaderFromRW{}, bitReaderFrom},
		{"Deadliner", singleDeadlinerRW{}, bitDeadliner},
		{"FullDuplex", singleFullDuplexRW{}, bitFullDuplexEnabler},
		{"Pusher", singlePusherRW{}, bitPusher},
		{"StringWriter", singleStringWriterRW{}, bitStringWriter},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sw, _ := WrapValue(tt.w, minimalOverlay{w: tt.w})
			_, gotCombo, _ := sw.(wrappedWriter).httpsnoopMeta()
			if gotCombo != tt.want {
				t.Fatalf("combo = %09b, want %09b", gotCombo, tt.want)
			}
			// Verify only the expected interface is exposed on sw.
			check := func(bit uint16, ok bool) {
				if ok != (tt.want&bit != 0) {
					t.Errorf("interface bit %09b exposed=%v, want %v", bit, ok, tt.want&bit != 0)
				}
			}
			_, ok := sw.(http.Flusher)
			check(bitFlusher, ok)
			_, ok = sw.(httpFlushError)
			check(bitFlushError, ok)
			_, ok = sw.(http.CloseNotifier) //nolint:staticcheck // Test preservation of deprecated http.CloseNotifier.
			check(bitCloseNotifier, ok)
			_, ok = sw.(http.Hijacker)
			check(bitHijacker, ok)
			_, ok = sw.(io.ReaderFrom)
			check(bitReaderFrom, ok)
			_, ok = sw.(httpDeadliner)
			check(bitDeadliner, ok)
			_, ok = sw.(httpFullDuplexEnabler)
			check(bitFullDuplexEnabler, ok)
			_, ok = sw.(http.Pusher)
			check(bitPusher, ok)
			_, ok = sw.(io.StringWriter)
			check(bitStringWriter, ok)
		})
	}
}

type flushErrRW struct {
	h   http.Header
	err error
}

func (w *flushErrRW) Header() http.Header {
	if w.h == nil {
		w.h = make(http.Header)
	}
	return w.h
}
func (w *flushErrRW) Write(p []byte) (int, error) { return len(p), nil }
func (w *flushErrRW) WriteHeader(int)             {}
func (w *flushErrRW) Flush()                      {}
func (w *flushErrRW) FlushError() error           { return w.err }

type flushErrOverlay struct {
	minimalOverlay
	called bool
}

func (o *flushErrOverlay) FlushError() error {
	o.called = true
	return o.w.(httpFlushError).FlushError()
}

func TestWrap_ResponseControllerAndWriteStringFallback(t *testing.T) {
	t.Run("WriteString routes through Write on httptest.ResponseRecorder", func(t *testing.T) {
		rec := httptest.NewRecorder()
		sw, ov := WrapValue(rec, minimalOverlay{w: rec})
		if _, ok := sw.(io.StringWriter); !ok {
			t.Fatal("wrapped ResponseRecorder should expose io.StringWriter")
		}
		if _, err := io.WriteString(sw, "hello"); err != nil {
			t.Fatal(err)
		}
		if ov.bytes != 5 || rec.Body.String() != "hello" {
			t.Fatalf("ov.bytes=%d body=%q", ov.bytes, rec.Body.String())
		}
	})

	t.Run("ResponseController.Flush preserves FlushError when unhooked", func(t *testing.T) {
		wantErr := errors.New("flush failed")
		base := &flushErrRW{err: wantErr}
		sw, _ := WrapValue(base, minimalOverlay{w: base})
		if err := http.NewResponseController(sw).Flush(); !errors.Is(err, wantErr) {
			t.Fatalf("got err %v, want %v", err, wantErr)
		}
	})

	t.Run("ResponseController.Flush preserves FlushError via FlushError overlay", func(t *testing.T) {
		wantErr := errors.New("flush failed")
		base := &flushErrRW{err: wantErr}
		sw, ov := WrapValue(base, flushErrOverlay{w: base})
		if err := http.NewResponseController(sw).Flush(); !errors.Is(err, wantErr) {
			t.Fatalf("got err %v, want %v", err, wantErr)
		}
		if !ov.called {
			t.Fatal("FlushError overlay was not called")
		}
	})
}

type rewriteOverlay struct {
	w          http.ResponseWriter
	rewriteHdr int
	rewriteStr string
	writeErr   error
}

func (o *rewriteOverlay) Header() http.Header { return o.w.Header() }
func (o *rewriteOverlay) WriteHeader(code int) {
	if o.rewriteHdr != 0 {
		code = o.rewriteHdr
	}
	o.w.WriteHeader(code)
}

func (o *rewriteOverlay) Write(p []byte) (int, error) {
	if o.writeErr != nil {
		return 0, o.writeErr
	}
	if o.rewriteStr != "" {
		return o.w.Write([]byte(o.rewriteStr))
	}
	return o.w.Write(p)
}

func TestWrap_Integration(t *testing.T) {
	tests := []struct {
		name     string
		handler  http.HandlerFunc
		overlay  func(http.ResponseWriter) rewriteOverlay
		wantCode int
		wantBody string
	}{
		{
			name:     "WriteHeader passthrough",
			handler:  func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
			overlay:  func(w http.ResponseWriter) rewriteOverlay { return rewriteOverlay{w: w} },
			wantCode: http.StatusNotFound,
		},
		{
			name:    "WriteHeader rewrite",
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
			overlay: func(w http.ResponseWriter) rewriteOverlay {
				return rewriteOverlay{w: w, rewriteHdr: http.StatusForbidden}
			},
			wantCode: http.StatusForbidden,
		},
		{
			name:     "Write passthrough",
			handler:  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("foo")) },
			overlay:  func(w http.ResponseWriter) rewriteOverlay { return rewriteOverlay{w: w} },
			wantCode: http.StatusOK,
			wantBody: "foo",
		},
		{
			name: "Write rewrite",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				if n, err := w.Write([]byte("foo")); err != nil || n != len("foobar") {
					t.Errorf("Write = (%d, %v)", n, err)
				}
			},
			overlay:  func(w http.ResponseWriter) rewriteOverlay { return rewriteOverlay{w: w, rewriteStr: "foobar"} },
			wantCode: http.StatusOK,
			wantBody: "foobar",
		},
		{
			name: "Write error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				if n, err := w.Write([]byte("foo")); n != 0 || !errors.Is(err, io.EOF) {
					t.Errorf("Write = (%d, %v), want (0, EOF)", n, err)
				}
			},
			overlay:  func(w http.ResponseWriter) rewriteOverlay { return rewriteOverlay{w: w, writeErr: io.EOF} },
			wantCode: http.StatusOK,
		},
		{
			name: "Flush and ResponseController streaming",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				fl, ok := w.(http.Flusher)
				if !ok {
					t.Error("wrapped net/http response writer does not implement http.Flusher")
					return
				}
				_, _ = w.Write([]byte("part1-"))
				fl.Flush()
				_, _ = w.Write([]byte("part2"))
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("ResponseController.Flush: %v", err)
				}
			},
			overlay:  func(w http.ResponseWriter) rewriteOverlay { return rewriteOverlay{w: w} },
			wantCode: http.StatusOK,
			wantBody: "part1-part2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				lis := netchan.NewListener()
				srv := &http.Server{
					Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						sw, _ := WrapValue(w, tt.overlay(w))
						tt.handler(sw, r)
					}),
				}
				done := make(chan struct{})
				go func() {
					defer close(done)
					_ = srv.Serve(lis)
				}()
				defer func() {
					_ = srv.Close()
					_ = lis.Close()
					<-done
				}()

				client := &http.Client{
					Transport: &http.Transport{
						DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
							return lis.Dial(ctx)
						},
					},
				}
				defer client.CloseIdleConnections()

				res, err := client.Get("http://example.test/")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = res.Body.Close() }()
				body, err := io.ReadAll(res.Body)
				if err != nil {
					t.Fatal(err)
				}
				if res.StatusCode != tt.wantCode || string(body) != tt.wantBody {
					t.Fatalf("got (%d, %q), want (%d, %q)", res.StatusCode, string(body), tt.wantCode, tt.wantBody)
				}
			})
		})
	}
}

func BenchmarkWrappedWrite(b *testing.B) {
	base := newFullRW()
	sw, _ := WrapValue(base, minimalOverlay{w: base})
	payload := []byte("hello world")
	b.ReportAllocs()
	for b.Loop() {
		base.buf.Reset()
		if _, err := sw.Write(payload); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWrap(b *testing.B) {
	base := newFullRW()
	b.ReportAllocs()
	for b.Loop() {
		ov := &minimalOverlay{w: base}
		sw := Wrap(base, ov)
		sw.WriteHeader(http.StatusOK)
	}
}

func BenchmarkWrapValue(b *testing.B) {
	base := newFullRW()
	b.ReportAllocs()
	for b.Loop() {
		sw, _ := WrapValue(base, minimalOverlay{w: base})
		sw.WriteHeader(http.StatusOK)
	}
}

func BenchmarkWrapNested3(b *testing.B) {
	base := newFullRW()
	b.ReportAllocs()
	for b.Loop() {
		sw1, _ := WrapValue(base, minimalOverlay{w: base})
		sw2, _ := WrapValue(sw1, minimalOverlay{w: sw1})
		sw3, _ := WrapValue(sw2, minimalOverlay{w: sw2})
		sw3.WriteHeader(http.StatusOK)
	}
}

func BenchmarkWrappedWriteString(b *testing.B) {
	base := newFullRW()
	sw, _ := WrapValue(base, fullOverlay{w: base})
	ws := sw.(io.StringWriter)
	b.ReportAllocs()
	for b.Loop() {
		base.buf.Reset()
		if _, err := ws.WriteString("hello world"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWrappedFlush(b *testing.B) {
	base := newFullRW()
	sw, _ := WrapValue(base, minimalOverlay{w: base})
	fl := sw.(http.Flusher)
	b.ReportAllocs()
	for b.Loop() {
		fl.Flush()
	}
}

func BenchmarkWrapUnwrap(b *testing.B) {
	base := newFullRW()
	sw1, _ := WrapValue(base, minimalOverlay{w: base})
	sw2, _ := WrapValue(sw1, minimalOverlay{w: sw1})
	sw3, _ := WrapValue(sw2, minimalOverlay{w: sw2})
	b.ReportAllocs()
	for b.Loop() {
		if Unwrap(sw3) != base {
			b.Fatal("unexpected unwrap")
		}
	}
}
