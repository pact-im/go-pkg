package httpsnoop

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"reflect"
	"sync"
	"time"
)

// Writer constrains a concrete overlay type T whose pointer *T implements
// [http.ResponseWriter], used by [WrapValue].
type Writer[T any] interface {
	*T
	http.ResponseWriter
}

// Unwrapper is implemented by every [http.ResponseWriter] wrapped by [Wrap]
// (when overlay is non-nil) and [WrapValue], matching [http.ResponseController]
// and standard middleware unwrapping conventions.
type Unwrapper interface {
	Unwrap() http.ResponseWriter
}

// Bit layout invariant across combo, hooked, caps, and selfHooks:
//
// Bits 0..8 match the generated bitStringWriter..bitFlusher constants in
// wrap.go. Bit 3 (bitDeadliner) represents the combined Read+Write deadline
// pair in combo and hooked, whereas in caps and selfHooks SetReadDeadline and
// SetWriteDeadline are tracked independently on bit 3 (capReadDeadliner) and
// bit 9 (capWriteDeadliner). Aligning all other 8 bits allows deriving combo
// and overlay hook masks purely with bitwise operations.
const (
	capReadDeadliner  uint16 = bitDeadliner
	capWriteDeadliner uint16 = 1 << 9
	capBothDeadliners uint16 = capReadDeadliner | capWriteDeadliner
)

type httpFlushError interface {
	FlushError() error
}

type httpReadDeadliner interface {
	SetReadDeadline(deadline time.Time) error
}

type httpWriteDeadliner interface {
	SetWriteDeadline(deadline time.Time) error
}

type httpFullDuplexEnabler interface {
	EnableFullDuplex() error
}

type wrappedWriter interface {
	httpsnoopMeta() (base http.ResponseWriter, combo, hooked uint16)
}

// capsCache memoizes detectCaps by concrete reflect.Type (map[reflect.Type]uint16),
// following the same pattern as encoding/json/v2's arshaler cache. Because a
// type's method set in Go is immutable for the lifetime of the process and
// reflect.Type values are already permanently kept alive by the runtime, this
// cache is observationally pure and concurrency-safe via Load / LoadOrStore.
var capsCache sync.Map

// Wrap returns an [http.ResponseWriter] that routes Header, WriteHeader, and
// Write calls to overlay while preserving [Unwrapper] and the exact subset of
// optional interfaces implemented by w ([http.Flusher], FlushError,
// [http.CloseNotifier], [http.Hijacker], [io.ReaderFrom],
// SetReadDeadline/SetWriteDeadline, EnableFullDuplex, [http.Pusher], and
// [io.StringWriter]). Interfaces implemented only by overlay are not exposed.
//
// Optional interface calls route to overlay when it also implements them, and
// forward to the underlying writer otherwise, with these rules:
//
//   - [io.ReaderFrom]: forwarded directly unless overlay implements it
//     (overlays counting or transforming bytes should implement it).
//   - [io.StringWriter]: falls back to overlay.Write([]byte(s)) if unhooked.
//   - Flush / FlushError: cross-routed when overlay implements only one
//     (FlushError calling Flush returns nil; Flush calling FlushError discards
//     any error).
//   - SetReadDeadline / SetWriteDeadline: exposed on the wrapper only when w
//     implements both (single-method writers remain reachable via [Unwrapper]
//     and [http.ResponseController]).
//
// If overlay is nil, Wrap returns w unchanged.
func Wrap(w, overlay http.ResponseWriter) http.ResponseWriter {
	if overlay == nil {
		return w
	}
	var core rwCore
	initCore(&core, w, overlay)
	return dispatchWrap(&core, core.combo)
}

// valueBox co-locates rwCore and the concrete overlay T in a single heap
// allocation for WrapValue while keeping all 511 generated wrapper types
// non-generic (compiled once per binary instead of 511×N per overlay shape).
type valueBox[T any] struct {
	core    rwCore
	overlay T
}

// WrapValue is like [Wrap] for a concrete value overlay T whose pointer *T
// implements [http.ResponseWriter]. It returns both the wrapped writer and a
// pointer to the stored overlay.
func WrapValue[T any, PT Writer[T]](w http.ResponseWriter, overlay T) (http.ResponseWriter, PT) {
	box := &valueBox[T]{overlay: overlay}
	ov := PT(&box.overlay)
	initCore(&box.core, w, ov)
	return dispatchWrap(&box.core, box.core.combo), ov
}

func initCore(c *rwCore, w, overlay http.ResponseWriter) {
	var base http.ResponseWriter
	var combo, hooked uint16
	if ww, ok := w.(wrappedWriter); ok {
		// Nested Wrap: inherit the innermost base writer, combo bitmask, and
		// accumulated hooked mask in O(1) without re-probing w.
		base, combo, hooked = ww.httpsnoopMeta()
	} else {
		base = w
		combo = comboFromCaps(lookupCaps(w))
	}

	c.next = w
	c.base = base
	c.overlay = overlay
	c.combo = combo
	c.innerHooked = hooked
	if combo != 0 {
		ovHooked, selfHooks := resolveOverlayHooks(lookupCaps(overlay), combo)
		c.hooked = hooked | ovHooked
		c.selfHooks = selfHooks
	}
}

// Unwrap repeatedly calls [Unwrapper.Unwrap] until reaching the innermost
// non-nil [http.ResponseWriter].
func Unwrap(w http.ResponseWriter) http.ResponseWriter {
	for {
		u, ok := w.(Unwrapper)
		if !ok {
			return w
		}
		inner := u.Unwrap()
		if inner == nil {
			return w
		}
		w = inner
	}
}

func lookupCaps(w http.ResponseWriter) uint16 {
	if w == nil {
		return 0
	}
	t := reflect.TypeOf(w)
	if v, ok := capsCache.Load(t); ok {
		return v.(uint16)
	}
	caps := detectCaps(w)
	// LoadOrStore is atomic and race-free; all goroutines compute the exact
	// same immutable bitmask for t.
	capsCache.LoadOrStore(t, caps)
	return caps
}

func detectCaps(w http.ResponseWriter) uint16 {
	var caps uint16
	if _, ok := w.(http.Flusher); ok {
		caps |= bitFlusher
	}
	if _, ok := w.(httpFlushError); ok {
		caps |= bitFlushError
	}
	if _, ok := w.(http.CloseNotifier); ok { //nolint:staticcheck // Preserve deprecated http.CloseNotifier when implemented by underlying writer.
		caps |= bitCloseNotifier
	}
	if _, ok := w.(http.Hijacker); ok {
		caps |= bitHijacker
	}
	if _, ok := w.(io.ReaderFrom); ok {
		caps |= bitReaderFrom
	}
	if _, ok := w.(httpReadDeadliner); ok {
		caps |= capReadDeadliner
	}
	if _, ok := w.(httpWriteDeadliner); ok {
		caps |= capWriteDeadliner
	}
	if _, ok := w.(httpFullDuplexEnabler); ok {
		caps |= bitFullDuplexEnabler
	}
	if _, ok := w.(http.Pusher); ok {
		caps |= bitPusher
	}
	if _, ok := w.(io.StringWriter); ok {
		caps |= bitStringWriter
	}
	return caps
}

// comboFromCaps collapses the 10-bit capability mask into the 9-bit wrapper
// combo index: bitDeadliner is exposed only when both SetReadDeadline and
// SetWriteDeadline are implemented (keeping the generated table at 512 cases;
// single-method deadline writers remain reachable via Unwrap / ResponseController).
func comboFromCaps(caps uint16) uint16 {
	combo := caps &^ capBothDeadliners
	if caps&capBothDeadliners == capBothDeadliners {
		combo |= bitDeadliner
	}
	return combo
}

// resolveOverlayHooks derives (hooked, selfHooks) from the overlay's 10-bit
// capability mask and the underlying writer's 9-bit combo mask in O(1) using
// bitwise operations.
func resolveOverlayHooks(ovCaps, combo uint16) (hooked, selfHooks uint16) {
	// Interfaces that map 1-to-1 between overlay and underlying writer.
	const directMask = bitCloseNotifier | bitHijacker | bitReaderFrom | bitFullDuplexEnabler | bitPusher
	direct := ovCaps & combo & directMask
	hooked = direct
	selfHooks = direct

	// Flush and FlushError cross-hook each other: if the base exposes either
	// and the overlay implements either, outer layers must route both flush
	// methods through this layer.
	if flushCombo := combo & (bitFlusher | bitFlushError); flushCombo != 0 {
		if ovFlush := ovCaps & (bitFlusher | bitFlushError); ovFlush != 0 {
			selfHooks |= ovFlush
			hooked |= flushCombo
		}
	}

	// Deadliner: hooking either SetReadDeadline or SetWriteDeadline on the
	// overlay marks bitDeadliner hooked for outer layers while selfHooks
	// records each deadline method independently.
	if combo&bitDeadliner != 0 {
		if ovDL := ovCaps & capBothDeadliners; ovDL != 0 {
			selfHooks |= ovDL
			hooked |= bitDeadliner
		}
	}

	// StringWriter sets selfHooks only (never hooked): WriteString always
	// enters this layer and either calls overlay.WriteString or falls back to
	// overlay.Write.
	selfHooks |= ovCaps & combo & bitStringWriter
	return hooked, selfHooks
}

// rwCore holds the shared state for every wrapped writer. Each generated
// optional-interface wrapper embeds *rwCore (a single-pointer directIface
// struct), so boxing the wrapper into http.ResponseWriter incurs zero extra
// allocations and promotes the 5 base methods below automatically.
type rwCore struct {
	next        http.ResponseWriter
	base        http.ResponseWriter
	overlay     http.ResponseWriter
	combo       uint16
	innerHooked uint16 // optional interfaces hooked by inner wrapped layers only
	hooked      uint16 // optional interfaces hooked by inner layers or this layer
	selfHooks   uint16 // optional interfaces implemented directly by overlay
}

func (c *rwCore) Header() http.Header         { return c.overlay.Header() }
func (c *rwCore) WriteHeader(code int)        { c.overlay.WriteHeader(code) }
func (c *rwCore) Write(p []byte) (int, error) { return c.overlay.Write(p) }
func (c *rwCore) Unwrap() http.ResponseWriter { return c.next }
func (c *rwCore) httpsnoopMeta() (http.ResponseWriter, uint16, uint16) {
	return c.base, c.combo, c.hooked
}

func (c *rwCore) flush() {
	if c.selfHooks&bitFlusher != 0 {
		c.overlay.(http.Flusher).Flush()
		return
	}
	if c.selfHooks&bitFlushError != 0 {
		_ = c.overlay.(httpFlushError).FlushError()
		return
	}
	if c.innerHooked&bitFlusher == 0 {
		c.base.(http.Flusher).Flush()
		return
	}
	c.next.(http.Flusher).Flush()
}

func (c *rwCore) flushError() error {
	if c.selfHooks&bitFlushError != 0 {
		return c.overlay.(httpFlushError).FlushError()
	}
	if c.selfHooks&bitFlusher != 0 {
		c.overlay.(http.Flusher).Flush()
		return nil
	}
	if c.innerHooked&bitFlushError == 0 {
		return c.base.(httpFlushError).FlushError()
	}
	return c.next.(httpFlushError).FlushError()
}

func (c *rwCore) closeNotify() <-chan bool {
	if c.selfHooks&bitCloseNotifier != 0 {
		return c.overlay.(http.CloseNotifier).CloseNotify() //nolint:staticcheck // Preserve deprecated http.CloseNotifier when implemented by overlay.
	}
	if c.innerHooked&bitCloseNotifier == 0 {
		return c.base.(http.CloseNotifier).CloseNotify() //nolint:staticcheck // Preserve deprecated http.CloseNotifier when implemented by base writer.
	}
	return c.next.(http.CloseNotifier).CloseNotify() //nolint:staticcheck // Preserve deprecated http.CloseNotifier when implemented by inner layer.
}

func (c *rwCore) hijack() (net.Conn, *bufio.ReadWriter, error) {
	if c.selfHooks&bitHijacker != 0 {
		return c.overlay.(http.Hijacker).Hijack()
	}
	if c.innerHooked&bitHijacker == 0 {
		return c.base.(http.Hijacker).Hijack()
	}
	return c.next.(http.Hijacker).Hijack()
}

func (c *rwCore) readFrom(src io.Reader) (int64, error) {
	if c.selfHooks&bitReaderFrom != 0 {
		return c.overlay.(io.ReaderFrom).ReadFrom(src)
	}
	if c.innerHooked&bitReaderFrom == 0 {
		return c.base.(io.ReaderFrom).ReadFrom(src)
	}
	return c.next.(io.ReaderFrom).ReadFrom(src)
}

func (c *rwCore) setReadDeadline(deadline time.Time) error {
	if c.selfHooks&capReadDeadliner != 0 {
		return c.overlay.(httpReadDeadliner).SetReadDeadline(deadline)
	}
	if c.innerHooked&bitDeadliner == 0 {
		return c.base.(httpReadDeadliner).SetReadDeadline(deadline)
	}
	return c.next.(httpReadDeadliner).SetReadDeadline(deadline)
}

func (c *rwCore) setWriteDeadline(deadline time.Time) error {
	if c.selfHooks&capWriteDeadliner != 0 {
		return c.overlay.(httpWriteDeadliner).SetWriteDeadline(deadline)
	}
	if c.innerHooked&bitDeadliner == 0 {
		return c.base.(httpWriteDeadliner).SetWriteDeadline(deadline)
	}
	return c.next.(httpWriteDeadliner).SetWriteDeadline(deadline)
}

func (c *rwCore) enableFullDuplex() error {
	if c.selfHooks&bitFullDuplexEnabler != 0 {
		return c.overlay.(httpFullDuplexEnabler).EnableFullDuplex()
	}
	if c.innerHooked&bitFullDuplexEnabler == 0 {
		return c.base.(httpFullDuplexEnabler).EnableFullDuplex()
	}
	return c.next.(httpFullDuplexEnabler).EnableFullDuplex()
}

func (c *rwCore) push(target string, opts *http.PushOptions) error {
	if c.selfHooks&bitPusher != 0 {
		return c.overlay.(http.Pusher).Push(target, opts)
	}
	if c.innerHooked&bitPusher == 0 {
		return c.base.(http.Pusher).Push(target, opts)
	}
	return c.next.(http.Pusher).Push(target, opts)
}

func (c *rwCore) writeString(str string) (int, error) {
	if c.selfHooks&bitStringWriter != 0 {
		return c.overlay.(io.StringWriter).WriteString(str)
	}
	return c.overlay.Write([]byte(str))
}
