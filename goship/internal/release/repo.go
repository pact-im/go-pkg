package release

import (
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/workspace"
)

// RepoPolicy controls module selection and tagging for a single repository.
type RepoPolicy struct {
	// Tag controls whether modules in this repository are tagged. When false,
	// the repository acts as a consumer-only repository whose modules only
	// receive go.mod/go.sum dependency updates.
	Tag             bool
	Include         []string
	Exclude         []string
	ExcludeVersions []string
}

// Repo encapsulates a single VCS repository participating in inspection or release.
type Repo struct {
	Name      string
	VCS       vcs.VCS
	Workspace workspace.Loader
	Rev       string
	Remote    string
	Policy    RepoPolicy
}

// RepoInfo summarizes a repository’s resolved VCS, workspace, and revision.
type RepoInfo struct {
	Name      string         `json:"name,omitzero"`
	VCS       string         `json:"vcs"`
	Workspace workspace.Info `json:"workspace"`
	Revision  vcs.Revision   `json:"revision"`
	Tag       bool           `json:"tag"`
}

// RepoSnapshot captures immutable read-only repository state at a revision.
type RepoSnapshot struct {
	Info   RepoInfo
	Tags   []string
	Policy RepoPolicy
}
