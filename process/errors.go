package process

import "errors"

var (
	// ErrInvalidState reports that an operation is not allowed in the current
	// process, entry, or table state.
	ErrInvalidState = errors.New("process: invalid state")

	// ErrEarlyExit reports that a [Runner.Run] call returned nil without
	// invoking its callback.
	ErrEarlyExit = errors.New("process: runner returned without invoking callback")

	// ErrNotFound reports that no entry exists for the requested key.
	ErrNotFound = errors.New("process: entry not found")

	// ErrNotRunning reports that an entry exists but is not in [EntryRunning].
	ErrNotRunning = errors.New("process: entry not running")

	// ErrClosed reports that a [Table] is not currently running or is shutting
	// down.
	ErrClosed = errors.New("process: table closed")
)
