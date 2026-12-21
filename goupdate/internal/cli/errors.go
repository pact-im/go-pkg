package cli

import (
	"fmt"
	"strings"
)

// Standard process exit codes returned via ExitError.
const (
	ExitFailed = 1
	ExitUsage  = 2
)

// ExitError wraps an optional error with a specific process exit code.
type ExitError struct {
	Code int
	Err  error
}

// Error implements the [error] interface.
func (e ExitError) Error() string {
	if e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

// Unwrap returns the underlying error, if any.
func (e ExitError) Unwrap() error { return e.Err }

// UnexpectedArgsError is returned when a subcommand receives positional
// arguments it does not accept.
type UnexpectedArgsError struct {
	Command string
	Args    []string
}

// Error implements the [error] interface.
func (e *UnexpectedArgsError) Error() string {
	if e == nil {
		return "unexpected positional arguments"
	}
	return fmt.Sprintf("%s does not accept positional arguments: %s", e.Command, strings.Join(e.Args, " "))
}

// InvalidFlagError is returned when a parsed CLI flag value fails validation.
type InvalidFlagError struct {
	Flag   string
	Value  string
	Reason string
}

// Error implements the [error] interface.
func (e *InvalidFlagError) Error() string {
	if e == nil {
		return "invalid flag value"
	}
	if e.Reason != "" {
		return fmt.Sprintf("invalid %s %s (%s)", e.Flag, e.Value, e.Reason)
	}
	return fmt.Sprintf("invalid %s %s", e.Flag, e.Value)
}

var errTestsFailed *TestsFailedError

// TestsFailedError is returned when -fail-on-test is set and go test fails.
type TestsFailedError struct{}

// Error implements the [error] interface.
func (*TestsFailedError) Error() string {
	return "tests failed"
}
