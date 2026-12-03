// Package workspace loads Go modules from a VCS repository revision via
// go.work files, VCS tree walks, or explicit module directory lists.
package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"golang.org/x/mod/modfile"

	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/vcs"
)

// Mode selects how Go modules are loaded from a repository.
type Mode string

const (
	// ModeAuto uses ModeWork when a go.work file exists and falls back to ModeWalk.
	ModeAuto Mode = "auto"
	// ModeWork loads modules listed in a go.work file.
	ModeWork Mode = "work"
	// ModeWalk loads all tracked go.mod files in the VCS tree.
	ModeWalk Mode = "walk"
	// ModeModules loads an explicit list of repo-relative module directories.
	ModeModules Mode = "modules"
)

const (
	// DefaultWorkFile is the default Go workspace filename.
	DefaultWorkFile = "go.work"
	// GoModFile is the standard Go module definition filename.
	GoModFile = "go.mod"
	// GoSumFile is the standard Go module checksum filename.
	GoSumFile = "go.sum"
)

// Info describes the resolved workspace source used to load modules.
type Info struct {
	Mode Mode     `json:"mode"`
	File string   `json:"file,omitzero"`
	Dirs []string `json:"dirs,omitzero"`
}

// String returns a concise human-readable description of the resolved workspace.
func (i Info) String() string {
	switch i.Mode {
	case ModeWork:
		if i.File != "" {
			return string(ModeWork) + ":" + i.File
		}
		return string(ModeWork)
	default:
		return string(i.Mode)
	}
}

// Result holds the resolved workspace metadata and loaded modules.
type Result struct {
	Info    Info
	Modules []*modgraph.Module
}

// Loader loads Go modules at a given VCS revision.
type Loader interface {
	Load(ctx context.Context, v vcs.VCS, rev string) (Result, error)
}

// Parse parses a workspace specification string:
//   - "", "auto"
//   - "walk"
//   - "work" or "work:<file>"
//   - "modules:<dir1>,<dir2>,..."
func Parse(spec string) (Loader, error) {
	if spec == "" {
		return &AutoLoader{}, nil
	}
	modeStr, arg, hasArg := strings.Cut(spec, ":")
	switch Mode(modeStr) {
	case ModeAuto:
		if hasArg {
			return nil, fmt.Errorf("workspace mode %q does not accept an argument", ModeAuto)
		}
		return &AutoLoader{}, nil
	case ModeWalk:
		if hasArg {
			return nil, fmt.Errorf("workspace mode %q does not accept an argument", ModeWalk)
		}
		return &WalkLoader{}, nil
	case ModeWork:
		if hasArg && arg == "" {
			return nil, fmt.Errorf("workspace mode %q requires a non-empty file path after ':'", ModeWork)
		}
		return &WorkLoader{File: arg}, nil
	case ModeModules:
		if !hasArg || arg == "" {
			return nil, fmt.Errorf("workspace mode %q requires comma-separated module dirs (e.g. modules:a,b)", ModeModules)
		}
		rawDirs := strings.Split(arg, ",")
		for _, d := range rawDirs {
			if strings.TrimSpace(d) == "" {
				return nil, fmt.Errorf("workspace mode %q contains an empty directory entry", ModeModules)
			}
		}
		return &ModulesLoader{Dirs: rawDirs}, nil
	default:
		return nil, fmt.Errorf("invalid workspace %q (expected auto, walk, work[:file], or modules:dir,...)", spec)
	}
}

// AutoLoader uses WorkLoader when DefaultWorkFile exists at the target revision
// and falls back to WalkLoader otherwise.
type AutoLoader struct{}

// Load delegates to WorkLoader if go.work is present, else WalkLoader.
func (l *AutoLoader) Load(ctx context.Context, v vcs.VCS, rev string) (Result, error) {
	if data, err := v.ReadFile(ctx, rev, DefaultWorkFile); err == nil {
		mods, err := loadWorkBytes(ctx, v, rev, DefaultWorkFile, data)
		if err != nil {
			return Result{}, err
		}
		return Result{
			Info:    Info{Mode: ModeWork, File: DefaultWorkFile},
			Modules: mods,
		}, nil
	}
	return (&WalkLoader{}).Load(ctx, v, rev)
}

// WorkLoader loads modules listed in a go.work file.
type WorkLoader struct {
	File string
}

// Load parses File (default "go.work") at rev and loads each used module.
func (l *WorkLoader) Load(ctx context.Context, v vcs.VCS, rev string) (Result, error) {
	workFile := cmp.Or(l.File, DefaultWorkFile)
	data, err := v.ReadFile(ctx, rev, workFile)
	if err != nil {
		return Result{}, fmt.Errorf("read %s at %s: %w", workFile, rev, err)
	}
	mods, err := loadWorkBytes(ctx, v, rev, workFile, data)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Info:    Info{Mode: ModeWork, File: workFile},
		Modules: mods,
	}, nil
}

func loadWorkBytes(ctx context.Context, v vcs.VCS, rev, workFile string, data []byte) ([]*modgraph.Module, error) {
	wf, err := modfile.ParseWork(workFile, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", workFile, err)
	}

	workDir := path.Dir(path.Clean(filepath.ToSlash(workFile)))
	modDirs := make([]string, 0, len(wf.Use))
	for _, use := range wf.Use {
		rel := filepath.ToSlash(use.Path)
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return nil, fmt.Errorf("non-local path %q in %s", use.Path, workFile)
		}
		modDirs = append(modDirs, path.Clean(path.Join(workDir, rel)))
	}
	return readModules(ctx, v, rev, modDirs)
}

// WalkLoader loads all tracked go.mod files in the VCS tree at rev.
type WalkLoader struct{}

// Load lists tracked files at rev and parses every non-ignored go.mod file.
func (l *WalkLoader) Load(ctx context.Context, v vcs.VCS, rev string) (Result, error) {
	entries, err := v.ListFiles(ctx, rev, "")
	if err != nil {
		return Result{}, fmt.Errorf("list files at %s: %w", rev, err)
	}
	var modDirs []string
	for _, entry := range entries {
		if path.Base(entry.Path) != GoModFile {
			continue
		}
		modDir := path.Dir(entry.Path)
		if shouldSkipWalkDir(modDir) {
			continue
		}
		modDirs = append(modDirs, modDir)
	}
	mods, err := readModules(ctx, v, rev, modDirs)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Info:    Info{Mode: ModeWalk},
		Modules: mods,
	}, nil
}

// ModulesLoader loads an explicit list of repo-relative module directories.
type ModulesLoader struct {
	Dirs []string
}

// Load validates Dirs and reads go.mod from each directory at rev.
func (l *ModulesLoader) Load(ctx context.Context, v vcs.VCS, rev string) (Result, error) {
	if len(l.Dirs) == 0 {
		return Result{}, errors.New("workspace modules requires at least one directory")
	}
	modDirs := make([]string, 0, len(l.Dirs))
	for _, raw := range l.Dirs {
		rel := filepath.ToSlash(raw)
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return Result{}, fmt.Errorf("non-local module dir %q", raw)
		}
		modDirs = append(modDirs, path.Clean(rel))
	}
	mods, err := readModules(ctx, v, rev, modDirs)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Info:    Info{Mode: ModeModules, Dirs: modDirs},
		Modules: mods,
	}, nil
}

func readModules(ctx context.Context, v vcs.VCS, rev string, modDirs []string) ([]*modgraph.Module, error) {
	if len(modDirs) == 0 {
		return nil, nil
	}
	modules := make([]*modgraph.Module, len(modDirs))
	errs := make([]error, len(modDirs))

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, min(max(runtime.GOMAXPROCS(0), 1), 8))
	var wg sync.WaitGroup
	for i, dir := range modDirs {
		wg.Go(func() {
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			m, err := readModule(ctx, v, rev, dir)
			if err != nil {
				errs[i] = err
				cancel()
				return
			}
			modules[i] = m
		})
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(modules, func(a, b *modgraph.Module) int {
		return strings.Compare(a.Path, b.Path)
	})
	return modules, nil
}

func shouldSkipWalkDir(dir string) bool {
	if dir == "." {
		return false
	}
	for seg := range strings.SplitSeq(dir, "/") {
		if seg == "vendor" || seg == "testdata" || strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func readModule(ctx context.Context, v vcs.VCS, rev, modDir string) (*modgraph.Module, error) {
	modDir = path.Clean(modDir)
	goModPath := GoModFile
	if modDir != "." {
		goModPath = path.Join(modDir, GoModFile)
	}
	data, err := v.ReadFile(ctx, rev, goModPath)
	if err != nil {
		return nil, fmt.Errorf("read %s at %s: %w", goModPath, rev, err)
	}
	mf, err := modfile.ParseLax(goModPath, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", goModPath, err)
	}
	if mf.Module == nil || mf.Module.Mod.Path == "" {
		return nil, fmt.Errorf("%s: missing module directive", goModPath)
	}
	reqs := make([]modgraph.Require, 0, len(mf.Require))
	for _, r := range mf.Require {
		localReplaced := false
		for _, rep := range mf.Replace {
			if rep.New.Version == "" && rep.Old.Path == r.Mod.Path &&
				(rep.Old.Version == "" || rep.Old.Version == r.Mod.Version) {
				localReplaced = true
				break
			}
		}
		reqs = append(reqs, modgraph.Require{
			Path:          r.Mod.Path,
			Version:       r.Mod.Version,
			Indirect:      r.Indirect,
			LocalReplaced: localReplaced,
		})
	}
	return &modgraph.Module{
		Path:     mf.Module.Mod.Path,
		Dir:      modDir,
		Requires: reqs,
	}, nil
}
