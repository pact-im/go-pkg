// Package clock defines testable interfaces and helpers for measuring time,
// scheduling callbacks, timers, tickers, sleeping, and clock-driven context
// deadlines.
//
// Create a [*Clock] from any [Scheduler] with [New], or use [System] (also the
// default for a nil *Clock or zero-value Clock) to delegate directly to the
// standard [time] and [context] packages. For deterministic tests, see
// [go.pact.im/x/clock/fakeclock] or [testing/synctest] with [System].
//
// # Capabilities
//
// If a component only reads the current time and does not schedule events,
// accept a func() time.Time (such as clk.Now) rather than *Clock. Because
// Schedule, Timer, and Ticker can each be implemented in terms of the others,
// *Clock does not split them into narrower capability types.
//
// # Implementing a Scheduler
//
// A custom [Scheduler] only needs to implement [Scheduler.Schedule]; [*Clock]
// derives all higher-level operations over it with no persistent background
// goroutines. Optional interfaces ([NowScheduler], [TimerScheduler],
// [TickerScheduler], [DeadlineScheduler]) provide native fast paths.
//
// Custom [Scheduler] implementations must follow three rules:
//
//  1. Asynchronous callback: Schedule(d, f) must invoke f in its own goroutine
//     when the event expires, never synchronously on the caller’s stack or
//     while holding locks that f or Event.Stop might acquire.
//  2. Non-positive duration: Schedule(d, f) with d <= 0 must fire immediately
//     without waiting for external clock progression.
//  3. Cancellation: Event.Stop and Event.Reset return true iff the event was
//     still pending before the call and prevent the prior invocation of f from
//     starting.
//
// # System vs custom clocks
//
// Because Go’s runtime timer channel hooks are internal to package [time],
// custom clocks and portable fallbacks differ from [System] in two ways:
//
//   - Channel capacity: [System] timers and tickers expose unbuffered runtime
//     channels (cap(C()) == 0), while custom clocks and fallbacks may use a
//     capacity-1 buffer. Callers must not depend on cap(C()) or len(C()).
//   - Resource cleanup: [System] timers and tickers can be garbage-collected
//     without calling Stop, whereas custom clocks and fallbacks remain
//     registered with their [Scheduler] until they fire or Stop is called.
//     Always call Stop (typically with defer) when a timer or ticker is no
//     longer needed.
package clock
