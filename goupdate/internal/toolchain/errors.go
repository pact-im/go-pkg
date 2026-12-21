package toolchain

import (
	"fmt"
	"strings"
)

// CommandError is returned when invoking a go toolchain subprocess fails.
type CommandError struct {
	Dir    string
	Args   []string
	Stderr string
	Err    error
}

// Error implements the [error] interface.
func (e *CommandError) Error() string {
	if e == nil {
		return "go command failed"
	}
	cmd := "go"
	if len(e.Args) > 0 {
		cmd += " " + strings.Join(e.Args, " ")
	}
	var b strings.Builder
	b.WriteString(cmd)
	if e.Err != nil {
		fmt.Fprintf(&b, ": %v", e.Err)
	}
	if e.Stderr != "" {
		b.WriteString(": ")
		b.WriteString(e.Stderr)
	}
	return b.String()
}

// Unwrap returns the underlying execution error.
func (e *CommandError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
