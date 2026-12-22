package release

import (
	"fmt"
	"strings"

	"go.pact.im/x/goship/internal/apidiff"
)

// DuplicateRepoError reports two repositories configured with the same name.
type DuplicateRepoError struct {
	Name string
}

// Error implements the error interface.
func (e *DuplicateRepoError) Error() string {
	return fmt.Sprintf("duplicate repository name %q", e.Name)
}

// TagExistsError reports that a planned release tag already exists in the VCS
// and SkipExisting was not enabled.
type TagExistsError struct {
	Module string
	Tag    string
}

// Error implements the error interface.
func (e *TagExistsError) Error() string {
	return fmt.Sprintf("tag %q already exists for module %s", e.Tag, e.Module)
}

// CompatibilityError reports one or more semantic version compatibility
// violations when CheckError mode is enabled.
type CompatibilityError struct {
	Module string
	Issues []apidiff.CompatibilityIssue
}

// Error implements the error interface.
func (e *CompatibilityError) Error() string {
	if len(e.Issues) == 0 {
		return "compatibility check failed for " + e.Module
	}
	return fmt.Sprintf("compatibility check failed for %s: %s", e.Module, e.Issues[0])
}

// MajorBumpRequiredError reports that automatic bumping detected breaking API
// changes requiring a new major version path (for example /v2).
type MajorBumpRequiredError struct {
	Module string
	From   string
	Err    error
}

// Error implements the error interface.
func (e *MajorBumpRequiredError) Error() string {
	return fmt.Sprintf(
		"module %s has incompatible API changes since %s requiring a major bump (create a /vN module or pass an explicit override): %v",
		e.Module, e.From, e.Err,
	)
}

// Unwrap returns the underlying version resolution error.
func (e *MajorBumpRequiredError) Unwrap() error {
	return e.Err
}

// MissingRepoBackendError reports that Execute did not receive a VCS backend
// for a repository referenced by the Plan.
type MissingRepoBackendError struct {
	Repo string
}

// Error implements the error interface.
func (e *MissingRepoBackendError) Error() string {
	return "missing VCS backend for " + repoLabel(e.Repo)
}

// RepoPushFailure records a push failure for a single repository.
type RepoPushFailure struct {
	Repo     string
	PushHint string
	Err      error
}

// Error implements the error interface.
func (f RepoPushFailure) Error() string {
	return fmt.Sprintf("%s: %v (hint: %s)", repoLabel(f.Repo), f.Err, f.PushHint)
}

// Unwrap returns the underlying VCS push error.
func (f RepoPushFailure) Unwrap() error {
	return f.Err
}

// PushError aggregates push failures across one or more repositories.
type PushError struct {
	Failures []RepoPushFailure
}

// Error implements the error interface.
func (e *PushError) Error() string {
	lines := make([]string, len(e.Failures))
	for i, f := range e.Failures {
		lines[i] = f.Error()
	}
	return "push failed:\n  " + strings.Join(lines, "\n  ")
}

// Unwrap returns the underlying per-repository errors.
func (e *PushError) Unwrap() []error {
	errs := make([]error, len(e.Failures))
	for i, f := range e.Failures {
		errs[i] = f.Err
	}
	return errs
}
