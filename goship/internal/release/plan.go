package release

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"text/template"

	"golang.org/x/mod/semver"

	"go.pact.im/x/goship/internal/apidiff"
	"go.pact.im/x/goship/internal/config"
	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/version"
)

// PlanOptions configures release planning across 1..N repositories.
type PlanOptions struct {
	Repos          []Repo
	Targets        []string
	Spec           version.Spec
	Overrides      map[string]version.Spec
	ChangedOnly    bool
	WithDependents bool
	SkipExisting   bool
	Check          config.CheckMode
	CommitTemplate string
	TagTemplate    string
}

// PlanSpec holds all pure parameters needed to compute a Plan from a Snapshot.
type PlanSpec struct {
	Targets        []string
	Spec           version.Spec
	Overrides      map[string]version.Spec
	ChangedOnly    bool
	WithDependents bool
	SkipExisting   bool
	Check          config.CheckMode
	CommitTemplate string
	TagTemplate    string
}

// Plan is the immutable, validated release execution plan.
type Plan struct {
	Repos        []RepoInfo    `json:"repos"`
	Ops          []Op          `json:"ops"`
	PushOrder    []string      `json:"pushOrder,omitzero"`
	Skipped      []SkippedInfo `json:"skipped,omitzero"`
	Diagnostics  []Diagnostic  `json:"diagnostics,omitzero"`
	TotalModules int           `json:"totalModules"`
	TotalLayers  int           `json:"totalLayers"`
	TotalCommits int           `json:"totalCommits"`
	TotalTags    int           `json:"totalTags"`
}

// DepBump describes a single dependency version bump included in a commit.
type DepBump struct {
	Module  string
	Version string
	Tag     string
}

// CommitTemplateData is passed to CommitTemplate when rendering commit messages.
type CommitTemplateData struct {
	Repo        string
	Layer       int
	Modules     []string
	Deps        []DepBump
	UpdatedDeps []string
	Revision    vcs.Revision
	VCS         string
}

// TagTemplateData is passed to TagTemplate when rendering tag messages.
type TagTemplateData struct {
	Repo            string
	Module          string
	Dir             string
	Version         string
	Tag             string
	PreviousVersion string
	PreviousTag     string
	Revision        vcs.Revision
	VCS             string
	APIDiff         *apidiff.ModuleDiff
}

// BuildPlan collects a Snapshot and delegates to the pure PlanFromSnapshot.
func BuildPlan(ctx context.Context, opts PlanOptions) (*Plan, error) {
	needAPIDiff := opts.Spec.Bump == version.BumpAuto ||
		hasAutoOverride(opts.Overrides) ||
		opts.Check == config.CheckWarn ||
		opts.Check == config.CheckError
	snap, err := CollectSnapshot(ctx, SnapshotOptions{
		Repos:   opts.Repos,
		Targets: opts.Targets,
		APIDiff: needAPIDiff,
	})
	if err != nil {
		return nil, err
	}
	return PlanFromSnapshot(snap, PlanSpec{
		Targets:        opts.Targets,
		Spec:           opts.Spec,
		Overrides:      opts.Overrides,
		ChangedOnly:    opts.ChangedOnly,
		WithDependents: opts.WithDependents,
		SkipExisting:   opts.SkipExisting,
		Check:          opts.Check,
		CommitTemplate: opts.CommitTemplate,
		TagTemplate:    opts.TagTemplate,
	})
}

// PlanFromSnapshot is a pure function that validates all preconditions and
// builds a flat, ordered Plan of Operations from snap without performing I/O.
func PlanFromSnapshot(snap *Snapshot, opts PlanSpec) (*Plan, error) {
	commitTmpl, tagTmpl, err := parseTemplates(opts.CommitTemplate, opts.TagTemplate)
	if err != nil {
		return nil, err
	}

	for key := range opts.Overrides {
		if err := modgraph.CheckAmbiguousTarget(snap.Modules, key); err != nil {
			return nil, err
		}
	}

	filtered, err := filterModulesByPolicy(snap, opts.Targets)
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

	skippedInfo := filtered.skipped

	if opts.ChangedOnly {
		graph, skippedInfo, err = filterChanged(snap, graph, opts.WithDependents, skippedInfo)
		if err != nil {
			return nil, err
		}
	}

	existingTagsByRepo := make(map[string]map[string]bool, len(snap.Repos))
	for _, rs := range snap.Repos {
		set := make(map[string]bool, len(rs.Tags))
		for _, t := range rs.Tags {
			set[t] = true
		}
		existingTagsByRepo[rs.Info.Name] = set
	}

	resolvedVer := make(map[string]string, len(graph.Modules()))
	resolvedTag := make(map[string]string, len(graph.Modules()))
	modCompatIssues := make(map[string][]apidiff.CompatibilityIssue)
	selectedAfterTags := make(map[string]bool, len(graph.Modules()))
	skippedAnyExisting := false

	for _, m := range graph.Modules() {
		ch := changeFor(snap, m)
		modSpec := version.ResolveSpec(m.Path, m.Repo, m.Dir, opts.Spec, opts.Overrides)
		autoMajor := false
		if modSpec.Bump == version.BumpAuto {
			switch {
			case ch.LatestVer != "" && semver.Prerelease(ch.LatestVer) != "":
				if modSpec.Prerelease != "" {
					modSpec.Bump = version.BumpPre
				} else {
					modSpec.Bump = version.BumpRelease
				}
			case ch.APIDiff != nil:
				modSpec.Bump = ch.APIDiff.SuggestedBump(ch.LatestVer)
				autoMajor = modSpec.Bump == version.BumpMajor && ch.LatestVer != ""
			default:
				modSpec.Bump = version.BumpPatch
			}
		}
		ver, err := version.Resolve(m.Path, m.Repo, m.Dir, ch.LatestVer, modSpec, nil)
		if err != nil {
			if autoMajor {
				return nil, &MajorBumpRequiredError{
					Module: m.Path,
					From:   ch.LatestVer,
					Err:    err,
				}
			}
			return nil, err
		}
		tag := version.TagFor(m.Path, m.Dir, ver)
		if existingTagsByRepo[m.Repo][tag] {
			if !opts.SkipExisting {
				return nil, &TagExistsError{Module: m.Path, Tag: tag}
			}
			skippedAnyExisting = true
			skippedInfo = append(skippedInfo, SkippedInfo{
				Repo: m.Repo,
				Path: m.Path,
				Dir:  m.Dir,
				Reason: SkipReason{
					Type:      SkipTagExists,
					TagExists: TagExistsSkip{Tag: tag},
				},
			})
			continue
		}
		if ch.APIDiff != nil && (opts.Check == config.CheckWarn || opts.Check == config.CheckError) {
			if issues := ch.APIDiff.CheckCompatibility(ch.LatestVer, ver); len(issues) > 0 {
				if opts.Check == config.CheckError {
					return nil, &CompatibilityError{Module: m.Path, Issues: issues}
				}
				modCompatIssues[m.Path] = issues
			}
		}
		resolvedVer[m.Path] = ver
		resolvedTag[m.Path] = tag
		selectedAfterTags[m.Path] = true
	}

	if skippedAnyExisting {
		graph, err = graph.Subgraph(selectedAfterTags)
		if err != nil {
			return nil, err
		}
		if len(graph.Modules()) == 0 {
			return nil, modgraph.ErrNoModules
		}
	}

	// Precompute per-layer DepUpdates (direct + transitive deps) and Consumer
	// DepUpdates so needChecksum knows every released module whose checksums
	// must be computed.
	layerUpdates := make([]map[string][]DepUpdate, len(graph.Layers()))
	needChecksum := make(map[string]bool)
	for layerIdx, layer := range graph.Layers() {
		if layerIdx == 0 {
			continue
		}
		updatesByRepo := make(map[string][]DepUpdate)
		for _, m := range layer {
			var deps []string
			for _, dep := range graph.DepsOf(m.Path) {
				deps = append(deps, dep.Path)
			}
			if len(deps) == 0 {
				continue
			}
			transitive := computeTransitiveDeps(m, deps, graph)
			for _, d := range deps {
				needChecksum[d] = true
			}
			for _, d := range transitive {
				needChecksum[d] = true
			}
			updatesByRepo[m.Repo] = append(updatesByRepo[m.Repo], DepUpdate{
				Path:           m.Path,
				Dir:            m.Dir,
				Deps:           deps,
				TransitiveDeps: transitive,
			})
		}
		layerUpdates[layerIdx] = updatesByRepo
	}

	consumersByRepo := collectConsumersByRepo(filtered.excluded, graph, selectedAfterTags)
	for _, updates := range consumersByRepo {
		for _, u := range updates {
			for _, dep := range u.Deps {
				needChecksum[dep] = true
			}
			for _, dep := range u.TransitiveDeps {
				needChecksum[dep] = true
			}
		}
	}

	repos := make([]RepoInfo, len(snap.Repos))
	for i, rs := range snap.Repos {
		repos[i] = rs.Info
	}

	plan := &Plan{
		Repos:       repos,
		Skipped:     skippedInfo,
		TotalLayers: len(graph.Layers()),
	}

	repoEarliestLayer := make(map[string]int)
	recordRepoLayer := func(repoName string, layer int) {
		if prev, ok := repoEarliestLayer[repoName]; !ok || layer < prev {
			repoEarliestLayer[repoName] = layer
		}
	}

	// Track upstream go.mod changes (propagated transitively across layers) so
	// modules bumping affected dependencies receive a ModTidyDiagnostic.
	goModEffectiveChanged := make(map[string]bool, len(graph.Modules()))

	// Emit OpCommit (per repo) and OpTag operations for each release layer.
	for layerIdx, layer := range graph.Layers() {
		if layerIdx > 0 {
			updatesByRepo := layerUpdates[layerIdx]
			for _, repoName := range slices.Sorted(maps.Keys(updatesByRepo)) {
				updates := updatesByRepo[repoName]
				msg, err := renderCommitMessage(commitTmpl, snap, repoName, layerIdx, updates, resolvedVer, resolvedTag)
				if err != nil {
					return nil, err
				}
				plan.Ops = append(plan.Ops, Op{
					Type: OpCommit,
					Commit: CommitOp{
						Layer:   layerIdx,
						Repo:    repoName,
						Message: msg,
						Updates: updates,
					},
				})
				plan.TotalCommits++
				recordRepoLayer(repoName, layerIdx)
			}
		}

		for _, m := range layer {
			ch := changeFor(snap, m)
			rs := snap.repoByName(m.Repo)
			var deps []string
			var changedModDeps []string
			for _, dep := range graph.DepsOf(m.Path) {
				deps = append(deps, dep.Path)
				if goModEffectiveChanged[dep.Path] {
					changedModDeps = append(changedModDeps, dep.Path)
				}
			}
			if len(changedModDeps) > 0 {
				goModEffectiveChanged[m.Path] = true
				plan.Diagnostics = append(plan.Diagnostics, Diagnostic{
					Type: DiagnosticModTidy,
					ModTidy: ModTidyDiagnostic{
						Repo:        m.Repo,
						Module:      m.Path,
						Dir:         m.Dir,
						ChangedDeps: changedModDeps,
					},
				})
			} else if ch.GoModChanged {
				goModEffectiveChanged[m.Path] = true
			}

			tagMsg, err := renderTemplate(tagTmpl, TagTemplateData{
				Repo:            m.Repo,
				Module:          m.Path,
				Dir:             m.Dir,
				Version:         resolvedVer[m.Path],
				Tag:             resolvedTag[m.Path],
				PreviousVersion: ch.LatestVer,
				PreviousTag:     ch.LatestTag,
				Revision:        rs.Info.Revision,
				VCS:             rs.Info.VCS,
				APIDiff:         ch.APIDiff,
			})
			if err != nil {
				return nil, fmt.Errorf("render tag template for %s: %w", m.Path, err)
			}
			for _, issue := range modCompatIssues[m.Path] {
				plan.Diagnostics = append(plan.Diagnostics, Diagnostic{
					Type: DiagnosticAPICompatibility,
					APICompatibility: APICompatibilityDiagnostic{
						Repo:         m.Repo,
						Module:       m.Path,
						Dir:          m.Dir,
						Kind:         issue.Kind,
						From:         issue.From,
						To:           issue.To,
						RequiredBump: issue.RequiredBump,
					},
				})
			}
			mp := ModulePlan{
				Repo:            m.Repo,
				Path:            m.Path,
				Dir:             m.Dir,
				PreviousTag:     ch.LatestTag,
				PreviousVersion: ch.LatestVer,
				TargetVersion:   resolvedVer[m.Path],
				Tag:             resolvedTag[m.Path],
				TagMessage:      tagMsg,
				Deps:            deps,
				Changed:         ch.Changed,
				ChangedFiles:    ch.ChangedFiles,
				APIDiff:         ch.APIDiff,
			}
			plan.Ops = append(plan.Ops, Op{
				Type: OpTag,
				Tag: TagOp{
					Layer:        layerIdx,
					Repo:         m.Repo,
					Module:       mp,
					NeedChecksum: needChecksum[m.Path],
				},
			})
			plan.TotalModules++
			plan.TotalTags++
			recordRepoLayer(m.Repo, layerIdx)
		}
	}

	// Emit one batched OpCommit per repo for Consumer modules (no tags).
	consumerLayer := len(graph.Layers())
	for _, repoName := range slices.Sorted(maps.Keys(consumersByRepo)) {
		updates := consumersByRepo[repoName]
		msg, err := renderCommitMessage(commitTmpl, snap, repoName, consumerLayer, updates, resolvedVer, resolvedTag)
		if err != nil {
			return nil, err
		}
		plan.Ops = append(plan.Ops, Op{
			Type: OpCommit,
			Commit: CommitOp{
				Layer:   consumerLayer,
				Repo:    repoName,
				Message: msg,
				Updates: updates,
			},
		})
		plan.TotalCommits++
		recordRepoLayer(repoName, consumerLayer)

		for _, u := range updates {
			var changedModDeps []string
			for _, dep := range u.Deps {
				if goModEffectiveChanged[dep] {
					changedModDeps = append(changedModDeps, dep)
				}
			}
			if len(changedModDeps) > 0 {
				plan.Diagnostics = append(plan.Diagnostics, Diagnostic{
					Type: DiagnosticModTidy,
					ModTidy: ModTidyDiagnostic{
						Repo:        repoName,
						Module:      u.Path,
						Dir:         u.Dir,
						ChangedDeps: changedModDeps,
					},
				})
			}
		}
	}

	// Compute deterministic PushOrder: upstream repos (earliest layer) first,
	// tie-breaking alphabetically by repo name.
	pushRepos := slices.Sorted(maps.Keys(repoEarliestLayer))
	slices.SortStableFunc(pushRepos, func(a, b string) int {
		if c := cmp.Compare(repoEarliestLayer[a], repoEarliestLayer[b]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
	plan.PushOrder = pushRepos

	return plan, nil
}

func computeTransitiveDeps(m *modgraph.Module, directDeps []string, graph *modgraph.Graph) []string {
	if len(directDeps) == 0 {
		return nil
	}
	directSet := make(map[string]bool, len(directDeps))
	for _, d := range directDeps {
		directSet[d] = true
	}
	localReplaced := make(map[string]bool)
	for _, req := range m.Requires {
		if req.LocalReplaced {
			localReplaced[req.Path] = true
		}
	}
	var transitive []string
	for dep := range graph.TransitiveDeps(directDeps) {
		if dep == m.Path || directSet[dep] || localReplaced[dep] {
			continue
		}
		transitive = append(transitive, dep)
	}
	slices.Sort(transitive)
	return transitive
}

func collectConsumersByRepo(
	allModules []*modgraph.Module,
	graph *modgraph.Graph,
	released map[string]bool,
) map[string][]DepUpdate {
	byRepo := make(map[string][]DepUpdate)
	for _, m := range allModules {
		if released[m.Path] {
			continue
		}
		var deps []string
		for _, req := range m.Requires {
			if released[req.Path] && !req.LocalReplaced {
				deps = append(deps, req.Path)
			}
		}
		if len(deps) == 0 {
			continue
		}
		slices.Sort(deps)
		deps = slices.Compact(deps)
		transitive := computeTransitiveDeps(m, deps, graph)
		byRepo[m.Repo] = append(byRepo[m.Repo], DepUpdate{
			Path:           m.Path,
			Dir:            m.Dir,
			Deps:           deps,
			TransitiveDeps: transitive,
		})
	}
	for repo, updates := range byRepo {
		slices.SortFunc(updates, func(a, b DepUpdate) int {
			return cmp.Compare(a.Path, b.Path)
		})
		byRepo[repo] = updates
	}
	return byRepo
}

func renderCommitMessage(
	commitTmpl *template.Template,
	snap *Snapshot,
	repoName string,
	layerIdx int,
	updates []DepUpdate,
	resolvedVer map[string]string,
	resolvedTag map[string]string,
) (string, error) {
	rs := snap.repoByName(repoName)
	var modNames []string
	bumpedSet := make(map[string]bool)
	for _, u := range updates {
		modNames = append(modNames, u.Path)
		for _, dep := range u.Deps {
			bumpedSet[dep] = true
		}
	}
	updatedDeps := slices.Sorted(maps.Keys(bumpedSet))
	depBumps := make([]DepBump, len(updatedDeps))
	for i, dep := range updatedDeps {
		depBumps[i] = DepBump{
			Module:  dep,
			Version: resolvedVer[dep],
			Tag:     resolvedTag[dep],
		}
	}
	msg, err := renderTemplate(commitTmpl, CommitTemplateData{
		Repo:        repoName,
		Layer:       layerIdx,
		Modules:     modNames,
		Deps:        depBumps,
		UpdatedDeps: updatedDeps,
		Revision:    rs.Info.Revision,
		VCS:         rs.Info.VCS,
	})
	if err != nil {
		return "", fmt.Errorf("render commit template for layer %d (%s): %w", layerIdx, repoLabel(repoName), err)
	}
	return msg, nil
}

func hasAutoOverride(overrides map[string]version.Spec) bool {
	for _, spec := range overrides {
		if spec.Bump == version.BumpAuto {
			return true
		}
	}
	return false
}

func parseTemplates(commitRaw, tagRaw string) (commitTmpl, tagTmpl *template.Template, err error) {
	commitSrc := cmp.Or(commitRaw, config.DefaultCommitTemplate)
	tagSrc := cmp.Or(tagRaw, config.DefaultTagTemplate)

	commitTmpl, err = template.New("commit").Parse(commitSrc)
	if err != nil {
		return nil, nil, fmt.Errorf("parse commit template: %w", err)
	}
	tagTmpl, err = template.New("tag").Parse(tagSrc)
	if err != nil {
		return nil, nil, fmt.Errorf("parse tag template: %w", err)
	}
	return commitTmpl, tagTmpl, nil
}

func renderTemplate(tmpl *template.Template, data any) (string, error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func filterChanged(
	snap *Snapshot,
	graph *modgraph.Graph,
	withDependents bool,
	skipped []SkippedInfo,
) (*modgraph.Graph, []SkippedInfo, error) {
	changed := make(map[string]bool)
	for _, m := range graph.Modules() {
		if changeFor(snap, m).Changed {
			changed[m.Path] = true
		}
	}
	if len(changed) == 0 {
		return nil, skipped, modgraph.ErrNoModules
	}

	selected := changed
	if withDependents {
		selected = graph.TransitiveDependents(slices.Collect(maps.Keys(changed)))
	}

	for _, m := range graph.Modules() {
		if !selected[m.Path] {
			ch := changeFor(snap, m)
			skipped = append(skipped, SkippedInfo{
				Repo: m.Repo,
				Path: m.Path,
				Dir:  m.Dir,
				Reason: SkipReason{
					Type:      SkipUnchanged,
					Unchanged: UnchangedSkip{SinceTag: ch.LatestTag},
				},
			})
		}
	}

	sub, err := graph.Subgraph(selected)
	if err != nil {
		return nil, skipped, err
	}
	return sub, skipped, nil
}
