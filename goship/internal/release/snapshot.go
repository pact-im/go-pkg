package release

import (
	"context"
	"fmt"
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
	GoModChanged bool
	APIDiff      *apidiff.ModuleDiff
}

// Snapshot is an immutable, I/O-free capture of state across 1..N repositories.
type Snapshot struct {
	Repos   []RepoSnapshot
	Modules []*modgraph.Module
	Changes map[string]ModuleChange // keyed by module path
}

func (s *Snapshot) repoByName(name string) RepoSnapshot {
	for _, r := range s.Repos {
		if r.Info.Name == name {
			return r
		}
	}
	return RepoSnapshot{}
}

// SnapshotOptions configures VCS and workspace I/O for CollectSnapshot.
type SnapshotOptions struct {
	Repos   []Repo
	Targets []string
	APIDiff bool
}

// CollectSnapshot performs all read-only VCS and workspace I/O across all
// repositories to construct an immutable Snapshot.
func CollectSnapshot(ctx context.Context, opts SnapshotOptions) (*Snapshot, error) {
	if len(opts.Repos) == 0 {
		return nil, modgraph.ErrNoModules
	}

	repoSnaps := make([]RepoSnapshot, len(opts.Repos))
	repoByName := make(map[string]Repo, len(opts.Repos))
	var allModules []*modgraph.Module

	for i, r := range opts.Repos {
		if _, dup := repoByName[r.Name]; dup {
			return nil, &DuplicateRepoError{Name: r.Name}
		}
		repoByName[r.Name] = r

		rev, err := r.VCS.ResolveRev(ctx, r.Rev)
		if err != nil {
			return nil, fmt.Errorf("resolve revision for %s: %w", repoLabel(r.Name), err)
		}
		wsRes, err := r.Workspace.Load(ctx, r.VCS, rev.ID)
		if err != nil {
			return nil, fmt.Errorf("load workspace for %s: %w", repoLabel(r.Name), err)
		}
		tags, err := r.VCS.Tags(ctx)
		if err != nil {
			return nil, fmt.Errorf("list tags for %s: %w", repoLabel(r.Name), err)
		}

		for _, m := range wsRes.Modules {
			m.Repo = r.Name
			allModules = append(allModules, m)
		}
		repoSnaps[i] = RepoSnapshot{
			Info: RepoInfo{
				Name:      r.Name,
				VCS:       r.VCS.Name(),
				Workspace: wsRes.Info,
				Revision:  rev,
				Tag:       r.Policy.Tag,
			},
			Tags:   tags,
			Policy: r.Policy,
		}
	}

	snap := &Snapshot{
		Repos:   repoSnaps,
		Modules: allModules,
	}

	// Filter early so excluded and consumer-only modules do not incur VCS diff or apidiff work.
	filtered, err := filterModulesByPolicy(snap, opts.Targets)
	if err != nil {
		return nil, err
	}
	kept := filtered.kept

	results := make([]ModuleChange, len(kept))
	errs := make([]error, len(kept))

	needDiffRepos := make(map[string]bool)
	for i, m := range kept {
		rs := snap.repoByName(m.Repo)
		lt, lv := version.LatestTag(rs.Tags, m.Path, m.Dir)
		results[i] = ModuleChange{
			LatestTag:    lt,
			LatestVer:    lv,
			Changed:      true,
			GoModChanged: lt == "",
		}
		if lt != "" {
			needDiffRepos[m.Repo] = true
		}
	}

	allModDirsByRepo := make(map[string]map[string]bool, len(needDiffRepos))
	for repoName := range needDiffRepos {
		r := repoByName[repoName]
		rs := snap.repoByName(repoName)
		dirs, err := listModuleDirs(ctx, r.VCS, rs.Info.Revision.ID)
		if err != nil {
			return nil, err
		}
		allModDirsByRepo[repoName] = dirs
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
		r := repoByName[m.Repo]
		rs := snap.repoByName(m.Repo)
		allModDirs := allModDirsByRepo[m.Repo]
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-diffCtx.Done():
				return
			}
			files, err := r.VCS.ChangedFiles(diffCtx, ch.LatestTag, rs.Info.Revision.ID, m.Dir)
			if err != nil {
				errs[i] = err
				cancel()
				return
			}
			files = filterModuleFiles(m.Dir, files, allModDirs)
			ch.ChangedFiles = len(files)
			ch.Changed = ch.ChangedFiles > 0
			ch.GoModChanged = hasChangedFile(files, joinModulePath(m.Dir, workspace.GoModFile))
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
				Repo:   m.Repo,
				Path:   m.Path,
				Dir:    m.Dir,
				OldRev: ch.LatestTag,
			})
		}
	}

	if len(diffReqs) > 0 {
		wsByRepo := transitiveWorkspaceDirsByRepo(allModules, diffReqs)
		repoSources := make(map[string]apidiff.RepoSource, len(opts.Repos))
		for _, rs := range repoSnaps {
			repoSources[rs.Info.Name] = apidiff.RepoSource{
				VCS:    repoByName[rs.Info.Name].VCS,
				NewRev: rs.Info.Revision.ID,
			}
		}
		diffs, err := apidiff.CompareRepos(ctx, repoSources, diffReqs, wsByRepo)
		if err != nil {
			return nil, err
		}
		for modPath, d := range diffs {
			ch := changes[modPath]
			ch.APIDiff = &d
			changes[modPath] = ch
		}
	}

	snap.Changes = changes
	return snap, nil
}

type policyFilterResult struct {
	kept     []*modgraph.Module
	excluded []*modgraph.Module
	skipped  []SkippedInfo
}

// filterModulesByPolicy applies each repository's RepoPolicy and global targets
// to snap.Modules, partitioning them into release candidates and skipped modules.
func filterModulesByPolicy(snap *Snapshot, targets []string) (policyFilterResult, error) {
	for _, t := range targets {
		if err := modgraph.CheckAmbiguousTarget(snap.Modules, t); err != nil {
			return policyFilterResult{}, err
		}
	}

	var preTarget []*modgraph.Module
	var excluded []*modgraph.Module
	var skippedInfo []SkippedInfo

	for _, rs := range snap.Repos {
		var repoMods []*modgraph.Module
		for _, m := range snap.Modules {
			if m.Repo == rs.Info.Name {
				repoMods = append(repoMods, m)
			}
		}
		if !rs.Info.Tag {
			for _, m := range repoMods {
				excluded = append(excluded, m)
				skippedInfo = append(skippedInfo, SkippedInfo{
					Repo:   m.Repo,
					Path:   m.Path,
					Dir:    m.Dir,
					Reason: SkipReason{Type: SkipConsumerOnly},
				})
			}
			continue
		}
		k, s, err := modgraph.Filter(repoMods, modgraph.FilterOptions{
			Include:         rs.Policy.Include,
			Exclude:         rs.Policy.Exclude,
			ExcludeVersions: rs.Policy.ExcludeVersions,
		})
		if err != nil {
			return policyFilterResult{}, err
		}
		preTarget = append(preTarget, k...)
		for _, sm := range s {
			excluded = append(excluded, sm.Module)
			skippedInfo = append(skippedInfo, SkippedInfo{
				Repo:   sm.Module.Repo,
				Path:   sm.Module.Path,
				Dir:    sm.Module.Dir,
				Reason: skipReasonFromModgraph(sm.Reason),
			})
		}
	}

	if len(targets) == 0 {
		return policyFilterResult{
			kept:     preTarget,
			excluded: excluded,
			skipped:  skippedInfo,
		}, nil
	}

	k, s, err := modgraph.Filter(preTarget, modgraph.FilterOptions{
		Targets: targets,
	})
	if err != nil {
		return policyFilterResult{}, err
	}
	for _, sm := range s {
		excluded = append(excluded, sm.Module)
		skippedInfo = append(skippedInfo, SkippedInfo{
			Repo:   sm.Module.Repo,
			Path:   sm.Module.Path,
			Dir:    sm.Module.Dir,
			Reason: skipReasonFromModgraph(sm.Reason),
		})
	}
	return policyFilterResult{
		kept:     k,
		excluded: excluded,
		skipped:  skippedInfo,
	}, nil
}

// InspectOptions configures repository module inspection (for list, graph, and diff).
type InspectOptions struct {
	Repos   []Repo
	Targets []string
	APIDiff bool
}

// ModuleStatus describes the current VCS and dependency state of a module.
type ModuleStatus struct {
	Repo          string              `json:"repo,omitzero"`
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

// Inspection holds the result of inspecting 1..N repositories' Go modules.
type Inspection struct {
	Repos   []RepoInfo       `json:"repos"`
	Layers  [][]ModuleStatus `json:"layers"`
	Skipped []SkippedInfo    `json:"skipped,omitzero"`
}

// Inspect collects a Snapshot and delegates to the pure InspectSnapshot.
func Inspect(ctx context.Context, opts InspectOptions) (*Inspection, error) {
	snap, err := CollectSnapshot(ctx, SnapshotOptions(opts))
	if err != nil {
		return nil, err
	}
	return InspectSnapshot(snap, opts.Targets)
}

// InspectSnapshot is a pure function that filters snap.Modules, builds the
// layered dependency graph, and produces an Inspection.
func InspectSnapshot(snap *Snapshot, targets []string) (*Inspection, error) {
	filtered, err := filterModulesByPolicy(snap, targets)
	if err != nil {
		return nil, err
	}
	if len(filtered.kept) == 0 {
		return nil, modgraph.ErrNoModules
	}
	graph, err := modgraph.Build(filtered.kept)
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
				Repo:          m.Repo,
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

	repos := make([]RepoInfo, len(snap.Repos))
	for i, rs := range snap.Repos {
		repos[i] = rs.Info
	}
	return &Inspection{
		Repos:   repos,
		Layers:  layers,
		Skipped: filtered.skipped,
	}, nil
}

func changeFor(snap *Snapshot, m *modgraph.Module) ModuleChange {
	if snap.Changes != nil {
		if ch, ok := snap.Changes[m.Path]; ok {
			return ch
		}
	}
	rs := snap.repoByName(m.Repo)
	lt, lv := version.LatestTag(rs.Tags, m.Path, m.Dir)
	return ModuleChange{
		LatestTag:    lt,
		LatestVer:    lv,
		Changed:      lt == "",
		GoModChanged: lt == "",
	}
}

func hasChangedFile(files []string, want string) bool {
	want = path.Clean(strings.TrimPrefix(want, "./"))
	for _, f := range files {
		if path.Clean(strings.TrimPrefix(f, "./")) == want {
			return true
		}
	}
	return false
}

func listModuleDirs(ctx context.Context, v vcs.VCS, rev string) (map[string]bool, error) {
	entries, err := v.ListFiles(ctx, rev, "")
	if err != nil {
		return nil, err
	}
	dirs := make(map[string]bool)
	for _, entry := range entries {
		clean := path.Clean(strings.TrimPrefix(entry.Path, "./"))
		if path.Base(clean) == workspace.GoModFile {
			dirs[path.Dir(clean)] = true
		}
	}
	return dirs, nil
}

// filterModuleFiles excludes changed files that reside inside a nested go.mod
// subtree below modDir, matching Go's module boundary rules.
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

// transitiveWorkspaceDirsByRepo returns the repo-grouped directories of all
// modules in reqs plus their transitive intra-workspace dependencies.
func transitiveWorkspaceDirsByRepo(allMods []*modgraph.Module, reqs []apidiff.ModuleRequest) map[string][]string {
	byPath := make(map[string]*modgraph.Module, len(allMods))
	for _, m := range allMods {
		byPath[m.Path] = m
	}

	visited := make(map[string]bool, len(reqs))
	queue := make([]string, 0, len(reqs))
	for _, r := range reqs {
		if !visited[r.Path] {
			visited[r.Path] = true
			queue = append(queue, r.Path)
		}
	}

	dirsByRepo := make(map[string][]string)
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		m, ok := byPath[p]
		if !ok {
			continue
		}
		dirsByRepo[m.Repo] = append(dirsByRepo[m.Repo], m.Dir)
		for _, dep := range m.Requires {
			if _, inWS := byPath[dep.Path]; inWS && !visited[dep.Path] {
				visited[dep.Path] = true
				queue = append(queue, dep.Path)
			}
		}
	}
	for repo, dirs := range dirsByRepo {
		slices.Sort(dirs)
		dirsByRepo[repo] = slices.Compact(dirs)
	}
	return dirsByRepo
}

func repoLabel(name string) string {
	if name == "" {
		return "repository"
	}
	return fmt.Sprintf("repository %q", name)
}
