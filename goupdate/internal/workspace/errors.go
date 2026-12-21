package workspace

import "fmt"

// SpecErrorCode classifies why a workspace [Spec] is invalid.
type SpecErrorCode string

// Supported workspace specification error codes.
const (
	SpecUnexpectedArg  SpecErrorCode = "unexpected_arg"
	SpecEmptyWorkFile  SpecErrorCode = "empty_work_file"
	SpecMissingModules SpecErrorCode = "missing_modules"
	SpecEmptyModuleDir SpecErrorCode = "empty_module_dir"
	SpecInvalidMode    SpecErrorCode = "invalid_mode"
)

// SpecError is returned when a workspace specification string or [Spec] mode
// is invalid.
type SpecError struct {
	Raw  string
	Mode Mode
	Code SpecErrorCode
}

// Error implements the [error] interface.
func (e *SpecError) Error() string {
	if e == nil {
		return "invalid workspace specification"
	}
	switch e.Code {
	case SpecUnexpectedArg:
		return fmt.Sprintf("workspace mode %q does not accept an argument", e.Mode)
	case SpecEmptyWorkFile:
		return fmt.Sprintf("workspace mode %q requires a non-empty file path after ':'", e.Mode)
	case SpecMissingModules:
		return fmt.Sprintf("workspace mode %q requires comma-separated module dirs (e.g. modules:a,b)", e.Mode)
	case SpecEmptyModuleDir:
		return fmt.Sprintf("workspace mode %q contains an empty directory entry", e.Mode)
	default:
		if e.Raw != "" {
			return fmt.Sprintf("invalid workspace %q (expected auto, walk, work[:file], or modules:dir,...)", e.Raw)
		}
		return fmt.Sprintf("unsupported workspace mode %q", e.Mode)
	}
}

// NoModulesError is returned when workspace discovery finds no Go modules.
type NoModulesError struct {
	Dir string
}

// Error implements the [error] interface.
func (e *NoModulesError) Error() string {
	if e == nil || e.Dir == "" {
		return "no Go modules found in workspace"
	}
	return fmt.Sprintf("no %s or %s found from %s", DefaultWorkFile, GoModFile, e.Dir)
}

// MissingModuleDirectiveError is returned when a go.mod file omits its module
// directive.
type MissingModuleDirectiveError struct {
	Path string
}

// Error implements the [error] interface.
func (e *MissingModuleDirectiveError) Error() string {
	if e == nil || e.Path == "" {
		return "missing module directive"
	}
	return e.Path + ": missing module directive"
}
