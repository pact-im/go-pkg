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
	// Compare overrides [apidiff.Compare] when non-nil.
	Compare func(context.Context, apidiff.CompareOptions) (*apidiff.Result, error)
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

// WarningCode classifies non-fatal planning warnings.
type WarningCode string

const (
	// WarningDeprecated indicates an upgraded dependency has a deprecation notice.
	WarningDeprecated WarningCode = "deprecated"
	// WarningUnattributedError indicates workspace compile errors could not be
	// attributed to any upgraded module.
	WarningUnattributedError WarningCode = "unattributed_compile_error"
)

// Warning records a structured non-fatal diagnostic.
type Warning struct {
	Code    WarningCode `json:"code"`
	Module  string      `json:"module,omitzero"`
	Message string      `json:"message,omitzero"`
}

// String renders a human-readable description of Warning.
func (w Warning) String() string {
	switch w.Code {
	case WarningDeprecated:
		if w.Message != "" {
			return "deprecated: " + w.Message
		}
		return "deprecated"
	case WarningUnattributedError:
		return "workspace has compile errors not attributable to any upgraded module"
	default:
		if w.Message != "" {
			return w.Message
		}
		return string(w.Code)
	}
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

// InvalidGoVersionError is returned when a target Go version string is not a
// valid Go language version.
type InvalidGoVersionError struct {
	Version string
}

// Error implements the [error] interface.
func (e *InvalidGoVersionError) Error() string {
	if e == nil {
		return "invalid Go version"
	}
	return fmt.Sprintf("invalid Go version %q", e.Version)
}

// BreakingCause classifies why Build returned a BreakingError.
type BreakingCause string

const (
	// BreakingPolicyFail indicates Policy.Breaking was BreakingFail.
	BreakingPolicyFail BreakingCause = "policy_fail"
	// BreakingBacktrackExhausted indicates BreakingSkip exhausted MaxBacktrackRounds.
	BreakingBacktrackExhausted BreakingCause = "backtrack_exhausted"
	// BreakingUnisolatable indicates BreakingSkip could not hold any additional culprits.
	BreakingUnisolatable BreakingCause = "unisolatable"
)

// BreakingError is returned when Policy.Breaking is BreakingFail and one or
// more upgrades trigger the configured breaking criterion, or when BreakingSkip
// cannot isolate breaking upgrades within MaxBacktrackRounds.
type BreakingError struct {
	Cause    BreakingCause
	Attempts int
	Plan     *Plan
	Modules  []string
}

// Error implements the error interface.
func (e *BreakingError) Error() string {
	switch e.Cause {
	case BreakingBacktrackExhausted:
		return fmt.Sprintf("exhausted %d backtrack attempt(s) while isolating breaking module(s): %s", e.Attempts, strings.Join(e.Modules, ", "))
	case BreakingUnisolatable:
		return fmt.Sprintf("could not isolate breaking module(s) %s after %d attempt(s)", strings.Join(e.Modules, ", "), e.Attempts)
	default:
		if len(e.Modules) == 0 {
			return "breaking changes or compile errors detected (policy=fail)"
		}
		return fmt.Sprintf("breaking changes detected in: %s (policy=fail)", strings.Join(e.Modules, ", "))
	}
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
		return nil, &InvalidGoVersionError{Version: opts.GoVersion}
	}

	maxUpgrade := cmp.Or(opts.MaxUpgradeRounds, defaultMaxUpgradeRounds)
	maxBacktrack := cmp.Or(opts.MaxBacktrackRounds, defaultMaxBacktrackRounds)
	compareFn := opts.Compare
	if compareFn == nil {
		compareFn = apidiff.Compare
	}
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
	initialModList, err := listWorkspaceModules(ctx, orig, runner)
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
	if !goDirectiveChanged && len(allowedUpgrades(initialExternal, candidateVersions, held)) == 0 {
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
				rewrote, err = rewriteShadowGoMods(shadow.Workspace, allowed, queryCache, opts.All, opts.Policy.AllowGoUpgrade)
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

			curMods, err := listWorkspaceModules(ctx, shadow.Workspace, runner)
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
					newPaths, queryCache, mvsGraph, candidateVersions, held, deprecatedByPath,
					log,
				); err != nil {
					return nil, err
				}
				held = policy.ReverseClose(mvsGraph, initialExternal, candidateVersions, held)
			}

			if len(allowedUpgrades(curShadowExternal, candidateVersions, held)) == 0 {
				break
			}
		}

		// Measure actual resulting module changes in shadow vs real baseline.
		shadowModList, err := listWorkspaceModules(ctx, shadow.Workspace, runner)
		if err != nil {
			return nil, err
		}
		shadowExternal := externalModuleVersions(shadowModList, shadow.Workspace)

		// Enrich MVS graph with every upgraded or newly added module's actual
		// shadow .mod file so reverse closure covers multi-hop transitive
		// requirements accurately even when resolved versions differ from @upgrade.
		for _, m := range shadowModList {
			if m.Main || m.GoMod == "" || m.Replace != nil {
				continue
			}
			if oldVer, existed := initialExternal[m.Path]; existed && oldVer == m.Version {
				continue
			}
			_ = mvsGraph.AddGoModFile(m.Path, m.GoMod)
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
			diffRes, err := compareFn(ctx, apidiff.CompareOptions{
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
			// Lazily compute targeted apidiff for compile-error suspects when
			// -apidiff=false so plan and run isolate identical BreakingSkip culprits.
			if !needAPIDiff && opts.Policy.Breaking != policy.BreakingAllow && len(diffRes.CompileErrors) > 0 {
				suspectUpdates := compileSuspectUpdates(diffRes.CompileErrors, updatedMap)
				if len(suspectUpdates) > 0 {
					lazyDiff, lerr := compareFn(ctx, apidiff.CompareOptions{
						RealDir:          orig.Root,
						RealWorkFile:     orig.WorkFile,
						ShadowDir:        shadow.Workspace.Root,
						ShadowWorkFile:   shadow.Workspace.WorkFile,
						WorkspaceRelDirs: orig.RelDirs(),
						WorkspaceModules: workspacePathSet(orig),
						UpdatedModules:   suspectUpdates,
						RunAPIDiff:       true,
						CheckCompile:     false,
						Runner:           runner,
						Env:              opts.Env,
					})
					if lerr != nil {
						return nil, lerr
					}
					if lazyDiff != nil {
						diffRes.Modules = lazyDiff.Modules
					}
				}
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
					return plan, &BreakingError{Cause: BreakingPolicyFail, Plan: plan}
				}
				warnings = append(warnings, Warning{Code: WarningUnattributedError})
			}
			break
		}

		if opts.Policy.Breaking == policy.BreakingFail {
			plan, err := finalizePlan(orig, realSnap, shadow, opts, finalUpdated, finalAdded, finalRemoved, held, warnings, finalDiff, finalRounds)
			if err != nil {
				return nil, err
			}
			return plan, &BreakingError{Cause: BreakingPolicyFail, Plan: plan, Modules: culprits}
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
			// unmodeled transitive edge). Never return broken shadow files as a clean plan.
			plan, err := finalizePlan(orig, realSnap, shadow, opts, finalUpdated, finalAdded, finalRemoved, held, warnings, finalDiff, finalRounds)
			if err != nil {
				return nil, err
			}
			return plan, &BreakingError{
				Cause:    BreakingUnisolatable,
				Attempts: attempt + 1,
				Plan:     plan,
				Modules:  culprits,
			}
		}
		if attempt == maxBacktrack {
			plan, err := finalizePlan(orig, realSnap, shadow, opts, finalUpdated, finalAdded, finalRemoved, held, warnings, finalDiff, finalRounds)
			if err != nil {
				return nil, err
			}
			return plan, &BreakingError{
				Cause:    BreakingBacktrackExhausted,
				Attempts: maxBacktrack,
				Plan:     plan,
				Modules:  culprits,
			}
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
	queryDir := ws.Root
	if ws.WorkFile == "" && len(ws.Modules) > 0 {
		queryDir = ws.Modules[0].AbsDir
	}

	// -include selects which modules to proactively upgrade without creating
	// holds that would block transitive dependencies during ReverseClose.
	var includedSeeds []string
	for _, p := range seedPaths {
		if policy.MatchesInclude(pol, p) {
			includedSeeds = append(includedSeeds, p)
		}
	}
	pending := unqueriedPaths(includedSeeds, queryCache)

	for round := 0; round < defaultMaxMetadataRounds && len(pending) > 0; round++ {
		log(fmt.Sprintf("querying upgrades for %d module(s)", len(pending)))
		infos, err := runner.QueryUpgrades(ctx, queryDir, ws.WorkFile, pending)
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
					Reason: policy.HoldReason{
						Code:   policy.HoldQueryError,
						Detail: info.Error.Err,
					},
				}
				continue
			}

			if curVer != "" && semver.IsValid(info.Version) && semver.Compare(info.Version, curVer) <= 0 {
				continue
			}
			if !semver.IsValid(info.Version) {
				continue
			}

			if _, inCurrent := currentVersions[info.Path]; inCurrent {
				candidateVersions[info.Path] = info.Version
			}
			if info.Deprecated != "" {
				deprecatedByPath[info.Path] = info.Deprecated
			}

			dec := policy.Evaluate(pol, policy.Candidate{
				Path:             info.Path,
				CurrentVersion:   curVer,
				TargetVersion:    info.Version,
				GoVersion:        info.GoVersion,
				CeilingGoVersion: effectiveCeiling(ceilings, info.Path),
				Time:             info.Time,
			})
			if !dec.Allowed {
				holds[info.Path] = policy.HoldRecord{
					Path:           info.Path,
					CurrentVersion: curVer,
					TargetVersion:  info.Version,
					Reason:         dec.Reason,
				}
				continue
			}

			if info.GoMod != "" {
				if err := mvsGraph.AddGoModFile(info.Path, info.GoMod); err == nil {
					for _, edge := range mvsGraph.Edges[info.Path] {
						if wsPaths[edge.To] {
							continue
						}
						curTo := currentVersions[edge.To]
						raisesTo := curTo == "" || (semver.IsValid(edge.MinVersion) && semver.Compare(edge.MinVersion, curTo) > 0)
						if raisesTo && policy.IsExcluded(pol, edge.To) {
							if _, exists := holds[edge.To]; !exists {
								holds[edge.To] = policy.HoldRecord{
									Path:           edge.To,
									CurrentVersion: curTo,
									TargetVersion:  edge.MinVersion,
									Reason:         policy.HoldReason{Code: policy.HoldExcluded},
								}
							}
							continue
						}
						if curTo != "" && raisesTo && pol.Bump != "" && pol.Bump != policy.BumpAll {
							if bumpReason := policy.CheckBump(pol.Bump, curTo, edge.MinVersion); bumpReason != nil {
								holds[info.Path] = policy.HoldRecord{
									Path:           info.Path,
									CurrentVersion: curVer,
									TargetVersion:  info.Version,
									Reason: policy.HoldReason{
										Code:            policy.HoldTransitive,
										RequiredModule:  edge.To,
										RequiredVersion: edge.MinVersion,
										Cause:           bumpReason,
									},
									CausedBy: edge.To,
								}
								break
							}
						}
						if !policy.MatchesInclude(pol, edge.To) {
							continue
						}
						if _, seen := queryCache[edge.To]; !seen {
							nextPending = append(nextPending, edge.To)
						}
					}
				}
			}
		}

		pending = unqueriedPaths(nextPending, queryCache)
	}
	return nil
}

func listWorkspaceModules(ctx context.Context, ws *workspace.Workspace, runner toolchain.Runner) ([]toolchain.ModuleInfo, error) {
	if ws.WorkFile != "" {
		return runner.ListModules(ctx, ws.Root, ws.WorkFile)
	}
	if len(ws.Modules) == 1 {
		return runner.ListModules(ctx, ws.Modules[0].AbsDir, "")
	}
	lists := make([][]toolchain.ModuleInfo, 0, len(ws.Modules))
	for _, m := range ws.Modules {
		items, err := runner.ListModules(ctx, m.AbsDir, "")
		if err != nil {
			return nil, err
		}
		lists = append(lists, items)
	}
	return mergeModuleLists(lists), nil
}

func mergeModuleLists(lists [][]toolchain.ModuleInfo) []toolchain.ModuleInfo {
	merged := make(map[string]toolchain.ModuleInfo)
	for _, items := range lists {
		for _, item := range items {
			prev, ok := merged[item.Path]
			if !ok {
				merged[item.Path] = item
				continue
			}
			if item.Main {
				merged[item.Path] = item
				continue
			}
			if prev.Main {
				continue
			}
			if semver.IsValid(item.Version) && (!semver.IsValid(prev.Version) || semver.Compare(item.Version, prev.Version) > 0) {
				merged[item.Path] = item
			}
		}
	}
	out := make([]toolchain.ModuleInfo, 0, len(merged))
	for _, k := range slices.Sorted(maps.Keys(merged)) {
		out = append(out, merged[k])
	}
	return out
}

func compileSuspectUpdates(compileErrors []apidiff.CompileError, updatedMap map[string]apidiff.VersionPair) map[string]apidiff.VersionPair {
	out := make(map[string]apidiff.VersionPair)
	for _, ce := range compileErrors {
		for _, dep := range ce.SuspectDeps {
			if vers, ok := updatedMap[dep]; ok {
				out[dep] = vers
			}
		}
	}
	return out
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

func rewriteShadowGoMods(
	ws *workspace.Workspace,
	upgrades map[string]string,
	queryCache map[string]toolchain.ModuleInfo,
	allScope, allowGoUpgrade bool,
) (bool, error) {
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
		// modules with no external requires) and never inject a transitive upgrade
		// that requires a newer Go version than this module's go directive.
		if !hasExternalRequires(m, ws) {
			continue
		}
		filtered := filterUpgradesForModule(m, ws, upgrades, queryCache, allowGoUpgrade)
		if len(filtered) == 0 {
			continue
		}
		changed, err := workspace.AddRequires(goModPath, filtered)
		if err != nil {
			return false, err
		}
		anyChanged = anyChanged || changed
	}
	return anyChanged, nil
}

func filterUpgradesForModule(
	m *workspace.Module,
	ws *workspace.Workspace,
	upgrades map[string]string,
	queryCache map[string]toolchain.ModuleInfo,
	allowGoUpgrade bool,
) map[string]string {
	reqMap := make(map[string]string, len(m.Requires))
	for _, r := range m.Requires {
		reqMap[r.Path] = r.Version
	}
	out := make(map[string]string, len(upgrades))
	for modPath, target := range upgrades {
		if ws.IsWorkReplaced(modPath, reqMap[modPath]) {
			continue
		}
		if !allowGoUpgrade && m.GoVersion != "" {
			if info, ok := queryCache[modPath]; ok && info.GoVersion != "" {
				candGo := "go" + info.GoVersion
				modGo := "go" + m.GoVersion
				if version.IsValid(candGo) && version.IsValid(modGo) && version.Compare(candGo, modGo) > 0 {
					continue
				}
			}
		}
		out[modPath] = target
	}
	return out
}

func hasExternalRequires(m *workspace.Module, ws *workspace.Workspace) bool {
	for _, req := range m.Requires {
		if req.Replaced || ws.IsWorkReplaced(req.Path, req.Version) {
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
				if req.Replaced || ws.IsWorkReplaced(req.Path, req.Version) || wsPaths[req.Path] {
					continue
				}
				seen[req.Path] = true
			}
		}
		return slices.Sorted(maps.Keys(seen))
	}

	for _, m := range modList {
		if m.Main || m.Replace != nil || wsPaths[m.Path] || ws.IsWorkReplaced(m.Path, m.Version) {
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
		if m.Main || wsPaths[m.Path] || m.Replace != nil {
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
		cur, ok := current[modPath]
		if !ok || semver.Compare(target, cur) <= 0 {
			continue
		}
		out[modPath] = target
	}
	return out
}

func diffModuleMaps(
	before, after map[string]string,
	deprecated map[string]string,
) (updated []ModuleChange, added, removed []ModuleRef, updatedMap map[string]apidiff.VersionPair) {
	updatedMap = make(map[string]apidiff.VersionPair)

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
			updatedMap[modPath] = apidiff.VersionPair{Old: oldVer, New: newVer}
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
				Code:    WarningDeprecated,
				Module:  u.Path,
				Message: u.Deprecated,
			})
		}
	}
	return warnings
}

func breakingReason(modPath string, diffRes *apidiff.Result, includeAPI bool) policy.HoldReason {
	var brokenPkgs []string
	for _, ce := range diffRes.CompileErrors {
		if slices.Contains(ce.SuspectDeps, modPath) {
			brokenPkgs = append(brokenPkgs, ce.Package)
		}
	}
	if len(brokenPkgs) > 0 {
		return policy.HoldReason{
			Code:           policy.HoldCompileBreak,
			BrokenPackages: brokenPkgs,
		}
	}
	if includeAPI {
		if md, ok := diffRes.ModuleByPath(modPath); ok && md.HasBreaking() {
			return policy.HoldReason{Code: policy.HoldAPIBreak}
		}
	}
	return policy.HoldReason{Code: policy.HoldBreaking}
}
