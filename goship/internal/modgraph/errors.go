package modgraph

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNoModules is returned when loading or filtering yields zero modules.
var ErrNoModules = errors.New("no modules matched")

// DuplicateModuleError reports two modules declaring the same Go module path.
type DuplicateModuleError struct {
	Path string
}

// Error implements the error interface.
func (e *DuplicateModuleError) Error() string {
	return fmt.Sprintf("duplicate module path %q", e.Path)
}

// DuplicateDirError reports two modules occupying the same repository directory.
type DuplicateDirError struct {
	Loc    Loc
	First  string
	Second string
}

// Error implements the error interface.
func (e *DuplicateDirError) Error() string {
	return fmt.Sprintf("duplicate module directory %q (%s and %s)", e.Loc, e.First, e.Second)
}

// CycleError reports a circular dependency between workspace modules.
type CycleError struct {
	Path []string
}

// Error implements the error interface.
func (e *CycleError) Error() string {
	return "circular module dependency: " + strings.Join(e.Path, " -> ")
}

// AmbiguousTargetError reports an unqualified target matching modules across
// multiple repositories.
type AmbiguousTargetError struct {
	Target string
	Repos  []string
}

// Error implements the error interface.
func (e *AmbiguousTargetError) Error() string {
	return fmt.Sprintf(
		"ambiguous target %q matches modules in multiple repos (%s); qualify as repo:dir",
		e.Target, strings.Join(e.Repos, ", "),
	)
}

// TargetNotFoundError reports an explicit target that matched no eligible module.
type TargetNotFoundError struct {
	Target string
}

// Error implements the error interface.
func (e *TargetNotFoundError) Error() string {
	return fmt.Sprintf("target %q did not match any eligible module", e.Target)
}

// InvalidGlobError reports a malformed include or exclude glob pattern.
type InvalidGlobError struct {
	Pattern string
	Err     error
}

// Error implements the error interface.
func (e *InvalidGlobError) Error() string {
	return fmt.Sprintf("invalid glob pattern %q: %v", e.Pattern, e.Err)
}

// Unwrap returns the underlying pattern syntax error.
func (e *InvalidGlobError) Unwrap() error {
	return e.Err
}
