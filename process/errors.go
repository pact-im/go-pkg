package process

import "errors"

var (
	// ErrInvalidState reports that an operation is not allowed in the current
	// process state.
	ErrInvalidState = errors.New("process: invalid state")

	// ErrEarlyExit reports that a [Runner.Run] call returned nil without
	// invoking its callback.
	ErrEarlyExit = errors.New("process: runner returned without invoking callback")
)
