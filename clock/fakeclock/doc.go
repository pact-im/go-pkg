// Package fakeclock provides a deterministic, concurrency-safe fake clock for
// testing users of [go.pact.im/x/clock].
//
// # Monotonic and wall clocks
//
// Like a real operating system and the Go runtime, [Clock] tracks monotonic
// time and wall-clock time separately:
//
//   - Monotonic time never decreases and governs all scheduled events, timers,
//     tickers, and context deadlines.
//   - Wall time is the [time.Time] returned by [Clock.Now] and delivered on
//     timer channels, ticker channels, and event callbacks. Any host OS
//     monotonic reading on inputs is stripped so tests never depend on the host
//     clock.
//
// Advancing time moves monotonic and wall time forward together and triggers
// due items with the resulting wall time. Wall-time adjustments shift only wall
// time (forward or backward) without firing or shifting scheduled deadlines,
// enabling deterministic tests of NTP clock jumps.
package fakeclock
