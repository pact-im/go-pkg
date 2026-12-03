package release

import (
	"context"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"

	"go.pact.im/x/goship/internal/apidiff"
	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

// ModuleChange summarizes VCS change state for a module since its latest tag.
type ModuleChange struct {
	LatestTag    string
	LatestVer    string
	Changed      bool
	ChangedFiles int
	APIDiff      *apidiff.ModuleDiff
}

// Snapshot is an immutable, I/O-free capture of repository state at a revision.
type Snapshot struct {
	VCS       string
	Workspace workspace.Info
	Revision  vcs.Revision
	Modules   []*modgraph.Module
	Tags      []string
	Changes   map[string]ModuleChange // keyed by module path
}

// SnapshotOptions configures VCS and workspace I/O for CollectSnapshot.
type SnapshotOptions struct {
	VCS       vcs.VCS
	Workspace workspace.Loader
	Rev       string
	Filter    modgraph.FilterOptions
	APIDiff   bool
}

// CollectSnapshot performs all read-only VCS and workspace I/O required to
// construct an immutable Snapshot.
func CollectSnapshot(ctx context.Context, opts SnapshotOptions) (*Snapshot, error) {
	rev, err := opts.VCS.ResolveRev(ctx, opts.Rev)
	if err != nil {
		return nil, err
	}
	wsRes, err := opts.Workspace.Load(ctx, opts.VCS, rev.ID)
	if err != nil {
		return nil, err
	}
	modules := wsRes.Modules
	tags, err := opts.VCS.Tags(ctx)
	if err != nil {
		return nil, err
	}

	// Filter early so excluded modules do not incur VCS diff or apidiff work.
	kept, _, err := modgraph.Filter(modules, opts.Filter)
	if err != nil {
		return nil, err
	}

	results := make([]ModuleChange, len(kept))
	errs := make([]error, len(kept))

	needDiff := false
	for i, m := range kept {
		lt, lv := version.LatestTag(tags, m.Path, m.Dir)
		results[i] = ModuleChange{
			LatestTag: lt,
			LatestVer: lv,
			Changed:   true,
		}
		if lt != "" {
			needDiff = true
		}
	}

	var allModDirs map[string]bool
	if needDiff {
		allModDirs, err = listModuleDirs(ctx, opts.VCS, rev.ID)
		if err != nil {
			return nil, err
		}
	}

	diffCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, min(max(runtime.GOMAXPROCS(0), 1), 8))
	var wg sync.WaitGroup
	for i, m := range kept {
		ch := results[i]
		if ch.LatestTag == "" {
			continue
		}
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-diffCtx.Done():
				return
			}
			files, err := opts.VCS.ChangedFiles(diffCtx, ch.LatestTag, rev.ID, m.Dir)
			if err != nil {
				errs[i] = err
				cancel()
				return
			}
			files = filterModuleFiles(m.Dir, files, allModDirs)
			ch.ChangedFiles = len(files)
			ch.Changed = ch.ChangedFiles > 0
			results[i] = ch
		})
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	changes := make(map[string]ModuleChange, len(kept))
	var diffReqs []apidiff.ModuleRequest
	for i, m := range kept {
		ch := results[i]
		changes[m.Path] = ch
		if opts.APIDiff && ch.LatestTag != "" && ch.Changed {
			diffReqs = append(diffReqs, apidiff.ModuleRequest{
				Path:   m.Path,
				Dir:    m.Dir,
				OldRev: ch.LatestTag,
			})
		}
	}

	if len(diffReqs) > 0 {
		wsDirs := transitiveWorkspaceDirs(kept, diffReqs)
		diffs, err := apidiff.CompareBatch(ctx, opts.VCS, rev.ID, diffReqs, wsDirs)
		if err != nil {
			return nil, err
		}
		for modPath, d := range diffs {
			ch := changes[modPath]
			ch.APIDiff = &d
			changes[modPath] = ch
		}
	}

	return &Snapshot{
		VCS:       opts.VCS.Name(),
		Workspace: wsRes.Info,
		Revision:  rev,
		Modules:   modules,
		Tags:      tags,
		Changes:   changes,
	}, nil
}

// InspectOptions configures repository module inspection (for list, graph, and diff).
type InspectOptions struct {
	VCS       vcs.VCS
	Workspace workspace.Loader
	Rev       string
	Filter    modgraph.FilterOptions
	APIDiff   bool
}

// ModuleStatus describes the current VCS and dependency state of a module.
type ModuleStatus struct {
	Path          string              `json:"path"`
	Dir           string              `json:"dir"`
	Layer         int                 `json:"layer"`
	LatestTag     string              `json:"latestTag,omitzero"`
	LatestVer     string              `json:"latestVersion,omitzero"`
	Changed       bool                `json:"changed"`
	ChangedFiles  int                 `json:"changedFiles,omitzero"`
	Deps          []string            `json:"deps,omitzero"`
	APIDiff       *apidiff.ModuleDiff `json:"apiDiff,omitzero"`
	SuggestedBump version.BumpKind    `json:"suggestedBump,omitzero"`
}

// SkippedInfo records a module excluded from inspection or release.
type SkippedInfo struct {
	Path   string `json:"path"`
	Dir    string `json:"dir"`
	Reason string `json:"reason"`
}

// Inspection holds the result of inspecting a repository’s Go modules.
type Inspection struct {
	VCS       string           `json:"vcs"`
	Workspace workspace.Info   `json:"workspace"`
	Revision  vcs.Revision     `json:"revision"`
	Layers    [][]ModuleStatus `json:"layers"`
	Skipped   []SkippedInfo    `json:"skipped,omitzero"`
}

// Inspect collects a Snapshot and delegates to the pure InspectSnapshot.
func Inspect(ctx context.Context, opts InspectOptions) (*Inspection, error) {
	snap, err := CollectSnapshot(ctx, SnapshotOptions(opts))
	if err != nil {
		return nil, err
	}
	return InspectSnapshot(snap, opts.Filter)
}

// InspectSnapshot is a pure function that filters snap.Modules, builds the
// layered dependency graph, and produces an Inspection.
func InspectSnapshot(snap *Snapshot, filter modgraph.FilterOptions) (*Inspection, error) {
	kept, skipped, err := modgraph.Filter(snap.Modules, filter)
	if err != nil {
		return nil, err
	}
	if len(kept) == 0 {
		return nil, modgraph.ErrNoModules
	}
	graph, err := modgraph.Build(kept)
	if err != nil {
		return nil, err
	}

	layers := make([][]ModuleStatus, len(graph.Layers()))
	for i, layer := range graph.Layers() {
		statuses := make([]ModuleStatus, len(layer))
		for j, m := range layer {
			ch := changeFor(snap, m)
			var deps []string
			for _, dep := range graph.DepsOf(m.Path) {
				deps = append(deps, dep.Path)
			}
			var suggested version.BumpKind
			if ch.APIDiff != nil {
				suggested = ch.APIDiff.SuggestedBump(ch.LatestVer)
			}
			statuses[j] = ModuleStatus{
				Path:          m.Path,
				Dir:           m.Dir,
				Layer:         i,
				LatestTag:     ch.LatestTag,
				LatestVer:     ch.LatestVer,
				Changed:       ch.Changed,
				ChangedFiles:  ch.ChangedFiles,
				Deps:          deps,
				APIDiff:       ch.APIDiff,
				SuggestedBump: suggested,
			}
		}
		layers[i] = statuses
	}

	return &Inspection{
		VCS:       snap.VCS,
		Workspace: snap.Workspace,
		Revision:  snap.Revision,
		Layers:    layers,
		Skipped:   toSkippedInfo(skipped),
	}, nil
}

func changeFor(snap *Snapshot, m *modgraph.Module) ModuleChange {
	if snap.Changes != nil {
		if ch, ok := snap.Changes[m.Path]; ok {
			return ch
		}
	}
	lt, lv := version.LatestTag(snap.Tags, m.Path, m.Dir)
	return ModuleChange{
		LatestTag: lt,
		LatestVer: lv,
		Changed:   lt == "",
	}
}

func listModuleDirs(ctx context.Context, v vcs.VCS, rev string) (map[string]bool, error) {
	entries, err := v.ListFiles(ctx, rev, "")
	if err != nil {
		return nil, err
	}
	dirs := make(map[string]bool)
	for _, entry := range entries {
		clean := path.Clean(strings.TrimPrefix(entry.Path, "./"))
		if path.Base(clean) == "go.mod" {
			dirs[path.Dir(clean)] = true
		}
	}
	return dirs, nil
}

// filterModuleFiles excludes changed files that reside inside a nested go.mod
// subtree below modDir, matching Go’s module boundary rules.
func filterModuleFiles(modDir string, files []string, allModDirs map[string]bool) []string {
	if len(files) == 0 || len(allModDirs) == 0 {
		return files
	}
	modDir = path.Clean(strings.TrimPrefix(modDir, "./"))
	if modDir == "" {
		modDir = "."
	}
	kept := make([]string, 0, len(files))
	for _, f := range files {
		clean := path.Clean(strings.TrimPrefix(f, "./"))
		if isInNestedModule(modDir, clean, allModDirs) {
			continue
		}
		kept = append(kept, f)
	}
	return kept
}

func isInNestedModule(modDir, filePath string, allModDirs map[string]bool) bool {
	for d := path.Dir(filePath); ; d = path.Dir(d) {
		if d == modDir {
			return false
		}
		if allModDirs[d] {
			return true
		}
		if d == "." || d == "/" {
			return false
		}
	}
}

func toSkippedInfo(skipped []modgraph.SkippedModule) []SkippedInfo {
	out := make([]SkippedInfo, len(skipped))
	for i, s := range skipped {
		out[i] = SkippedInfo{
			Path:   s.Module.Path,
			Dir:    s.Module.Dir,
			Reason: s.Reason,
		}
	}
	return out
}

// transitiveWorkspaceDirs returns the repo-relative directories of all modules
// in reqs plus their transitive intra-workspace dependencies in kept.
func transitiveWorkspaceDirs(kept []*modgraph.Module, reqs []apidiff.ModuleRequest) []string {
	graph, err := modgraph.Build(kept)
	if err != nil {
		dirs := make([]string, len(kept))
		for i, m := range kept {
			dirs[i] = m.Dir
		}
		return dirs
	}

	seen := make(map[string]bool)
	var dirs []string
	var visit func(modPath string)
	visit = func(modPath string) {
		if seen[modPath] {
			return
		}
		seen[modPath] = true
		if m, ok := graph.Module(modPath); ok {
			dirs = append(dirs, m.Dir)
		}
		for _, dep := range graph.DepsOf(modPath) {
			visit(dep.Path)
		}
	}
	for _, req := range reqs {
		visit(req.Path)
	}
	slices.Sort(dirs)
	return slices.Compact(dirs)
}
