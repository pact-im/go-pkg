package planner

import (
	"cmp"
	"context"
	"fmt"
	"go/version"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"go.pact.im/x/goupdate/internal/apidiff"
	"go.pact.im/x/goupdate/internal/policy"
	"go.pact.im/x/goupdate/internal/syncer"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

const (
	defaultMaxUpgradeRounds   = 6
	defaultMaxBacktrackRounds = 6
	defaultMaxMetadataRounds  = 4
)

// Options configures Plan computation.
type Options struct {
	// All upgrades the entire go list -m all build list instead of only modules
	// listed in workspace go.mod files.
	All bool
	// GoVersion, if non-empty, updates the go directive in all workspace go.mod
	// files (and go.work if needed) before planning upgrades.
	GoVersion string
	// Policy configures pre-upgrade filters and post-upgrade breaking gates.
	Policy policy.Config
	// RunAPIDiff computes targeted API diffs for updated modules.
	RunAPIDiff bool
	// CheckCompile type-checks workspace packages in shadow against updates.
	CheckCompile bool
	// MaxUpgradeRounds caps transitive tidy-discovery upgrade rounds.
	MaxUpgradeRounds int
	// MaxBacktrackRounds caps BreakingSkip re-planning rounds.
	MaxBacktrackRounds int
	// MaxSyncRounds caps tidy <-> work sync convergence rounds.
	MaxSyncRounds int
	// Concurrency limits parallel tidy workers per replace layer.
	Concurrency int
	// Env overrides os.Environ() for package loading when non-nil.
	Env []string
	// Progress receives optional status lines.
	Progress func(string)
}

// ModuleChange describes one upgraded external dependency.
type ModuleChange struct {
	Path       string `json:"path"`
	OldVersion string `json:"oldVersion"`
	NewVersion string `json:"newVersion"`
	Deprecated string `json:"deprecated,omitzero"`
}

// ModuleRef identifies an added or removed external dependency.
type ModuleRef struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

// Warning records a non-fatal diagnostic (for example, a deprecated dependency
// or a pre-existing compile error unrelated to upgrades).
type Warning struct {
	Module  string `json:"module,omitzero"`
	Message string `json:"message"`
}

// Plan is the immutable output of Build. It can be rendered without mutating
// disk or committed atomically via Apply.
type Plan struct {
	Workspace  workspace.Info         `json:"workspace"`
	GoVersion  string                 `json:"goVersion,omitzero"`
	Updated    []ModuleChange         `json:"updated,omitzero"`
	Added      []ModuleRef            `json:"added,omitzero"`
	Removed    []ModuleRef            `json:"removed,omitzero"`
	Held       []policy.HoldRecord    `json:"held,omitzero"`
	Warnings   []Warning              `json:"warnings,omitzero"`
	APIDiff    *apidiff.Result        `json:"apiDiff,omitzero"`
	SyncRounds int                    `json:"syncRounds,omitzero"`
	Files      []workspace.FileChange `json:"-"`
	FilePaths  []string               `json:"files,omitzero"`
	RealRoot   string                 `json:"-"`
}

// HasChanges reports whether Apply would modify any file on disk.
func (p *Plan) HasChanges() bool {
	return len(p.Files) > 0
}

// Apply atomically writes the planned file changes to the real workspace.
func (p *Plan) Apply() error {
	if len(p.Files) == 0 {
		return nil
	}
	return workspace.Apply(p.RealRoot, p.Files)
}

// BreakingError is returned when Policy.Breaking is BreakingFail and one or
// more upgrades trigger the configured breaking criterion.
type BreakingError struct {
	Plan    *Plan
	Modules []string
}

// Error implements the error interface.
func (e *BreakingError) Error() string {
	if len(e.Modules) == 0 {
		return "breaking changes or compile errors detected (policy=fail)"
	}
	return fmt.Sprintf("breaking changes detected in: %s (policy=fail)", strings.Join(e.Modules, ", "))
}

// Build computes an immutable upgrade Plan inside an isolated shadow workspace.
// The real workspace on disk is never modified by Build.
func Build(
	ctx context.Context,
	orig *workspace.Workspace,
	runner toolchain.Runner,
	opts Options,
) (_ *Plan, retErr error) {
	if opts.GoVersion != "" && !version.IsValid("go"+opts.GoVersion) {
		return nil, fmt.Errorf("invalid Go version %q", opts.GoVersion)
	}

	maxUpgrade := cmp.Or(opts.MaxUpgradeRounds, defaultMaxUpgradeRounds)
	maxBacktrack := cmp.Or(opts.MaxBacktrackRounds, defaultMaxBacktrackRounds)
	log := func(msg string) {
		if opts.Progress != nil {
			opts.Progress(msg)
		}
	}

	realSnap, err := workspace.TakeSnapshot(orig.Root, orig.RelDirs(), orig.WorkRel)
	if err != nil {
		return nil, err
	}

	log("listing current workspace modules")
	initialModList, err := runner.ListModules(ctx, orig.Root, orig.WorkFile)
	if err != nil {
		return nil, err
	}
	initialExternal := externalModuleVersions(initialModList, orig)

	log("creating shadow workspace")
	shadow, err := workspace.NewShadow(orig)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := shadow.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	goDirectiveChanged := false
	if opts.GoVersion != "" {
		goDirectiveChanged, err = applyGoVersion(shadow.Workspace, opts.GoVersion)
		if err != nil {
			return nil, err
		}
		if err := shadow.Workspace.Reload(); err != nil {
			return nil, err
		}
	}

	baseShadowSnap, err := shadow.Snapshot()
	if err != nil {
		return nil, err
	}

	// Pre-query upgrade candidates and build the in-memory MVS implication graph
	// from cached .mod files before spawning any go mod tidy / go work sync.
	queryCache := make(map[string]toolchain.ModuleInfo)
	mvsGraph := policy.NewGraph()
	candidateVersions := make(map[string]string)
	initialHolds := make(map[string]policy.HoldRecord)
	deprecatedByPath := make(map[string]string)

	initialTargets := collectCandidatePaths(shadow.Workspace, initialModList, opts.All)
	ceilings := computeGoCeilings(shadow.Workspace, opts.GoVersion)

	if err := discoverCandidates(
		ctx, shadow.Workspace, runner, initialExternal, ceilings, opts.Policy,
		initialTargets, queryCache, mvsGraph, candidateVersions, initialHolds, deprecatedByPath,
		log,
	); err != nil {
		return nil, err
	}

	held := policy.ReverseClose(mvsGraph, initialExternal, candidateVersions, initialHolds)

	// Fast no-op path: nothing to upgrade and go directive unchanged.
	if !goDirectiveChanged && countAllowedUpgrades(initialExternal, candidateVersions, held) == 0 {
		return &Plan{
			Workspace: orig.Info,
			Held:      policy.SortedHolds(held),
			RealRoot:  orig.Root,
		}, nil
	}

	needCompileCheck := opts.CheckCompile || opts.Policy.Breaking != policy.BreakingAllow
	needAPIDiff := opts.RunAPIDiff ||
		(opts.Policy.Breaking != policy.BreakingAllow && opts.Policy.BreakOn == policy.BreakAPIDiff)

	var (
		finalUpdated []ModuleChange
		finalAdded   []ModuleRef
		finalRemoved []ModuleRef
		finalDiff    *apidiff.Result
		finalRounds  int
		warnings     []Warning
	)

	for attempt := 0; attempt <= maxBacktrack; attempt++ {
		if attempt > 0 {
			log(fmt.Sprintf("re-planning without held breaking module(s) (attempt %d)", attempt+1))
			if err := shadow.Reset(baseShadowSnap); err != nil {
				return nil, fmt.Errorf("reset shadow workspace: %w", err)
			}
		}

		// Inner loop: apply allowed upgrades and converge tidy <-> work sync.
		// Because discoverCandidates already walked upgraded .mod files in memory,
		// direct upgrades finish in 1 round; a second round runs if tidy adds a
		// newly introduced transitive indirect require whose target version is
		// higher than what the upgraded parent requested.
		syncRounds := 0
		curShadowExternal := maps.Clone(initialExternal)
		for round := 1; round <= maxUpgrade; round++ {
			allowed := allowedUpgrades(curShadowExternal, candidateVersions, held)
			rewrote := false
			if len(allowed) > 0 {
				var err error
				rewrote, err = rewriteShadowGoMods(shadow.Workspace, allowed, opts.All)
				if err != nil {
					return nil, err
				}
			}
			if !rewrote && (round > 1 || !goDirectiveChanged) {
				break
			}

			syncRes, err := syncer.Converge(ctx, shadow.Workspace, runner, syncer.Options{
				MaxRounds:   opts.MaxSyncRounds,
				Concurrency: opts.Concurrency,
				Progress:    opts.Progress,
			})
			if err != nil {
				return nil, err
			}
			syncRounds += syncRes.Rounds

			if err := shadow.Workspace.Reload(); err != nil {
				return nil, err
			}

			curMods, err := runner.ListModules(ctx, shadow.Workspace.Root, shadow.Workspace.WorkFile)
			if err != nil {
				return nil, err
			}
			curShadowExternal = externalModuleVersions(curMods, shadow.Workspace)

			// Discover any unqueried external dependencies introduced by tidy.
			newPaths := unqueriedPaths(collectCandidatePaths(shadow.Workspace, curMods, opts.All), queryCache)
			if len(newPaths) > 0 {
				curCeilings := computeGoCeilings(shadow.Workspace, opts.GoVersion)
				if err := discoverCandidates(
					ctx, shadow.Workspace, runner, curShadowExternal, curCeilings, opts.Policy,
					newPaths, queryCache, mvsGraph, candidateVersions, initialHolds, deprecatedByPath,
					log,
				); err != nil {
					return nil, err
				}
				held = policy.ReverseClose(mvsGraph, initialExternal, candidateVersions, held)
			}

			if countAllowedUpgrades(curShadowExternal, candidateVersions, held) == 0 {
				break
			}
		}

		// Measure actual resulting module changes in shadow vs real baseline.
		shadowModList, err := runner.ListModules(ctx, shadow.Workspace.Root, shadow.Workspace.WorkFile)
		if err != nil {
			return nil, err
		}
		shadowExternal := externalModuleVersions(shadowModList, shadow.Workspace)

		// Enrich MVS graph with every upgraded module's actual shadow .mod file so
		// reverse closure covers multi-hop transitive requirements accurately.
		for _, m := range shadowModList {
			if m.Main || m.GoMod == "" {
				continue
			}
			if _, ok := mvsGraph.Edges[m.Path]; !ok {
				_ = mvsGraph.AddGoModFile(m.Path, m.GoMod)
			}
		}

		updated, added, removed, updatedMap := diffModuleMaps(initialExternal, shadowExternal, deprecatedByPath)
		finalUpdated = updated
		finalAdded = added
		finalRemoved = removed
		finalRounds = syncRounds
		finalDiff = nil
		warnings = collectDeprecatedWarnings(updated)

		if len(updatedMap) == 0 {
			break
		}

		if needAPIDiff || needCompileCheck {
			log("analyzing API diff and workspace compilation")
			diffRes, err := apidiff.Compare(ctx, apidiff.CompareOptions{
				RealDir:          orig.Root,
				RealWorkFile:     orig.WorkFile,
				ShadowDir:        shadow.Workspace.Root,
				ShadowWorkFile:   shadow.Workspace.WorkFile,
				WorkspaceRelDirs: orig.RelDirs(),
				WorkspaceModules: workspacePathSet(orig),
				UpdatedModules:   updatedMap,
				RunAPIDiff:       needAPIDiff,
				CheckCompile:     needCompileCheck,
				Runner:           runner,
				Env:              opts.Env,
			})
			if err != nil {
				return nil, err
			}
			finalDiff = diffRes
		}

		if opts.Policy.Breaking == policy.BreakingAllow || finalDiff == nil {
			break
		}

		includeAPI := opts.Policy.BreakOn == policy.BreakAPIDiff
		culprits := finalDiff.BreakingModules(includeAPI)
		if len(culprits) == 0 {
			if len(finalDiff.CompileErrors) > 0 {
				// Compile error could not be attributed to any upgraded module.
				if opts.Policy.Breaking == policy.BreakingFail {
					plan, err := finalizePlan(orig, realSnap, shadow, opts, finalUpdated, finalAdded, finalRemoved, held, warnings, finalDiff, finalRounds)
					if err != nil {
						return nil, err
					}
					return plan, &BreakingError{Plan: plan}
				}
				warnings = append(warnings, Warning{
					Message: "workspace has compile errors not attributable to any upgraded module",
				})
			}
			break
		}

		if opts.Policy.Breaking == policy.BreakingFail {
			plan, err := finalizePlan(orig, realSnap, shadow, opts, finalUpdated, finalAdded, finalRemoved, held, warnings, finalDiff, finalRounds)
			if err != nil {
				return nil, err
			}
			return plan, &BreakingError{Plan: plan, Modules: culprits}
		}

		// BreakingSkip: batch-hold all culprits + reverse MVS closure.
		prevHeld := len(held)
		for _, modPath := range culprits {
			if _, exists := held[modPath]; exists {
				continue
			}
			held[modPath] = policy.HoldRecord{
				Path:           modPath,
				CurrentVersion: initialExternal[modPath],
				TargetVersion:  cmp.Or(candidateVersions[modPath], shadowExternal[modPath]),
				Reason:         breakingReason(modPath, finalDiff, includeAPI),
			}
		}
		held = policy.ReverseClose(mvsGraph, initialExternal, candidateVersions, held)

		if len(held) == prevHeld {
			// Strict progress guard: all culprits were already held (e.g. forced by an
			// unmodeled transitive edge); stop to guarantee termination.
			warnings = append(warnings, Warning{
				Message: fmt.Sprintf("could not isolate breaking module(s) %s after %d attempt(s)", strings.Join(culprits, ", "), attempt+1),
			})
			break
		}
	}

	return finalizePlan(orig, realSnap, shadow, opts, finalUpdated, finalAdded, finalRemoved, held, warnings, finalDiff, finalRounds)
}

func finalizePlan(
	orig *workspace.Workspace,
	realSnap *workspace.Snapshot,
	shadow *workspace.Shadow,
	opts Options,
	updated []ModuleChange,
	added, removed []ModuleRef,
	held map[string]policy.HoldRecord,
	warnings []Warning,
	diffRes *apidiff.Result,
	syncRounds int,
) (*Plan, error) {
	finalSnap, err := shadow.FinalSnapshot()
	if err != nil {
		return nil, err
	}
	files := workspace.DiffFiles(realSnap, finalSnap)
	filePaths := make([]string, len(files))
	for i, f := range files {
		filePaths[i] = f.RelPath
	}

	return &Plan{
		Workspace:  orig.Info,
		GoVersion:  opts.GoVersion,
		Updated:    updated,
		Added:      added,
		Removed:    removed,
		Held:       policy.SortedHolds(held),
		Warnings:   warnings,
		APIDiff:    diffRes,
		SyncRounds: syncRounds,
		Files:      files,
		FilePaths:  filePaths,
		RealRoot:   orig.Root,
	}, nil
}

func discoverCandidates(
	ctx context.Context,
	ws *workspace.Workspace,
	runner toolchain.Runner,
	currentVersions map[string]string,
	ceilings map[string]string,
	pol policy.Config,
	seedPaths []string,
	queryCache map[string]toolchain.ModuleInfo,
	mvsGraph *policy.Graph,
	candidateVersions map[string]string,
	holds map[string]policy.HoldRecord,
	deprecatedByPath map[string]string,
	log func(string),
) error {
	wsPaths := workspacePathSet(ws)
	pending := unqueriedPaths(seedPaths, queryCache)

	for round := 0; round < defaultMaxMetadataRounds && len(pending) > 0; round++ {
		log(fmt.Sprintf("querying upgrades for %d module(s)", len(pending)))
		infos, err := runner.QueryUpgrades(ctx, ws.Root, ws.WorkFile, pending)
		if err != nil {
			return err
		}

		var nextPending []string
		for _, info := range infos {
			queryCache[info.Path] = info
			if wsPaths[info.Path] {
				continue
			}

			curVer := currentVersions[info.Path]
			if info.Error != nil && info.Error.Err != "" {
				holds[info.Path] = policy.HoldRecord{
					Path:           info.Path,
					CurrentVersion: curVer,
					Reason:         "query error: " + info.Error.Err,
				}
				continue
			}

			if curVer != "" && semver.IsValid(info.Version) && semver.Compare(info.Version, curVer) <= 0 {
				continue
			}
			if !semver.IsValid(info.Version) {
				continue
			}

			candidateVersions[info.Path] = info.Version
			if info.Deprecated != "" {
				deprecatedByPath[info.Path] = info.Deprecated
			}

			if info.GoMod != "" {
				if err := mvsGraph.AddGoModFile(info.Path, info.GoMod); err == nil {
					for _, edge := range mvsGraph.Edges[info.Path] {
						if wsPaths[edge.To] {
							continue
						}
						if _, seen := queryCache[edge.To]; !seen {
							nextPending = append(nextPending, edge.To)
						}
					}
				}
			}

			dec := policy.Evaluate(pol, policy.Candidate{
				Path:             info.Path,
				CurrentVersion:   curVer,
				TargetVersion:    info.Version,
				GoVersion:        info.GoVersion,
				CeilingGoVersion: effectiveCeiling(ceilings, info.Path),
				Time:             info.Time,
				Deprecated:       info.Deprecated,
			})
			if !dec.Allowed {
				holds[info.Path] = policy.HoldRecord{
					Path:           info.Path,
					CurrentVersion: curVer,
					TargetVersion:  info.Version,
					Reason:         dec.Reason,
				}
			}
		}

		pending = unqueriedPaths(nextPending, queryCache)
	}
	return nil
}

func applyGoVersion(ws *workspace.Workspace, goVer string) (bool, error) {
	anyChanged := false
	for _, m := range ws.Modules {
		_, changed, err := workspace.SetGoVersion(filepath.Join(m.AbsDir, workspace.GoModFile), goVer)
		if err != nil {
			return false, err
		}
		anyChanged = anyChanged || changed
	}
	if ws.WorkFile != "" {
		changed, err := workspace.SetWorkGoVersion(ws.WorkFile, goVer)
		if err != nil {
			return false, err
		}
		anyChanged = anyChanged || changed
	}
	return anyChanged, nil
}

func rewriteShadowGoMods(ws *workspace.Workspace, upgrades map[string]string, allScope bool) (bool, error) {
	anyChanged := false
	for _, m := range ws.Modules {
		goModPath := filepath.Join(m.AbsDir, workspace.GoModFile)
		if !allScope {
			changed, err := workspace.RewriteRequires(goModPath, upgrades)
			if err != nil {
				return false, err
			}
			anyChanged = anyChanged || changed
			continue
		}
		// In -all mode, never pollute zero-dependency modules (such as pure-stdlib
		// modules with no external requires).
		if !hasExternalRequires(m, ws) {
			continue
		}
		changed, err := workspace.AddRequires(goModPath, upgrades)
		if err != nil {
			return false, err
		}
		anyChanged = anyChanged || changed
	}
	return anyChanged, nil
}

func hasExternalRequires(m *workspace.Module, ws *workspace.Workspace) bool {
	for _, req := range m.Requires {
		if req.LocalReplaced {
			continue
		}
		if _, isLocal := ws.ByPath[req.Path]; isLocal {
			continue
		}
		return true
	}
	return false
}

func collectCandidatePaths(ws *workspace.Workspace, modList []toolchain.ModuleInfo, allScope bool) []string {
	wsPaths := workspacePathSet(ws)
	seen := make(map[string]bool)

	if !allScope {
		for _, m := range ws.Modules {
			for _, req := range m.Requires {
				if req.LocalReplaced || wsPaths[req.Path] {
					continue
				}
				seen[req.Path] = true
			}
		}
		return slices.Sorted(maps.Keys(seen))
	}

	for _, m := range modList {
		if m.Main || m.Replace != nil || wsPaths[m.Path] {
			continue
		}
		seen[m.Path] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

func computeGoCeilings(ws *workspace.Workspace, overrideGo string) map[string]string {
	ceilings := make(map[string]string)
	if overrideGo != "" {
		ceilings[""] = overrideGo
		return ceilings
	}

	var globalMin string
	for _, m := range ws.Modules {
		if m.GoVersion == "" {
			continue
		}
		if globalMin == "" || version.Compare("go"+m.GoVersion, "go"+globalMin) < 0 {
			globalMin = m.GoVersion
		}
		for _, req := range m.Requires {
			if cur, ok := ceilings[req.Path]; !ok || version.Compare("go"+m.GoVersion, "go"+cur) < 0 {
				ceilings[req.Path] = m.GoVersion
			}
		}
	}
	ceilings[""] = globalMin
	return ceilings
}

func effectiveCeiling(ceilings map[string]string, modPath string) string {
	if c, ok := ceilings[modPath]; ok && c != "" {
		return c
	}
	return ceilings[""]
}

func externalModuleVersions(modList []toolchain.ModuleInfo, ws *workspace.Workspace) map[string]string {
	wsPaths := workspacePathSet(ws)
	out := make(map[string]string, len(modList))
	for _, m := range modList {
		if m.Main || wsPaths[m.Path] {
			continue
		}
		if m.Replace != nil && m.Replace.Version == "" {
			continue
		}
		out[m.Path] = m.Version
	}
	return out
}

func workspacePathSet(ws *workspace.Workspace) map[string]bool {
	set := make(map[string]bool, len(ws.Modules))
	for _, m := range ws.Modules {
		set[m.Path] = true
	}
	return set
}

func unqueriedPaths(paths []string, cache map[string]toolchain.ModuleInfo) []string {
	seen := make(map[string]bool, len(paths))
	var out []string
	for _, p := range paths {
		if _, ok := cache[p]; ok || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func allowedUpgrades(
	current, candidates map[string]string,
	held map[string]policy.HoldRecord,
) map[string]string {
	out := make(map[string]string)
	for modPath, target := range candidates {
		if _, isHeld := held[modPath]; isHeld {
			continue
		}
		cur := current[modPath]
		if cur != "" && semver.Compare(target, cur) <= 0 {
			continue
		}
		out[modPath] = target
	}
	return out
}

func countAllowedUpgrades(
	current, candidates map[string]string,
	held map[string]policy.HoldRecord,
) int {
	n := 0
	for modPath, target := range candidates {
		if _, isHeld := held[modPath]; isHeld {
			continue
		}
		cur := current[modPath]
		if cur != "" && semver.Compare(target, cur) <= 0 {
			continue
		}
		n++
	}
	return n
}

func diffModuleMaps(
	before, after map[string]string,
	deprecated map[string]string,
) (updated []ModuleChange, added, removed []ModuleRef, updatedMap map[string][2]string) {
	updatedMap = make(map[string][2]string)

	for _, modPath := range slices.Sorted(maps.Keys(after)) {
		newVer := after[modPath]
		oldVer, existed := before[modPath]
		if !existed {
			added = append(added, ModuleRef{Path: modPath, Version: newVer})
			continue
		}
		if oldVer != newVer {
			updated = append(updated, ModuleChange{
				Path:       modPath,
				OldVersion: oldVer,
				NewVersion: newVer,
				Deprecated: deprecated[modPath],
			})
			updatedMap[modPath] = [2]string{oldVer, newVer}
		}
	}

	for _, modPath := range slices.Sorted(maps.Keys(before)) {
		if _, ok := after[modPath]; !ok {
			removed = append(removed, ModuleRef{Path: modPath, Version: before[modPath]})
		}
	}

	return updated, added, removed, updatedMap
}

func collectDeprecatedWarnings(updated []ModuleChange) []Warning {
	var warnings []Warning
	for _, u := range updated {
		if u.Deprecated != "" {
			warnings = append(warnings, Warning{
				Module:  u.Path,
				Message: "deprecated: " + u.Deprecated,
			})
		}
	}
	return warnings
}

func breakingReason(modPath string, diffRes *apidiff.Result, includeAPI bool) string {
	var brokenPkgs []string
	for _, ce := range diffRes.CompileErrors {
		if slices.Contains(ce.SuspectDeps, modPath) {
			brokenPkgs = append(brokenPkgs, ce.Package)
		}
	}
	if len(brokenPkgs) > 0 {
		return "breaks workspace compilation (" + strings.Join(brokenPkgs, ", ") + ")"
	}
	if includeAPI {
		if md, ok := diffRes.ModuleByPath(modPath); ok && md.HasBreaking() {
			return "incompatible API changes"
		}
	}
	return "breaking upgrade"
}
