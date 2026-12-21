package ui

import (
	"fmt"
	"strings"
)

// InvalidColorModeError is returned when a -color flag value is not recognized.
type InvalidColorModeError struct {
	Value string
}

// Error implements the [error] interface.
func (e *InvalidColorModeError) Error() string {
	if e == nil {
		return "invalid color mode"
	}
	return fmt.Sprintf("invalid color mode %q (expected auto, always, or never)", e.Value)
}

// InvalidFormatError is returned when an output format is not supported.
type InvalidFormatError struct {
	Value   string
	Allowed []Format
}

// Error implements the [error] interface.
func (e *InvalidFormatError) Error() string {
	if e == nil {
		return "invalid format"
	}
	if len(e.Allowed) == 0 {
		return fmt.Sprintf("unsupported format %q", e.Value)
	}
	names := make([]string, len(e.Allowed))
	for i, a := range e.Allowed {
		names[i] = string(a)
	}
	return fmt.Sprintf("invalid format %q (expected %s)", e.Value, strings.Join(names, ", "))
}
