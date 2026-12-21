package config

import (
	"encoding/json/v2"
	"errors"
	"fmt"
)

// DefaultFileName is the per-repository configuration file loaded from the
// repository root.
const DefaultFileName = "goship.json"

// DefaultWorkFileName is the multi-repository workspace configuration file
// (analogous to go.work).
const DefaultWorkFileName = "goship.work.json"

// DefaultCommitTemplate is the default Go text/template used for dependency
// update commit messages.
const DefaultCommitTemplate = `{{- if eq (len .Deps) 1 -}}
{{- with index .Deps 0 -}}chore: bump {{.Module}} to {{.Version}}{{- end -}}
{{- else -}}
chore: bump workspace dependencies
{{range .Deps}}
- {{.Module}}@{{.Version}}{{end}}
{{- end -}}`

// DefaultTagTemplate is the default Go text/template used for tag messages.
const DefaultTagTemplate = "Release {{.Module}} {{.Version}}"

// CheckMode controls API compatibility verification during plan and run.
type CheckMode string

const (
	// CheckOff disables apidiff compatibility checking (default).
	CheckOff CheckMode = "off"
	// CheckWarn reports semver compatibility violations as warnings.
	CheckWarn CheckMode = "warn"
	// CheckError fails planning when semver compatibility is violated.
	CheckError CheckMode = "error"
)

// ParseCheckMode validates a check mode string.
func ParseCheckMode(raw string) (CheckMode, error) {
	switch m := CheckMode(raw); m {
	case "", CheckOff:
		return CheckOff, nil
	case CheckWarn, CheckError:
		return m, nil
	default:
		return "", fmt.Errorf("invalid check mode %q (expected off, warn, or error)", raw)
	}
}

// Config holds per-repository configuration for goship (goship.json). The zero
// value uses defaults for all fields.
type Config struct {
	// VCS selects and configures the version control backend.
	VCS VCSConfig `json:"vcs,omitzero"`

	// Workspace selects and configures how Go modules are loaded.
	Workspace WorkspaceConfig `json:"workspace,omitzero"`

	// Tag controls whether modules in this repository are tagged (default true).
	// Set to false for consumer-only repositories that only receive go.mod/go.sum
	// dependency bumps.
	Tag *bool `json:"tag,omitzero"`

	// Check controls apidiff semver compatibility checks ("off", "warn", "error").
	Check CheckMode `json:"check,omitzero"`

	// Include restricts selection to modules matching at least one glob pattern
	// (matched against both module path and repo-relative directory).
	Include []string `json:"include,omitzero"`

	// Exclude skips modules matching any glob pattern (matched against both
	// module path and repo-relative directory).
	Exclude []string `json:"exclude,omitzero"`

	// ExcludeVersions skips any module that requires a dependency at one of
	// these exact versions (for example, fake integration-test versions).
	ExcludeVersions []string `json:"excludeVersions,omitzero"`

	// CommitTemplate is a Go text/template for dependency-bump commit messages.
	CommitTemplate string `json:"commitTemplate,omitzero"`

	// TagTemplate is a Go text/template for tag messages.
	TagTemplate string `json:"tagTemplate,omitzero"`

	// Remote optionally overrides the VCS’s default remote used by -push.
	// An empty value delegates to each VCS backend’s own default remote.
	Remote string `json:"remote,omitzero"`
}

// ShouldTag reports whether modules in this repository should be tagged (default true).
func (c Config) ShouldTag() bool {
	if c.Tag == nil {
		return true
	}
	return *c.Tag
}

// Parse strictly parses per-repository goship.json bytes using encoding/json/v2.
func Parse(data []byte) (Config, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg, json.RejectUnknownMembers(true)); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if _, err := ParseCheckMode(string(cfg.Check)); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if _, err := cfg.Workspace.Loader(); err != nil {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	return cfg, nil
}

// WorkFile holds multi-repository workspace configuration (goship.work.json),
// analogous to go.work. Each listed directory loads its own goship.json.
type WorkFile struct {
	// Use maps repository names to directories (relative to goship.work.json).
	Use map[string]string `json:"use"`

	// Check optionally sets the default apidiff compatibility check mode.
	Check CheckMode `json:"check,omitzero"`

	// CommitTemplate optionally sets the default commit message template.
	CommitTemplate string `json:"commitTemplate,omitzero"`

	// TagTemplate optionally sets the default tag message template.
	TagTemplate string `json:"tagTemplate,omitzero"`
}

// ParseWorkFile strictly parses goship.work.json bytes using encoding/json/v2.
func ParseWorkFile(data []byte) (WorkFile, error) {
	var wf WorkFile
	if err := json.Unmarshal(data, &wf, json.RejectUnknownMembers(true)); err != nil {
		return WorkFile{}, fmt.Errorf("parse work config: %w", err)
	}
	if _, err := ParseCheckMode(string(wf.Check)); err != nil {
		return WorkFile{}, fmt.Errorf("parse work config: %w", err)
	}
	if len(wf.Use) == 0 {
		return WorkFile{}, errors.New("parse work config: use must not be empty")
	}
	for name, dir := range wf.Use {
		if name == "" {
			return WorkFile{}, errors.New("parse work config: use key must not be empty")
		}
		if dir == "" {
			return WorkFile{}, fmt.Errorf("parse work config: use.%s must not be empty", name)
		}
	}
	return wf, nil
}
