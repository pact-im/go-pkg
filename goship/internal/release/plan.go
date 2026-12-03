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
	"go.pact.im/x/goship/internal/workspace"
)

// PlanOptions configures release planning.
type PlanOptions struct {
	VCS            vcs.VCS
	Workspace      workspace.Loader
	Rev            string
	Spec           version.Spec
	Overrides      map[string]version.Spec
	Filter         modgraph.FilterOptions
	ChangedOnly    bool
	WithDependents bool
	SkipExisting   bool
	Check          config.CheckMode
	CommitTemplate string
	TagTemplate    string
}

// PlanSpec holds all pure parameters needed to compute a Plan from a Snapshot.
type PlanSpec struct {
	Spec           version.Spec
	Overrides      map[string]version.Spec
	Filter         modgraph.FilterOptions
	ChangedOnly    bool
	WithDependents bool
	SkipExisting   bool
	Check          config.CheckMode
	CommitTemplate string
	TagTemplate    string
}

// ModulePlan describes the planned release of a single module.
type ModulePlan struct {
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

// LayerPlan describes a single topological layer of a release.
type LayerPlan struct {
	Index         int          `json:"index"`
	CommitMessage string       `json:"commitMessage,omitzero"`
	Modules       []ModulePlan `json:"modules"`
}

// ConsumerUpdate describes an excluded workspace module whose go.mod/go.sum
// will be updated after release layers finish because it requires released
// workspace modules.
type ConsumerUpdate struct {
	Path string   `json:"path"`
	Dir  string   `json:"dir"`
	Deps []string `json:"deps,omitzero"`
}

// Plan is the immutable, validated release execution plan.
type Plan struct {
	VCS               string           `json:"vcs"`
	Workspace         workspace.Info   `json:"workspace"`
	Revision          vcs.Revision     `json:"revision"`
	Layers            []LayerPlan      `json:"layers"`
	PostCommitMessage string           `json:"postCommitMessage,omitzero"`
	PostUpdates       []ConsumerUpdate `json:"postUpdates,omitzero"`
	Skipped           []SkippedInfo    `json:"skipped,omitzero"`
	Warnings          []string         `json:"warnings,omitzero"`
	TotalModules      int              `json:"totalModules"`
	TotalCommits      int              `json:"totalCommits"`
	TotalTags         int              `json:"totalTags"`
}

// DepBump describes a single dependency version bump included in a commit.
type DepBump struct {
	Module  string
	Version string
	Tag     string
}

// CommitTemplateData is passed to CommitTemplate when rendering layer commit messages.
type CommitTemplateData struct {
	Layer       int
	Modules     []string
	Deps        []DepBump
	UpdatedDeps []string
	Revision    vcs.Revision
	VCS         string
}

// TagTemplateData is passed to TagTemplate when rendering tag messages.
type TagTemplateData struct {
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
		VCS:       opts.VCS,
		Workspace: opts.Workspace,
		Rev:       opts.Rev,
		Filter:    opts.Filter,
		APIDiff:   needAPIDiff,
	})
	if err != nil {
		return nil, err
	}
	return PlanFromSnapshot(snap, PlanSpec{
		Spec:           opts.Spec,
		Overrides:      opts.Overrides,
		Filter:         opts.Filter,
		ChangedOnly:    opts.ChangedOnly,
		WithDependents: opts.WithDependents,
		SkipExisting:   opts.SkipExisting,
		Check:          opts.Check,
		CommitTemplate: opts.CommitTemplate,
		TagTemplate:    opts.TagTemplate,
	})
}

// PlanFromSnapshot is a pure function that validates all preconditions and
// builds a layered release Plan from snap without performing any I/O.
func PlanFromSnapshot(snap *Snapshot, opts PlanSpec) (*Plan, error) {
	commitTmpl, tagTmpl, err := parseTemplates(opts.CommitTemplate, opts.TagTemplate)
	if err != nil {
		return nil, err
	}

	kept, skipped, err := modgraph.Filter(snap.Modules, opts.Filter)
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

	existingTags := make(map[string]bool, len(snap.Tags))
	for _, t := range snap.Tags {
		existingTags[t] = true
	}

	resolvedVer := make(map[string]string, len(graph.Modules()))
	resolvedTag := make(map[string]string, len(graph.Modules()))
	modWarnings := make(map[string][]string)
	selectedAfterTags := make(map[string]bool, len(graph.Modules()))
	skippedAnyExisting := false

	for _, m := range graph.Modules() {
		ch := changeFor(snap, m)
		modSpec := version.ResolveSpec(m.Path, m.Dir, opts.Spec, opts.Overrides)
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
		ver, err := version.Resolve(m.Path, m.Dir, ch.LatestVer, modSpec, nil)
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
		if existingTags[tag] {
			if !opts.SkipExisting {
				return nil, fmt.Errorf("tag %q already exists for module %s", tag, m.Path)
			}
			skippedAnyExisting = true
			skippedInfo = append(skippedInfo, SkippedInfo{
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

	plan := &Plan{
		VCS:       snap.VCS,
		Workspace: snap.Workspace,
		Revision:  snap.Revision,
		Skipped:   skippedInfo,
	}

	for i, layer := range graph.Layers() {
		lp, err := buildLayerPlan(
			i, layer, snap, graph,
			resolvedVer, resolvedTag, modWarnings,
			commitTmpl, tagTmpl,
		)
		if err != nil {
			return nil, err
		}
		plan.TotalModules += len(lp.Modules)
		plan.TotalTags += len(lp.Modules)
		if lp.CommitMessage != "" {
			plan.TotalCommits++
		}
		for _, mp := range lp.Modules {
			for _, w := range mp.Warnings {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("%s: %s", mp.Path, w))
			}
		}
		plan.Layers = append(plan.Layers, lp)
	}

	if err := buildPostUpdates(plan, skipped, snap, resolvedVer, resolvedTag, commitTmpl); err != nil {
		return nil, err
	}

	return plan, nil
}

func hasAutoOverride(overrides map[string]version.Spec) bool {
	for _, spec := range overrides {
		if spec.Bump == version.BumpAuto {
			return true
		}
	}
	return false
}

func buildPostUpdates(
	plan *Plan,
	skipped []modgraph.SkippedModule,
	snap *Snapshot,
	resolvedVer, resolvedTag map[string]string,
	commitTmpl *template.Template,
) error {
	var updates []ConsumerUpdate
	var consumerPaths []string
	updatedDepSet := make(map[string]bool)

	for _, s := range skipped {
		m := s.Module
		if m == nil {
			continue
		}
		var deps []string
		seen := make(map[string]bool)
		for _, req := range m.Requires {
			if req.LocalReplaced || seen[req.Path] {
				continue
			}
			if _, released := resolvedVer[req.Path]; !released {
				continue
			}
			seen[req.Path] = true
			deps = append(deps, req.Path)
			updatedDepSet[req.Path] = true
		}
		if len(deps) == 0 {
			continue
		}
		slices.Sort(deps)
		updates = append(updates, ConsumerUpdate{
			Path: m.Path,
			Dir:  m.Dir,
			Deps: deps,
		})
		consumerPaths = append(consumerPaths, m.Path)
	}
	if len(updates) == 0 {
		return nil
	}

	slices.SortFunc(updates, func(a, b ConsumerUpdate) int {
		return cmp.Compare(a.Path, b.Path)
	})
	slices.Sort(consumerPaths)

	updatedDeps := slices.Sorted(maps.Keys(updatedDepSet))
	depBumps := make([]DepBump, len(updatedDeps))
	for i, p := range updatedDeps {
		depBumps[i] = DepBump{
			Module:  p,
			Version: resolvedVer[p],
			Tag:     resolvedTag[p],
		}
	}
	msg, err := renderTemplate(commitTmpl, CommitTemplateData{
		Layer:       len(plan.Layers),
		Modules:     consumerPaths,
		Deps:        depBumps,
		UpdatedDeps: updatedDeps,
		Revision:    snap.Revision,
		VCS:         snap.VCS,
	})
	if err != nil {
		return fmt.Errorf("render post-update commit template: %w", err)
	}
	plan.PostUpdates = updates
	plan.PostCommitMessage = msg
	plan.TotalCommits++
	return nil
}

func buildLayerPlan(
	index int,
	layer []*modgraph.Module,
	snap *Snapshot,
	graph *modgraph.Graph,
	resolvedVer, resolvedTag map[string]string,
	modWarnings map[string][]string,
	commitTmpl, tagTmpl *template.Template,
) (LayerPlan, error) {
	lp := LayerPlan{
		Index:   index,
		Modules: make([]ModulePlan, len(layer)),
	}

	var layerModPaths []string
	updatedDepSet := make(map[string]bool)

	for j, m := range layer {
		ch := changeFor(snap, m)
		ver := resolvedVer[m.Path]
		tag := resolvedTag[m.Path]
		layerModPaths = append(layerModPaths, m.Path)

		var deps []string
		for _, dep := range graph.DepsOf(m.Path) {
			deps = append(deps, dep.Path)
			updatedDepSet[dep.Path] = true
		}

		tagMsg, err := renderTemplate(tagTmpl, TagTemplateData{
			Module:          m.Path,
			Dir:             m.Dir,
			Version:         ver,
			Tag:             tag,
			PreviousVersion: ch.LatestVer,
			PreviousTag:     ch.LatestTag,
			Revision:        snap.Revision,
			VCS:             snap.VCS,
			APIDiff:         ch.APIDiff,
		})
		if err != nil {
			return LayerPlan{}, fmt.Errorf("render tag template for %s: %w", m.Path, err)
		}

		lp.Modules[j] = ModulePlan{
			Path:            m.Path,
			Dir:             m.Dir,
			PreviousTag:     ch.LatestTag,
			PreviousVersion: ch.LatestVer,
			TargetVersion:   ver,
			Tag:             tag,
			TagMessage:      tagMsg,
			Deps:            deps,
			Changed:         ch.Changed,
			ChangedFiles:    ch.ChangedFiles,
			APIDiff:         ch.APIDiff,
			Warnings:        modWarnings[m.Path],
		}
	}

	if len(updatedDepSet) > 0 {
		updatedDeps := slices.Sorted(maps.Keys(updatedDepSet))
		depBumps := make([]DepBump, len(updatedDeps))
		for k, p := range updatedDeps {
			depBumps[k] = DepBump{
				Module:  p,
				Version: resolvedVer[p],
				Tag:     resolvedTag[p],
			}
		}
		var err error
		lp.CommitMessage, err = renderTemplate(commitTmpl, CommitTemplateData{
			Layer:       index,
			Modules:     layerModPaths,
			Deps:        depBumps,
			UpdatedDeps: updatedDeps,
			Revision:    snap.Revision,
			VCS:         snap.VCS,
		})
		if err != nil {
			return LayerPlan{}, fmt.Errorf("render commit template for layer %d: %w", index, err)
		}
	}

	return lp, nil
}

func filterChanged(
	snap *Snapshot,
	graph *modgraph.Graph,
	withDependents bool,
	skipped []SkippedInfo,
) (*modgraph.Graph, []SkippedInfo, error) {
	var seeds []string
	for _, m := range graph.Modules() {
		if changeFor(snap, m).Changed {
			seeds = append(seeds, m.Path)
		}
	}

	selected := make(map[string]bool, len(seeds))
	if withDependents {
		selected = graph.TransitiveDependents(seeds)
	} else {
		for _, p := range seeds {
			selected[p] = true
		}
	}

	for _, m := range graph.Modules() {
		if !selected[m.Path] {
			ch := changeFor(snap, m)
			skipped = append(skipped, SkippedInfo{
				Path:   m.Path,
				Dir:    m.Dir,
				Reason: fmt.Sprintf("unchanged since %s", ch.LatestTag),
			})
		}
	}

	sub, err := graph.Subgraph(selected)
	if err != nil {
		return nil, nil, err
	}
	if len(sub.Modules()) == 0 {
		return nil, nil, modgraph.ErrNoModules
	}
	return sub, skipped, nil
}

func parseTemplates(commitStr, tagStr string) (commitTmpl, tagTmpl *template.Template, err error) {
	commitTmpl, err = template.New("commit").Parse(cmp.Or(commitStr, config.DefaultCommitTemplate))
	if err != nil {
		return nil, nil, fmt.Errorf("parse commit template: %w", err)
	}
	tagTmpl, err = template.New("tag").Parse(cmp.Or(tagStr, config.DefaultTagTemplate))
	if err != nil {
		return nil, nil, fmt.Errorf("parse tag template: %w", err)
	}
	return commitTmpl, tagTmpl, nil
}

func renderTemplate(t *template.Template, data any) (string, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}
