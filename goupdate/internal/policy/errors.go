package policy

import (
	"fmt"
	"strings"
)

// ValueKind identifies which policy option failed parsing.
type ValueKind string

// Supported policy option kinds.
const (
	ValueBumpLevel      ValueKind = "bump level"
	ValueBreakingAction ValueKind = "breaking policy"
	ValueBreakCriterion ValueKind = "break criterion"
)

// InvalidValueError is returned when a policy flag string is not recognized.
type InvalidValueError struct {
	Kind    ValueKind
	Value   string
	Allowed []string
}

// Error implements the [error] interface.
func (e *InvalidValueError) Error() string {
	if e == nil {
		return "invalid policy value"
	}
	if len(e.Allowed) == 0 {
		return fmt.Sprintf("invalid %s %q", e.Kind, e.Value)
	}
	return fmt.Sprintf("invalid %s %q (expected %s)", e.Kind, e.Value, strings.Join(e.Allowed, ", "))
}
