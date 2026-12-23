// Package process provides primitives for running and supervising stateful
// background processes.
//
// A [Runner] defines a composable process lifecycle, and a [*Process] drives a
// single runner behind explicit Start and Stop calls.
//
// # Shutdown model
//
// Every primitive in this package distinguishes graceful shutdown from forced
// shutdown:
//
//   - Graceful shutdown begins when a runner’s callback returns (or when Stop
//     is called). The runner’s context remains uncanceled so cleanup may flush
//     state or finish in-flight work.
//   - Forced shutdown begins when the parent context is canceled, signaling
//     components to abort promptly.
//   - Unexpected exit cancels the callback’s context so dependent components
//     unwind before the process returns.
//
// # Composition
//
// Topologies compose runners hierarchically—nested, parallel, or sequential.
package process
