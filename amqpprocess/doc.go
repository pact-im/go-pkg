// Package amqpprocess provides [process.Runner] primitives for managing AMQP
// 0-9-1 connections, channels, sessions, and consumers on top of
// [github.com/rabbitmq/amqp091-go].
//
// # Lifecycle and composition
//
// [Connection] maintains a single long-lived [*amqp.Connection] with automatic
// reconnection via [flaky.Executor]. Its Run method is non-blocking: it starts
// the background connection loop and invokes its callback immediately.
//
// Dependent channels attach to a [Connection] using two specialized runners:
//
//   - [Channel] maintains a single [*amqp.Channel] (with optional Setup such as
//     [ConfirmMode] and [Channel.OnReturn]) for concurrent short-lived
//     operations through [Channel.Acquire]. By default [Channel.Acquire] and
//     [Connection.Channel] wait for an active epoch until ctx is canceled;
//     callers that need immediate load shedding use [Channel.FailFast] or
//     [Connection.FailFast] to receive [ErrNotConnected] without waiting.
//     Each [Lease] prevents graceful shutdown from closing the channel until
//     [Lease.Release] is called.
//   - [Session] supervises an exclusive [process.Runner] built per channel
//     epoch (for example a [Consumer]). Each reconnect opens a fresh
//     [*amqp.Channel] and runs a fresh runner instance after the previous epoch
//     has fully stopped.
//
// Channel-level exceptions reopen only the affected channel on the existing
// [*amqp.Connection]. Connection drops trigger a single shared reconnect on
// [Connection], after which all attached channels reopen on the new epoch.
package amqpprocess
