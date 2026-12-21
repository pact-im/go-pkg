package apidiff

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	xapidiff "golang.org/x/exp/apidiff"
	"golang.org/x/mod/module"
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

// VersionPair records a module's version before and after an upgrade.
type VersionPair struct {
	Old string
	New string
}

// CompareOptions configures Compare.
type CompareOptions struct {
	RealDir          string
	RealWorkFile     string
	ShadowDir        string
	ShadowWorkFile   string
	WorkspaceRelDirs []string
	WorkspaceModules map[string]bool
	UpdatedModules   map[string]VersionPair
	RunAPIDiff       bool
	CheckCompile     bool
	Runner           toolchain.Runner
	Env              []string
}

const pkgLoadMode = packages.NeedName |
	packages.NeedTypes |
	packages.NeedImports |
	packages.NeedDeps |
	packages.NeedModule

type loadTarget struct {
	relDir   string
	dir      string
	workFile string
	patterns []string
}

func buildLoadTargets(baseDir, workFile string, relDirs []string) []loadTarget {
	if workFile != "" {
		return []loadTarget{{
			relDir:   ".",
			dir:      baseDir,
			workFile: workFile,
			patterns: []string{"work"},
		}}
	}
	if len(relDirs) == 0 {
		return []loadTarget{{
			relDir:   ".",
			dir:      baseDir,
			patterns: []string{"./..."},
		}}
	}
	targets := make([]loadTarget, 0, len(relDirs))
	for _, relDir := range relDirs {
		dir := baseDir
		if relDir != "." {
			dir = filepath.Join(baseDir, filepath.FromSlash(relDir))
		}
		targets = append(targets, loadTarget{
			relDir:   relDir,
			dir:      dir,
			patterns: []string{"./..."},
		})
	}
	return targets
}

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

	var (
		wg         sync.WaitGroup
		modDiffs   []ModuleDiff
		diffErr    error
		compileErr []CompileError
		chkErr     error
	)

	if opts.RunAPIDiff && len(opts.UpdatedModules) > 0 {
		wg.Go(func() {
			modDiffs, diffErr = computeModuleDiffs(ctx, opts, baseEnv)
		})
	}

	if opts.CheckCompile {
		wg.Go(func() {
			compileErr, chkErr = checkWorkspaceCompile(ctx, opts, baseEnv)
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
) ([]ModuleDiff, error) {
	realTargets := buildLoadTargets(opts.RealDir, opts.RealWorkFile, opts.WorkspaceRelDirs)
	shadowTargets := buildLoadTargets(opts.ShadowDir, opts.ShadowWorkFile, opts.WorkspaceRelDirs)

	var (
		wg       sync.WaitGroup
		oldByDir map[string]map[string]bool
		newByDir map[string]map[string]bool
		oldErr   error
		newErr   error
	)
	wg.Go(func() {
		oldByDir, oldErr = listUpdatedImportsByTarget(ctx, opts.Runner, realTargets, opts.UpdatedModules)
	})
	wg.Go(func() {
		newByDir, newErr = listUpdatedImportsByTarget(ctx, opts.Runner, shadowTargets, opts.UpdatedModules)
	})
	wg.Wait()
	if oldErr != nil {
		return nil, fmt.Errorf("list old reachable packages: %w", oldErr)
	}
	if newErr != nil {
		return nil, fmt.Errorf("list new reachable packages: %w", newErr)
	}

	newReachable := make(map[string]bool)
	for _, imps := range newByDir {
		maps.Copy(newReachable, imps)
	}

	var (
		oldPkgs []*packages.Package
		newPkgs []*packages.Package
	)
	wg.Go(func() {
		oldPkgs, oldErr = loadTargetImports(ctx, realTargets, oldByDir, nil, baseEnv)
	})
	wg.Go(func() {
		// Probe oldByDir packages in shadow too so packages that still exist in
		// the upgraded module (but are no longer transitively imported) are diffed
		// instead of falsely flagged as removed.
		probeByDir := make(map[string]map[string]bool, len(shadowTargets))
		for _, t := range shadowTargets {
			combined := make(map[string]bool)
			maps.Copy(combined, newByDir[t.relDir])
			maps.Copy(combined, oldByDir[t.relDir])
			probeByDir[t.relDir] = combined
		}
		newPkgs, newErr = loadTargetImports(ctx, shadowTargets, probeByDir, newReachable, baseEnv)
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

func listUpdatedImportsByTarget(
	ctx context.Context,
	runner toolchain.Runner,
	targets []loadTarget,
	updated map[string]VersionPair,
) (map[string]map[string]bool, error) {
	byDir := make(map[string]map[string]bool, len(targets))
	for _, t := range targets {
		refs, err := runner.ListReachablePackages(ctx, t.dir, t.workFile, t.patterns)
		if err != nil {
			return nil, err
		}
		imps := make(map[string]bool)
		for _, ref := range refs {
			if _, ok := updated[ref.ModulePath]; ok && !isInternalPackage(ref.ImportPath) {
				imps[ref.ImportPath] = true
			}
		}
		byDir[t.relDir] = imps
	}
	return byDir, nil
}

func loadTargetImports(
	ctx context.Context,
	targets []loadTarget,
	importsByDir map[string]map[string]bool,
	mustKeep map[string]bool,
	baseEnv []string,
) ([]*packages.Package, error) {
	loaded := make(map[string]bool)
	var out []*packages.Package
	for _, t := range targets {
		var paths []string
		for _, p := range slices.Sorted(maps.Keys(importsByDir[t.relDir])) {
			if !loaded[p] {
				paths = append(paths, p)
			}
		}
		if len(paths) == 0 {
			continue
		}
		pkgs, err := loadPackages(ctx, t.dir, t.workFile, baseEnv, pkgLoadMode, false, paths)
		if err != nil {
			return nil, err
		}
		for _, pkg := range pkgs {
			if mustKeep != nil && !mustKeep[pkg.PkgPath] && isMissingPackage(pkg) {
				continue
			}
			if !loaded[pkg.PkgPath] {
				loaded[pkg.PkgPath] = true
				out = append(out, pkg)
			}
		}
	}
	return out, nil
}

func isMissingPackage(pkg *packages.Package) bool {
	if len(pkg.Errors) == 0 {
		return false
	}
	for _, e := range pkg.Errors {
		msg := e.Msg
		if strings.Contains(msg, "no required module provides package") ||
			strings.Contains(msg, "cannot find package") ||
			strings.Contains(msg, "is not in std") ||
			strings.Contains(msg, "matched no packages") {
			continue
		}
		return false
	}
	return true
}

// DiffLoadedPackages compares already-loaded old and new packages belonging to
// updatedModules and produces deterministic ModuleDiff summaries.
func DiffLoadedPackages(
	updatedModules map[string]VersionPair,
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

		oldBrokenSet := make(map[string]bool, len(oldBroken))
		for _, bp := range oldBroken {
			oldBrokenSet[bp.Path] = true
		}
		newBrokenSet := make(map[string]bool, len(newBroken))
		for _, bp := range newBroken {
			newBrokenSet[bp.Path] = true
		}

		var removed []string
		for _, imp := range slices.Sorted(maps.Keys(oldGood)) {
			if _, ok := newGood[imp]; !ok && !newBrokenSet[imp] {
				removed = append(removed, imp)
			}
		}

		var added []string
		var changed []PackageDiff
		for _, imp := range slices.Sorted(maps.Keys(newGood)) {
			oldPkg, ok := oldGood[imp]
			if !ok {
				if !oldBrokenSet[imp] {
					added = append(added, imp)
				}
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
			OldVersion:      vers.Old,
			NewVersion:      vers.New,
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
) ([]CompileError, error) {
	targets := buildLoadTargets(opts.ShadowDir, opts.ShadowWorkFile, opts.WorkspaceRelDirs)

	byPkg := make(map[string]CompileError)
	for _, t := range targets {
		pkgs, err := loadPackages(ctx, t.dir, t.workFile, baseEnv, pkgLoadMode, true, t.patterns)
		if err != nil {
			return nil, fmt.Errorf("compile-check workspace: %w", err)
		}

		// Visit the full import graph so compile errors inside imported
		// dependencies (which leave workspace packages IllTyped with empty
		// Errors) are captured and blamed accurately.
		packages.Visit(pkgs, func(pkg *packages.Package) bool {
			if len(pkg.Errors) == 0 {
				return true
			}
			var modPath string
			if pkg.Module != nil {
				modPath = pkg.Module.Path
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
					Errors:      mergeUniqueStrings(nil, errMsgs),
					SuspectDeps: suspects,
				}
				return true
			}
			existing.Errors = mergeUniqueStrings(existing.Errors, errMsgs)
			existing.SuspectDeps = mergeUniqueStrings(existing.SuspectDeps, suspects)
			byPkg[pkg.PkgPath] = existing
			return true
		}, nil)
	}

	keys := slices.Sorted(maps.Keys(byPkg))
	out := make([]CompileError, len(keys))
	for i, k := range keys {
		out[i] = byPkg[k]
	}
	return out, nil
}

func collectSuspectDeps(root *packages.Package, updated map[string]VersionPair) []string {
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
		Env:     toolchain.SetEnv(baseEnv, "GOWORK", cmp.Or(workFile, "off")),
		Tests:   tests,
	}
	return packages.Load(cfg, patterns...)
}

func groupByModule(pkgs []*packages.Package, updated map[string]VersionPair) map[string][]*packages.Package {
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
	prefix, _, ok := module.SplitPathVersion(modPath)
	if !ok || prefix == "" {
		prefix = modPath
	}
	base := prefix
	if idx := strings.LastIndexByte(prefix, '/'); idx >= 0 && idx+1 < len(prefix) {
		base = prefix[idx+1:]
	}
	for _, e := range errs {
		if strings.Contains(e, modPath) || containsQualifiedIdent(e, base) {
			return true
		}
	}
	return false
}

func containsQualifiedIdent(msg, ident string) bool {
	if ident == "" {
		return false
	}
	needle := ident + "."
	offset := 0
	for {
		idx := strings.Index(msg[offset:], needle)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		if pos == 0 {
			return true
		}
		prev, _ := utf8.DecodeLastRuneInString(msg[:pos])
		if !isIdentRune(prev) {
			return true
		}
		offset = pos + len(needle)
	}
}

func isIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func mergeUniqueStrings(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}
