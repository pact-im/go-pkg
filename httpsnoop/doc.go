// Package httpsnoop wraps an [http.ResponseWriter] with an overlay while
// preserving the exact subset of optional interfaces implemented by the
// underlying writer.
//
// Use [Wrap] for pointer or interface overlays, or [WrapValue] for concrete
// value overlays. Wrapped writers implement [Unwrapper] for compatibility with
// [http.ResponseController] and [Unwrap].
package httpsnoop
