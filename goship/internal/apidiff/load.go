package apidiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
	"golang.org/x/tools/go/packages"

	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/workspace"
)

const loadMode = packages.NeedName |
	packages.NeedFiles |
	packages.NeedImports |
	packages.NeedDeps |
	packages.NeedTypes |
	packages.NeedModule

// RepoSource identifies a VCS repository and its target revision for apidiff.
type RepoSource struct {
	VCS    vcs.VCS
	NewRev string
}

// ModuleRequest specifies a module to compare between OldRev and a batch’s
// target revision.
type ModuleRequest struct {
	Repo   string
	Path   string
	Dir    string
	OldRev string
}

// CompareRepos compares modules across one or more repositories against their
// respective OldRevs. Cross-repository workspace dependencies are materialized
// into the temporary go.work so packages.Load resolves them locally.
func CompareRepos(
	ctx context.Context,
	repos map[string]RepoSource,
	reqs []ModuleRequest,
	workspaceByRepo map[string][]string,
) (map[string]ModuleDiff, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	if len(repos) == 1 {
		for repoName, src := range repos {
			return CompareBatch(ctx, src.VCS, src.NewRev, reqs, workspaceByRepo[repoName])
		}
	}

	// Group requests by owning repository.
	byRepo := make(map[string][]ModuleRequest)
	for _, req := range reqs {
		byRepo[req.Repo] = append(byRepo[req.Repo], req)
	}

	results := make(map[string]ModuleDiff, len(reqs))
	for repoName, repoReqs := range byRepo {
		src, ok := repos[repoName]
		if !ok {
			return nil, fmt.Errorf("unknown repository %q in apidiff request", repoName)
		}
		diffs, err := compareRepoWithPeers(ctx, repoName, src, repoReqs, repos, workspaceByRepo)
		if err != nil {
			return nil, err
		}
		maps.Copy(results, diffs)
	}
	return results, nil
}

func compareRepoWithPeers(
	ctx context.Context,
	repoName string,
	src RepoSource,
	reqs []ModuleRequest,
	allRepos map[string]RepoSource,
	workspaceByRepo map[string][]string,
) (map[string]ModuleDiff, error) {
	resolvedNew, err := src.VCS.ResolveRev(ctx, src.NewRev)
	if err != nil {
		return nil, fmt.Errorf("resolve %s in %s: %w", src.NewRev, repoName, err)
	}
	newID := resolvedNew.ID

	oldIDByRev := make(map[string]string)
	dirsByCommit := make(map[string]map[string]bool)
	addDir := func(commitID, dir string) {
		clean := vcs.CleanRelPath(dir)
		if dirsByCommit[commitID] == nil {
			dirsByCommit[commitID] = make(map[string]bool)
		}
		dirsByCommit[commitID][clean] = true
	}

	for _, req := range reqs {
		oldID, ok := oldIDByRev[req.OldRev]
		if !ok {
			res, err := src.VCS.ResolveRev(ctx, req.OldRev)
			if err != nil {
				return nil, fmt.Errorf("resolve %s in %s: %w", req.OldRev, repoName, err)
			}
			oldID = res.ID
			oldIDByRev[req.OldRev] = oldID
		}
		if oldID == newID {
			continue
		}
		addDir(oldID, req.Dir)
		addDir(newID, req.Dir)
	}

	type commitResult struct {
		pkgsByDir map[string][]*packages.Package
		err       error
	}
	loaded := make(map[string]commitResult, len(dirsByCommit))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, min(max(runtime.GOMAXPROCS(0), 1), 4))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	for commitID, dirSet := range dirsByCommit {
		modDirs := slices.Sorted(maps.Keys(dirSet))
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			pkgsByDir, err := loadCommitModulesWithPeers(
				ctx, repoName, src.VCS, commitID, modDirs, allRepos, workspaceByRepo,
			)
			mu.Lock()
			loaded[commitID] = commitResult{pkgsByDir: pkgsByDir, err: err}
			mu.Unlock()
			if err != nil {
				cancel()
			}
		})
	}
	wg.Wait()

	for commitID, res := range loaded {
		if res.err != nil {
			return nil, fmt.Errorf("load packages for %s at %s: %w", repoName, commitID, res.err)
		}
	}

	results := make(map[string]ModuleDiff, len(reqs))
	for _, req := range reqs {
		cleanDir := vcs.CleanRelPath(req.Dir)
		oldID := oldIDByRev[req.OldRev]
		if oldID == newID {
			results[req.Path] = ModuleDiff{}
			continue
		}
		results[req.Path] = DiffPackages(loaded[oldID].pkgsByDir[cleanDir], loaded[newID].pkgsByDir[cleanDir])
	}
	return results, nil
}

func loadCommitModulesWithPeers(
	ctx context.Context,
	repoName string,
	v vcs.VCS,
	rev string,
	modDirs []string,
	allRepos map[string]RepoSource,
	workspaceByRepo map[string][]string,
) (_ map[string][]*packages.Package, retErr error) {
	tmpRoot, err := os.MkdirTemp("", "goship-apidiff-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer func() {
		retErr = errors.Join(retErr, os.RemoveAll(tmpRoot))
	}()

	if realRoot, err := filepath.EvalSymlinks(tmpRoot); err == nil {
		tmpRoot = realRoot
	}

	selfRoot := filepath.Join(tmpRoot, "self")
	if err := os.MkdirAll(selfRoot, vcs.DirPerm); err != nil {
		return nil, err
	}
	if err := materializeCommit(ctx, v, rev, selfRoot, modDirs, workspaceByRepo[repoName]); err != nil {
		return nil, err
	}

	var presentDirs []string
	addPresent := func(subRoot, relPrefix string, dirs []string) {
		seen := make(map[string]bool)
		for _, d := range dirs {
			clean := vcs.CleanRelPath(d)
			if seen[clean] {
				continue
			}
			seen[clean] = true
			goModPath := filepath.Join(subRoot, filepath.FromSlash(clean), workspace.GoModFile)
			if clean == "." {
				goModPath = filepath.Join(subRoot, workspace.GoModFile)
			}
			if _, err := os.Stat(goModPath); err == nil {
				if clean == "." {
					presentDirs = append(presentDirs, relPrefix)
				} else {
					presentDirs = append(presentDirs, relPrefix+"/"+clean)
				}
			}
		}
	}
	addPresent(selfRoot, "self", append(slices.Clone(modDirs), workspaceByRepo[repoName]...))

	for peerName, peerSrc := range allRepos {
		if peerName == repoName || len(workspaceByRepo[peerName]) == 0 {
			continue
		}
		peerRoot := filepath.Join(tmpRoot, "peers", peerName)
		if err := os.MkdirAll(peerRoot, vcs.DirPerm); err != nil {
			return nil, err
		}
		if err := materializeCommit(ctx, peerSrc.VCS, peerSrc.NewRev, peerRoot, nil, workspaceByRepo[peerName]); err != nil {
			return nil, err
		}
		addPresent(peerRoot, "peers/"+peerName, workspaceByRepo[peerName])
	}
	slices.Sort(presentDirs)

	env := append(os.Environ(), "GOWORK=off")
	if len(presentDirs) > 0 {
		workPath := filepath.Join(tmpRoot, workspace.DefaultWorkFile)
		var buf bytes.Buffer
		if goVer := maxWorkspaceGoVersion(tmpRoot, presentDirs); goVer != "" {
			fmt.Fprintf(&buf, "go %s\n\n", goVer)
		}
		buf.WriteString("use (\n")
		for _, d := range presentDirs {
			fmt.Fprintf(&buf, "\t./%s\n", d)
		}
		buf.WriteString(")\n")
		if err := os.WriteFile(workPath, buf.Bytes(), vcs.FilePerm); err == nil {
			env = append(os.Environ(), "GOWORK="+workPath)
		}
	}

	out := make(map[string][]*packages.Package, len(modDirs))
	for _, modDir := range modDirs {
		targetDir := selfRoot
		if modDir != "." {
			targetDir = filepath.Join(selfRoot, filepath.FromSlash(modDir))
		}
		if _, err := os.Stat(filepath.Join(targetDir, workspace.GoModFile)); err != nil {
			out[modDir] = nil
			continue
		}
		cfg := &packages.Config{
			Context: ctx,
			Mode:    loadMode,
			Dir:     targetDir,
			Env:     env,
		}
		pkgs, err := packages.Load(cfg, "./...")
		if err != nil {
			return nil, fmt.Errorf("load %s at %s: %w", modDir, rev, err)
		}
		for _, pkg := range pkgs {
			if len(pkg.Errors) > 0 {
				return nil, fmt.Errorf("load %s (%s) at %s: %v", modDir, pkg.PkgPath, rev, pkg.Errors[0])
			}
		}
		out[modDir] = pkgs
	}
	return out, nil
}

// Compare loads exported packages for modDir at oldRev and newRev via v and
// returns their API diff. workspaceDirs lists all repo-relative module dirs so
// intra-workspace dependencies resolve locally without hitting a remote proxy.
func Compare(
	ctx context.Context,
	v vcs.VCS,
	oldRev, newRev, modDir string,
	workspaceDirs []string,
) (ModuleDiff, error) {
	diffs, err := CompareBatch(ctx, v, newRev, []ModuleRequest{{
		Path:   modDir,
		Dir:    modDir,
		OldRev: oldRev,
	}}, workspaceDirs)
	if err != nil {
		return ModuleDiff{}, err
	}
	return diffs[modDir], nil
}

// CompareBatch compares multiple modules against their respective OldRevs in a
// single batched pass. Each unique commit revision is exported and loaded at
// most once, and distinct commits are loaded concurrently.
func CompareBatch(
	ctx context.Context,
	v vcs.VCS,
	newRev string,
	reqs []ModuleRequest,
	workspaceDirs []string,
) (map[string]ModuleDiff, error) {
	if len(reqs) == 0 {
		return nil, nil
	}

	resolvedNew, err := v.ResolveRev(ctx, newRev)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", newRev, err)
	}
	newID := resolvedNew.ID

	// Resolve each unique OldRev to its canonical commit ID so tags pointing to
	// the same commit share a single export and packages.Load pass.
	oldIDByRev := make(map[string]string)
	dirsByCommit := make(map[string]map[string]bool)
	addDir := func(commitID, dir string) {
		clean := vcs.CleanRelPath(dir)
		if dirsByCommit[commitID] == nil {
			dirsByCommit[commitID] = make(map[string]bool)
		}
		dirsByCommit[commitID][clean] = true
	}

	for _, req := range reqs {
		oldID, ok := oldIDByRev[req.OldRev]
		if !ok {
			res, err := v.ResolveRev(ctx, req.OldRev)
			if err != nil {
				return nil, fmt.Errorf("resolve %s: %w", req.OldRev, err)
			}
			oldID = res.ID
			oldIDByRev[req.OldRev] = oldID
		}
		if oldID == newID {
			continue
		}
		addDir(oldID, req.Dir)
		addDir(newID, req.Dir)
	}

	// Load packages for each unique commit concurrently with bounded parallelism.
	type commitResult struct {
		pkgsByDir map[string][]*packages.Package
		err       error
	}
	loaded := make(map[string]commitResult, len(dirsByCommit))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, min(max(runtime.GOMAXPROCS(0), 1), 4))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	for commitID, dirSet := range dirsByCommit {
		modDirs := slices.Sorted(maps.Keys(dirSet))
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			pkgsByDir, err := loadCommitModules(ctx, v, commitID, modDirs, workspaceDirs)
			mu.Lock()
			loaded[commitID] = commitResult{pkgsByDir: pkgsByDir, err: err}
			mu.Unlock()
			if err != nil {
				cancel()
			}
		})
	}
	wg.Wait()

	for commitID, res := range loaded {
		if res.err != nil {
			return nil, fmt.Errorf("load packages at %s: %w", commitID, res.err)
		}
	}

	results := make(map[string]ModuleDiff, len(reqs))
	for _, req := range reqs {
		cleanDir := vcs.CleanRelPath(req.Dir)
		oldID := oldIDByRev[req.OldRev]
		if oldID == newID {
			results[req.Path] = ModuleDiff{}
			continue
		}
		oldPkgs := loaded[oldID].pkgsByDir[cleanDir]
		newPkgs := loaded[newID].pkgsByDir[cleanDir]
		results[req.Path] = DiffPackages(oldPkgs, newPkgs)
	}
	return results, nil
}

func loadCommitModules(
	ctx context.Context,
	v vcs.VCS,
	rev string,
	modDirs []string,
	workspaceDirs []string,
) (_ map[string][]*packages.Package, retErr error) {
	tmpRoot, err := os.MkdirTemp("", "goship-apidiff-*")
	if err != nil {
		return nil, fmt.Errorf("create temp dir: %w", err)
	}
	defer func() {
		retErr = errors.Join(retErr, os.RemoveAll(tmpRoot))
	}()

	if realRoot, err := filepath.EvalSymlinks(tmpRoot); err == nil {
		tmpRoot = realRoot
	}

	if err := materializeCommit(ctx, v, rev, tmpRoot, modDirs, workspaceDirs); err != nil {
		return nil, err
	}

	// Collect all workspace modules that exist at rev for go.work.
	seenDir := make(map[string]bool)
	var presentDirs []string
	for _, d := range append(slices.Clone(modDirs), workspaceDirs...) {
		clean := vcs.CleanRelPath(d)
		if seenDir[clean] {
			continue
		}
		seenDir[clean] = true
		goModPath := filepath.Join(tmpRoot, filepath.FromSlash(clean), workspace.GoModFile)
		if clean == "." {
			goModPath = filepath.Join(tmpRoot, workspace.GoModFile)
		}
		if _, err := os.Stat(goModPath); err == nil {
			presentDirs = append(presentDirs, clean)
		}
	}
	slices.Sort(presentDirs)

	env := append(os.Environ(), "GOWORK=off")
	workDir := tmpRoot
	if len(presentDirs) > 0 {
		workPath := filepath.Join(tmpRoot, workspace.DefaultWorkFile)
		var buf bytes.Buffer
		if goVer := maxWorkspaceGoVersion(tmpRoot, presentDirs); goVer != "" {
			fmt.Fprintf(&buf, "go %s\n\n", goVer)
		}
		buf.WriteString("use (\n")
		for _, d := range presentDirs {
			if d == "." {
				buf.WriteString("\t.\n")
			} else {
				fmt.Fprintf(&buf, "\t./%s\n", d)
			}
		}
		buf.WriteString(")\n")
		if err := os.WriteFile(workPath, buf.Bytes(), vcs.FilePerm); err == nil {
			env = append(os.Environ(), "GOWORK="+workPath)
		}
	}

	patterns := make([]string, 0, len(modDirs))
	absToRel := make(map[string]string, len(modDirs))
	for _, d := range modDirs {
		if d == "." {
			patterns = append(patterns, "./...")
			absToRel[filepath.Clean(tmpRoot)] = "."
		} else {
			patterns = append(patterns, "./"+d+"/...")
			absToRel[filepath.Clean(filepath.Join(tmpRoot, filepath.FromSlash(d)))] = d
		}
	}

	cfg := &packages.Config{
		Context: ctx,
		Mode:    loadMode,
		Dir:     workDir,
		Env:     env,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, err
	}

	byDir := make(map[string][]*packages.Package, len(modDirs))
	for _, pkg := range pkgs {
		if pkg.Module == nil || pkg.Module.Dir == "" {
			continue
		}
		modAbs := filepath.Clean(pkg.Module.Dir)
		if rel, ok := absToRel[modAbs]; ok {
			byDir[rel] = append(byDir[rel], pkg)
		}
	}
	return byDir, nil
}

func materializeCommit(
	ctx context.Context,
	v vcs.VCS,
	rev, tmpRoot string,
	modDirs, workspaceDirs []string,
) (retErr error) {
	if exp, ok := v.(vcs.Exporter); ok {
		return exp.Export(ctx, rev, tmpRoot)
	}

	root, err := os.OpenRoot(tmpRoot)
	if err != nil {
		return fmt.Errorf("open temp workspace root: %w", err)
	}
	defer func() {
		retErr = errors.Join(retErr, root.Close())
	}()

	seenDir := make(map[string]bool)
	for _, d := range slices.Concat(modDirs, workspaceDirs) {
		clean := vcs.CleanRelPath(d)
		if seenDir[clean] {
			continue
		}
		seenDir[clean] = true
		entries, err := v.ListFiles(ctx, rev, clean)
		if err != nil || len(entries) == 0 {
			continue
		}
		for _, e := range entries {
			data, err := v.ReadFile(ctx, rev, e.Path)
			if err != nil {
				return fmt.Errorf("read %s@%s: %w", e.Path, rev, err)
			}
			if err := vcs.WriteRootFile(root, e.Path, data); err != nil {
				return fmt.Errorf("materialize %s: %w", e.Path, err)
			}
		}
	}
	return nil
}

func maxWorkspaceGoVersion(tmpRoot string, dirs []string) string {
	var best string
	for _, d := range dirs {
		goModPath := filepath.Join(tmpRoot, filepath.FromSlash(d), workspace.GoModFile)
		if d == "." {
			goModPath = filepath.Join(tmpRoot, workspace.GoModFile)
		}
		data, err := os.ReadFile(goModPath)
		if err != nil {
			continue
		}
		f, err := modfile.ParseLax(goModPath, data, nil)
		if err != nil || f.Go == nil || f.Go.Version == "" {
			continue
		}
		if best == "" || semver.Compare("v"+f.Go.Version, "v"+best) > 0 {
			best = f.Go.Version
		}
	}
	return best
}
