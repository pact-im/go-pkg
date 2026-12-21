// Package pgxtraces provides pgx v5 and pgxpool tracer instrumentation using
// [traces.Tracer].
//
// Construct a [Tracer] with [New] and assign it to [pgx.ConnConfig.Tracer] (or
// [pgxpool.Config.ConnConfig].Tracer, pairing with [Tracer.WithConnConfig] on
// pools). Query arguments are never recorded, SQL text is opt-in via
// [Tracer.WithQueryText], and [pgx.ErrNoRows] is not marked as an error by
// default.
package pgxtraces
