package config

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"slices"
)

// DefaultFileName is the configuration file loaded from the repository root.
const DefaultFileName = "goship.json"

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

// RepoConfig configures a single repository inside an umbrella goship.json.
// Unset fields inherit from the repository’s own goship.json (if present) and
// then from the umbrella Config’s top-level defaults.
type RepoConfig struct {
	// Dir is the repository directory (relative to the umbrella config’s directory).
	Dir string `json:"dir,omitzero"`

	// VCS selects and configures the version control backend.
	VCS VCSConfig `json:"vcs,omitzero"`

	// Workspace selects and configures how Go modules are loaded.
	Workspace WorkspaceConfig `json:"workspace,omitzero"`

	// Tag controls whether modules in this repository are tagged (default true).
	// Set to false for consumer-only repositories that only receive go.mod/go.sum
	// dependency bumps.
	Tag *bool `json:"tag,omitzero"`

	// Include restricts selection to modules matching at least one glob pattern.
	Include []string `json:"include,omitzero"`

	// Exclude skips modules matching any glob pattern.
	Exclude []string `json:"exclude,omitzero"`

	// ExcludeVersions skips modules requiring any of these exact versions.
	ExcludeVersions []string `json:"excludeVersions,omitzero"`

	// Remote overrides the VCS’s default remote used by -push.
	Remote string `json:"remote,omitzero"`
}

// ShouldTag reports whether modules in this repository should be tagged (default true).
func (r RepoConfig) ShouldTag() bool {
	if r.Tag == nil {
		return true
	}
	return *r.Tag
}

// Config holds repository-level or umbrella multi-repository configuration for
// goship. The zero value uses defaults for all fields.
type Config struct {
	// Repos defines a multi-repository topology keyed by repository name.
	// When empty, goship operates on the single repository at -dir.
	Repos map[string]RepoConfig `json:"repos,omitzero"`

	// VCS selects and configures the version control backend.
	VCS VCSConfig `json:"vcs,omitzero"`

	// Workspace selects and configures how Go modules are loaded.
	Workspace WorkspaceConfig `json:"workspace,omitzero"`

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

// MergeRepo layers umbrella defaults, per-repo goship.json, and umbrella
// repos[name] overrides into an effective RepoConfig.
func MergeRepo(umbrella, repoLocal Config, override RepoConfig) RepoConfig {
	vcsCfg := umbrella.VCS
	if !repoLocal.VCS.IsZero() {
		vcsCfg = repoLocal.VCS
	}
	if !override.VCS.IsZero() {
		vcsCfg = override.VCS
	}

	wsCfg := umbrella.Workspace
	if !repoLocal.Workspace.IsZero() {
		wsCfg = repoLocal.Workspace
	}
	if !override.Workspace.IsZero() {
		wsCfg = override.Workspace
	}

	return RepoConfig{
		Dir:             override.Dir,
		VCS:             vcsCfg,
		Workspace:       wsCfg,
		Tag:             override.Tag,
		Include:         slices.Concat(umbrella.Include, repoLocal.Include, override.Include),
		Exclude:         slices.Concat(umbrella.Exclude, repoLocal.Exclude, override.Exclude),
		ExcludeVersions: slices.Concat(umbrella.ExcludeVersions, repoLocal.ExcludeVersions, override.ExcludeVersions),
		Remote:          cmp.Or(override.Remote, repoLocal.Remote, umbrella.Remote),
	}
}

// Parse strictly parses JSON configuration bytes using encoding/json/v2.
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
	for name, rc := range cfg.Repos {
		if name == "" {
			return Config{}, fmt.Errorf("parse config: repos key must not be empty")
		}
		if rc.Dir == "" {
			return Config{}, fmt.Errorf("parse config: repos.%s.dir must not be empty", name)
		}
		if _, err := rc.Workspace.Loader(); err != nil {
			return Config{}, fmt.Errorf("parse config: repos.%s: %w", name, err)
		}
	}
	return cfg, nil
}
