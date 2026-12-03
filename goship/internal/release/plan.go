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

// OpKind identifies an atomic operation inside a release Plan.
type OpKind string

const (
	// OpCommit updates go.mod/go.sum files in a repository and creates a commit.
	OpCommit OpKind = "commit"
	// OpTag creates a VCS tag for a released module (and computes checksums if needed).
	OpTag OpKind = "tag"
)

// DepUpdate describes a module whose go.mod/go.sum will be updated with newly
// released workspace dependencies.
type DepUpdate struct {
	Path string   `json:"path"`
	Dir  string   `json:"dir"`
	Deps []string `json:"deps,omitzero"`
}

// ModulePlan describes the planned release of a single module.
type ModulePlan struct {
	Repo            string              `json:"repo,omitzero"`
	Path            string              `json:"path"`
	Dir             string              `json:"dir"`
	PreviousTag     string              `json:"previousTag,omitzero"`
	PreviousVersion string              `json:"previousVersion,omitzero"`
	TargetVersion   string              `json:"targetVersion"`
	Tag             string              `json:"tag"`
	TagMessage      string              `json:"tagMessage,omitzero"`
	Deps            []string            `json:"deps,omitzero"`
	Changed         bool                `json:"changed"`
	ChangedFiles    int                 `json:"changedFiles,omitzero"`
	APIDiff         *apidiff.ModuleDiff `json:"apiDiff,omitzero"`
	Warnings        []string            `json:"warnings,omitzero"`
}

// Op is a single concrete operation in a release Plan’s execution log.
type Op struct {
	Kind         OpKind      `json:"kind"`
	Layer        int         `json:"layer"`
	Repo         string      `json:"repo,omitzero"`
	Message      string      `json:"message,omitzero"`
	Updates      []DepUpdate `json:"updates,omitzero"`
	Module       *ModulePlan `json:"module,omitzero"`
	NeedChecksum bool        `json:"needChecksum,omitzero"`
}

// Plan is the immutable, validated release execution plan.
type Plan struct {
	Repos        []RepoInfo    `json:"repos"`
	Ops          []Op          `json:"ops"`
	PushOrder    []string      `json:"pushOrder,omitzero"`
	Skipped      []SkippedInfo `json:"skipped,omitzero"`
	Warnings     []string      `json:"warnings,omitzero"`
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

	kept, skipped, err := filterModulesByPolicy(snap, opts.Targets)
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

	skippedInfo := toSkippedInfo(skipped)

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
	modWarnings := make(map[string][]string)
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
				return nil, fmt.Errorf(
					"module %s has incompatible API changes since %s requiring a major bump (create a /vN module or pass an explicit override): %w",
					m.Path, ch.LatestVer, err,
				)
			}
			return nil, err
		}
		tag := version.TagFor(m.Path, m.Dir, ver)
		if existingTagsByRepo[m.Repo][tag] {
			if !opts.SkipExisting {
				return nil, fmt.Errorf("tag %q already exists for module %s", tag, m.Path)
			}
			skippedAnyExisting = true
			skippedInfo = append(skippedInfo, SkippedInfo{
				Repo:   m.Repo,
				Path:   m.Path,
				Dir:    m.Dir,
				Reason: fmt.Sprintf("tag %s already exists", tag),
			})
			continue
		}
		if ch.APIDiff != nil && (opts.Check == config.CheckWarn || opts.Check == config.CheckError) {
			if warns := ch.APIDiff.CheckCompatibility(ch.LatestVer, ver); len(warns) > 0 {
				if opts.Check == config.CheckError {
					return nil, fmt.Errorf("compatibility check failed for %s: %s", m.Path, warns[0])
				}
				modWarnings[m.Path] = warns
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

	// Identify Consumer modules (excluded by repo policy or consumer-only repos
	// that depend on >= 1 released module without a local replace directive).
	excludedMods := make([]*modgraph.Module, len(skipped))
	for i, s := range skipped {
		excludedMods[i] = s.Module
	}
	consumersByRepo := collectConsumersByRepo(excludedMods, selectedAfterTags)

	// Determine which released modules need checksums computed (any released
	// module depended on by a later release layer or by a Consumer module).
	needChecksum := make(map[string]bool)
	for _, layer := range graph.Layers() {
		for _, m := range layer {
			for _, dep := range graph.DepsOf(m.Path) {
				needChecksum[dep.Path] = true
			}
		}
	}
	for _, updates := range consumersByRepo {
		for _, u := range updates {
			for _, dep := range u.Deps {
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

	// Emit OpCommit (per repo) and OpTag operations for each release layer.
	for layerIdx, layer := range graph.Layers() {
		if layerIdx > 0 {
			updatesByRepo := make(map[string][]DepUpdate)
			for _, m := range layer {
				var deps []string
				for _, dep := range graph.DepsOf(m.Path) {
					deps = append(deps, dep.Path)
				}
				if len(deps) > 0 {
					updatesByRepo[m.Repo] = append(updatesByRepo[m.Repo], DepUpdate{
						Path: m.Path,
						Dir:  m.Dir,
						Deps: deps,
					})
				}
			}
			for _, repoName := range slices.Sorted(maps.Keys(updatesByRepo)) {
				updates := updatesByRepo[repoName]
				msg, err := renderCommitMessage(commitTmpl, snap, repoName, layerIdx, updates, resolvedVer, resolvedTag)
				if err != nil {
					return nil, err
				}
				plan.Ops = append(plan.Ops, Op{
					Kind:    OpCommit,
					Layer:   layerIdx,
					Repo:    repoName,
					Message: msg,
					Updates: updates,
				})
				plan.TotalCommits++
				recordRepoLayer(repoName, layerIdx)
			}
		}

		for _, m := range layer {
			ch := changeFor(snap, m)
			rs, _ := snap.repoByName(m.Repo)
			var deps []string
			for _, dep := range graph.DepsOf(m.Path) {
				deps = append(deps, dep.Path)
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
				Warnings:        modWarnings[m.Path],
			}
			for _, w := range mp.Warnings {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: %s", mp.Path, w))
			}
			plan.Ops = append(plan.Ops, Op{
				Kind:         OpTag,
				Layer:        layerIdx,
				Repo:         m.Repo,
				Module:       &mp,
				NeedChecksum: needChecksum[m.Path],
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
			Kind:    OpCommit,
			Layer:   consumerLayer,
			Repo:    repoName,
			Message: msg,
			Updates: updates,
		})
		plan.TotalCommits++
		recordRepoLayer(repoName, consumerLayer)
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

func collectConsumersByRepo(allModules []*modgraph.Module, released map[string]bool) map[string][]DepUpdate {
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
		byRepo[m.Repo] = append(byRepo[m.Repo], DepUpdate{
			Path: m.Path,
			Dir:  m.Dir,
			Deps: deps,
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
	rs, _ := snap.repoByName(repoName)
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
				Repo:   m.Repo,
				Path:   m.Path,
				Dir:    m.Dir,
				Reason: fmt.Sprintf("unchanged since %s", ch.LatestTag),
			})
		}
	}

	sub, err := graph.Subgraph(selected)
	if err != nil {
		return nil, skipped, err
	}
	return sub, skipped, nil
}
