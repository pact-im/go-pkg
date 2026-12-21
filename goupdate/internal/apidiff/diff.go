package apidiff

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	xapidiff "golang.org/x/exp/apidiff"
	"golang.org/x/tools/go/packages"

	"go.pact.im/x/goupdate/internal/toolchain"
)

// PackageDiff holds exported API changes for a single package.
type PackageDiff struct {
	Path         string   `json:"path"`
	Incompatible []string `json:"incompatible,omitzero"`
	Compatible   []string `json:"compatible,omitzero"`
}

// BrokenPackage records package load/type-check errors for a dependency package.
type BrokenPackage struct {
	Path   string   `json:"path"`
	Errors []string `json:"errors"`
}

// ModuleDiff summarizes package and API changes for one updated dependency module.
type ModuleDiff struct {
	Path            string          `json:"path"`
	OldVersion      string          `json:"oldVersion"`
	NewVersion      string          `json:"newVersion"`
	AddedPackages   []string        `json:"addedPackages,omitzero"`
	RemovedPackages []string        `json:"removedPackages,omitzero"`
	ChangedPackages []PackageDiff   `json:"changedPackages,omitzero"`
	OldBroken       []BrokenPackage `json:"oldBroken,omitzero"`
	NewBroken       []BrokenPackage `json:"newBroken,omitzero"`
}

// Unchanged reports whether no exported API, package membership, or load error
// differences were observed for this module.
func (d *ModuleDiff) Unchanged() bool {
	return len(d.ChangedPackages) == 0 &&
		len(d.AddedPackages) == 0 &&
		len(d.RemovedPackages) == 0 &&
		len(d.OldBroken) == 0 &&
		len(d.NewBroken) == 0
}

// HasBreaking reports whether the module introduced incompatible API changes,
// removed reachable packages, or newly broken packages.
func (d *ModuleDiff) HasBreaking() bool {
	if len(d.RemovedPackages) > 0 || len(d.NewBroken) > 0 {
		return true
	}
	for _, pkg := range d.ChangedPackages {
		if len(pkg.Incompatible) > 0 {
			return true
		}
	}
	return false
}

// CompileError captures a compilation or type-check error in a workspace package
// along with the updated external modules it depends on (suspects for blame).
type CompileError struct {
	Package     string   `json:"package"`
	Module      string   `json:"module,omitzero"`
	Errors      []string `json:"errors"`
	SuspectDeps []string `json:"suspectDeps,omitzero"`
}

// Result holds targeted API diffs and optional workspace compilation diagnostics.
type Result struct {
	Modules       []ModuleDiff   `json:"modules,omitzero"`
	CompileErrors []CompileError `json:"compileErrors,omitzero"`
}

// ModuleByPath returns the ModuleDiff for modPath, if present.
func (r *Result) ModuleByPath(modPath string) (*ModuleDiff, bool) {
	if r == nil {
		return nil, false
	}
	for i := range r.Modules {
		if r.Modules[i].Path == modPath {
			return &r.Modules[i], true
		}
	}
	return nil, false
}

// BreakingModules returns sorted module paths that failed the requested check:
//   - if includeAPIDiff is false: modules blamed by CompileErrors (preferring
//     suspects that also have incompatible apidiff or are named in errors).
//   - if includeAPIDiff is true: all compile culprits plus any module with
//     ModuleDiff.HasBreaking().
func (r *Result) BreakingModules(includeAPIDiff bool) []string {
	if r == nil {
		return nil
	}
	apiBreaking := make(map[string]bool)
	for i := range r.Modules {
		if r.Modules[i].HasBreaking() {
			apiBreaking[r.Modules[i].Path] = true
		}
	}

	culprits := make(map[string]bool)
	if includeAPIDiff {
		maps.Copy(culprits, apiBreaking)
	}

	for _, ce := range r.CompileErrors {
		// Tier 1: suspects directly referenced in the compiler diagnostic text.
		var byText []string
		for _, dep := range ce.SuspectDeps {
			if mentionsModule(ce.Errors, dep) {
				byText = append(byText, dep)
			}
		}
		if len(byText) > 0 {
			for _, dep := range byText {
				culprits[dep] = true
			}
			continue
		}
		// Tier 2: suspects corroborated by an incompatible apidiff.
		var byAPI []string
		for _, dep := range ce.SuspectDeps {
			if apiBreaking[dep] {
				byAPI = append(byAPI, dep)
			}
		}
		if len(byAPI) > 0 {
			for _, dep := range byAPI {
				culprits[dep] = true
			}
			continue
		}
		// Tier 3: fall back to all updated dependencies imported by the broken package.
		for _, dep := range ce.SuspectDeps {
			culprits[dep] = true
		}
	}

	return slices.Sorted(maps.Keys(culprits))
}

// CompareOptions configures Compare.
type CompareOptions struct {
	RealDir          string
	RealWorkFile     string
	ShadowDir        string
	ShadowWorkFile   string
	WorkspaceRelDirs []string
	WorkspaceModules map[string]bool
	UpdatedModules   map[string][2]string // modPath -> [oldVersion, newVersion]
	RunAPIDiff       bool
	CheckCompile     bool
	Runner           toolchain.Runner
	Env              []string
}

const (
	depLoadMode = packages.NeedName |
		packages.NeedTypes |
		packages.NeedImports |
		packages.NeedDeps |
		packages.NeedModule

	compileLoadMode = packages.NeedName |
		packages.NeedTypes |
		packages.NeedImports |
		packages.NeedDeps |
		packages.NeedModule
)

// Compare runs targeted apidiff for reachable packages of UpdatedModules and/or
// checks whether workspace packages compile cleanly in ShadowDir.
func Compare(ctx context.Context, opts CompareOptions) (*Result, error) {
	if !opts.RunAPIDiff && !opts.CheckCompile {
		return nil, nil
	}

	baseEnv := opts.Env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}

	workPatterns := workspacePatterns(opts.ShadowWorkFile, opts.WorkspaceRelDirs)

	var (
		wg         sync.WaitGroup
		modDiffs   []ModuleDiff
		diffErr    error
		compileErr []CompileError
		chkErr     error
	)

	if opts.RunAPIDiff && len(opts.UpdatedModules) > 0 {
		wg.Go(func() {
			modDiffs, diffErr = computeModuleDiffs(ctx, opts, baseEnv, workPatterns)
		})
	}

	if opts.CheckCompile {
		wg.Go(func() {
			compileErr, chkErr = checkWorkspaceCompile(ctx, opts, baseEnv, workPatterns)
		})
	}

	wg.Wait()

	if diffErr != nil {
		return nil, diffErr
	}
	if chkErr != nil {
		return nil, chkErr
	}

	return &Result{
		Modules:       modDiffs,
		CompileErrors: compileErr,
	}, nil
}

func computeModuleDiffs(
	ctx context.Context,
	opts CompareOptions,
	baseEnv []string,
	workPatterns []string,
) ([]ModuleDiff, error) {
	realPatterns := workspacePatterns(opts.RealWorkFile, opts.WorkspaceRelDirs)

	var (
		wg      sync.WaitGroup
		oldRefs []toolchain.PackageRef
		newRefs []toolchain.PackageRef
		oldErr  error
		newErr  error
	)
	wg.Go(func() {
		oldRefs, oldErr = opts.Runner.ListReachablePackages(ctx, opts.RealDir, opts.RealWorkFile, realPatterns)
	})
	wg.Go(func() {
		newRefs, newErr = opts.Runner.ListReachablePackages(ctx, opts.ShadowDir, opts.ShadowWorkFile, workPatterns)
	})
	wg.Wait()
	if oldErr != nil {
		return nil, fmt.Errorf("list old reachable packages: %w", oldErr)
	}
	if newErr != nil {
		return nil, fmt.Errorf("list new reachable packages: %w", newErr)
	}

	oldImportSet := make(map[string]bool)
	newImportSet := make(map[string]bool)
	for _, ref := range oldRefs {
		if _, ok := opts.UpdatedModules[ref.ModulePath]; ok && !isInternalPackage(ref.ImportPath) {
			oldImportSet[ref.ImportPath] = true
		}
	}
	for _, ref := range newRefs {
		if _, ok := opts.UpdatedModules[ref.ModulePath]; ok && !isInternalPackage(ref.ImportPath) {
			newImportSet[ref.ImportPath] = true
		}
	}

	oldLoadPaths := slices.Sorted(maps.Keys(oldImportSet))
	newLoadPaths := slices.Sorted(maps.Keys(newImportSet))

	var (
		oldPkgs []*packages.Package
		newPkgs []*packages.Package
	)
	wg.Go(func() {
		if len(oldLoadPaths) == 0 {
			return
		}
		oldPkgs, oldErr = loadPackages(ctx, opts.RealDir, opts.RealWorkFile, baseEnv, depLoadMode, false, oldLoadPaths)
	})
	wg.Go(func() {
		if len(newLoadPaths) == 0 {
			return
		}
		newPkgs, newErr = loadPackages(ctx, opts.ShadowDir, opts.ShadowWorkFile, baseEnv, depLoadMode, false, newLoadPaths)
	})
	wg.Wait()
	if oldErr != nil {
		return nil, fmt.Errorf("load old packages for apidiff: %w", oldErr)
	}
	if newErr != nil {
		return nil, fmt.Errorf("load new packages for apidiff: %w", newErr)
	}

	return DiffLoadedPackages(opts.UpdatedModules, oldPkgs, newPkgs), nil
}

// DiffLoadedPackages compares already-loaded old and new packages belonging to
// updatedModules and produces deterministic ModuleDiff summaries.
func DiffLoadedPackages(
	updatedModules map[string][2]string,
	oldPkgs, newPkgs []*packages.Package,
) []ModuleDiff {
	oldByMod := groupByModule(oldPkgs, updatedModules)
	newByMod := groupByModule(newPkgs, updatedModules)

	modPaths := slices.Sorted(maps.Keys(updatedModules))
	diffs := make([]ModuleDiff, 0, len(modPaths))
	for _, modPath := range modPaths {
		vers := updatedModules[modPath]
		oldGood, oldBroken := splitBroken(oldByMod[modPath])
		newGood, newBroken := splitBroken(newByMod[modPath])

		var removed []string
		for _, imp := range slices.Sorted(maps.Keys(oldGood)) {
			if _, ok := newGood[imp]; !ok {
				removed = append(removed, imp)
			}
		}

		var added []string
		var changed []PackageDiff
		for _, imp := range slices.Sorted(maps.Keys(newGood)) {
			oldPkg, ok := oldGood[imp]
			if !ok {
				added = append(added, imp)
				continue
			}
			newPkg := newGood[imp]
			if oldPkg.Types == nil || newPkg.Types == nil {
				continue
			}
			rep := xapidiff.Changes(oldPkg.Types, newPkg.Types)
			if len(rep.Changes) == 0 {
				continue
			}
			var incompat, compat []string
			for _, ch := range rep.Changes {
				if ch.Compatible {
					compat = append(compat, ch.Message)
				} else {
					incompat = append(incompat, ch.Message)
				}
			}
			slices.Sort(incompat)
			slices.Sort(compat)
			changed = append(changed, PackageDiff{
				Path:         imp,
				Incompatible: incompat,
				Compatible:   compat,
			})
		}

		diffs = append(diffs, ModuleDiff{
			Path:            modPath,
			OldVersion:      vers[0],
			NewVersion:      vers[1],
			AddedPackages:   added,
			RemovedPackages: removed,
			ChangedPackages: changed,
			OldBroken:       oldBroken,
			NewBroken:       newBroken,
		})
	}
	return diffs
}

func checkWorkspaceCompile(
	ctx context.Context,
	opts CompareOptions,
	baseEnv []string,
	workPatterns []string,
) ([]CompileError, error) {
	pkgs, err := loadPackages(ctx, opts.ShadowDir, opts.ShadowWorkFile, baseEnv, compileLoadMode, true, workPatterns)
	if err != nil {
		return nil, fmt.Errorf("compile-check workspace: %w", err)
	}

	byPkg := make(map[string]CompileError)
	for _, pkg := range pkgs {
		if len(pkg.Errors) == 0 {
			continue
		}
		var modPath string
		if pkg.Module != nil {
			modPath = pkg.Module.Path
		}
		if len(opts.WorkspaceModules) > 0 && modPath != "" && !opts.WorkspaceModules[modPath] {
			continue
		}

		errMsgs := make([]string, 0, len(pkg.Errors))
		for _, e := range pkg.Errors {
			errMsgs = append(errMsgs, e.Error())
		}
		suspects := collectSuspectDeps(pkg, opts.UpdatedModules)

		existing, ok := byPkg[pkg.PkgPath]
		if !ok {
			byPkg[pkg.PkgPath] = CompileError{
				Package:     pkg.PkgPath,
				Module:      modPath,
				Errors:      errMsgs,
				SuspectDeps: suspects,
			}
			continue
		}
		existing.Errors = mergeUniqueStrings(existing.Errors, errMsgs)
		existing.SuspectDeps = mergeUniqueStrings(existing.SuspectDeps, suspects)
		byPkg[pkg.PkgPath] = existing
	}

	keys := slices.Sorted(maps.Keys(byPkg))
	out := make([]CompileError, len(keys))
	for i, k := range keys {
		out[i] = byPkg[k]
	}
	return out, nil
}

func collectSuspectDeps(root *packages.Package, updated map[string][2]string) []string {
	visited := make(map[*packages.Package]bool)
	suspects := make(map[string]bool)
	var walk func(p *packages.Package)
	walk = func(p *packages.Package) {
		if p == nil || visited[p] {
			return
		}
		visited[p] = true
		if p.Module != nil {
			if _, ok := updated[p.Module.Path]; ok {
				suspects[p.Module.Path] = true
			}
		}
		for _, imp := range p.Imports {
			walk(imp)
		}
	}
	walk(root)
	return slices.Sorted(maps.Keys(suspects))
}

func loadPackages(
	ctx context.Context,
	dir, workFile string,
	baseEnv []string,
	mode packages.LoadMode,
	tests bool,
	patterns []string,
) ([]*packages.Package, error) {
	cfg := &packages.Config{
		Context: ctx,
		Mode:    mode,
		Dir:     dir,
		Env:     setEnv(baseEnv, "GOWORK", cmp.Or(workFile, "off")),
		Tests:   tests,
	}
	return packages.Load(cfg, patterns...)
}

func workspacePatterns(workFile string, relDirs []string) []string {
	if workFile != "" {
		return []string{"work"}
	}
	if len(relDirs) == 0 || (len(relDirs) == 1 && relDirs[0] == ".") {
		return []string{"./..."}
	}
	out := make([]string, 0, len(relDirs))
	for _, d := range relDirs {
		if d == "." {
			out = append(out, "./...")
		} else {
			out = append(out, "./"+d+"/...")
		}
	}
	return out
}

func groupByModule(pkgs []*packages.Package, updated map[string][2]string) map[string][]*packages.Package {
	byMod := make(map[string][]*packages.Package, len(updated))
	for _, pkg := range pkgs {
		if pkg.Module == nil {
			continue
		}
		if _, ok := updated[pkg.Module.Path]; !ok {
			continue
		}
		byMod[pkg.Module.Path] = append(byMod[pkg.Module.Path], pkg)
	}
	return byMod
}

func splitBroken(pkgs []*packages.Package) (good map[string]*packages.Package, broken []BrokenPackage) {
	good = make(map[string]*packages.Package, len(pkgs))
	brokenByPath := make(map[string][]string)
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			msgs := make([]string, 0, len(pkg.Errors))
			for _, e := range pkg.Errors {
				msgs = append(msgs, e.Error())
			}
			brokenByPath[pkg.PkgPath] = mergeUniqueStrings(brokenByPath[pkg.PkgPath], msgs)
			continue
		}
		good[pkg.PkgPath] = pkg
	}
	for _, p := range slices.Sorted(maps.Keys(brokenByPath)) {
		broken = append(broken, BrokenPackage{
			Path:   p,
			Errors: brokenByPath[p],
		})
	}
	return good, broken
}

func isInternalPackage(importPath string) bool {
	return importPath == "internal" ||
		strings.HasPrefix(importPath, "internal/") ||
		strings.HasSuffix(importPath, "/internal") ||
		strings.Contains(importPath, "/internal/")
}

func mentionsModule(errs []string, modPath string) bool {
	base := modPath
	if idx := strings.LastIndexByte(modPath, '/'); idx >= 0 && idx+1 < len(modPath) {
		base = modPath[idx+1:]
	}
	qualPrefix := base + "."
	for _, e := range errs {
		if strings.Contains(e, modPath) || (base != "" && strings.Contains(e, qualPrefix)) {
			return true
		}
	}
	return false
}

func mergeUniqueStrings(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

func setEnv(base []string, key, val string) []string {
	out := make([]string, 0, len(base)+1)
	replaced := false
	entry := key + "=" + val
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			if !replaced {
				out = append(out, entry)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, entry)
	}
	return out
}
