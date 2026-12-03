// Package workspace loads Go modules from a VCS repository revision via
// go.work files or VCS tree walks.
package workspace

import (
	"cmp"
	"context"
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
)

// DefaultWorkFile is the default Go workspace filename.
const DefaultWorkFile = "go.work"

// Loader loads Go modules at a given VCS revision.
type Loader interface {
	Name() string
	Load(ctx context.Context, v vcs.VCS, rev string) ([]*modgraph.Module, error)
}

// New returns a Loader for mode (ModeAuto, ModeWork, or ModeWalk).
// If workFile is non-empty, ModeWork and ModeAuto read that repo-relative work
// file instead of DefaultWorkFile.
func New(mode Mode, workFile string) (Loader, error) {
	switch mode {
	case "", ModeAuto:
		return &AutoLoader{WorkFile: workFile}, nil
	case ModeWork:
		return &WorkLoader{WorkFile: workFile}, nil
	case ModeWalk:
		return &WalkLoader{}, nil
	default:
		return nil, fmt.Errorf("unknown workspace mode %q (expected auto, work, or walk)", mode)
	}
}

// AutoLoader uses WorkLoader when a work file exists at the target revision and
// falls back to WalkLoader otherwise.
type AutoLoader struct {
	WorkFile string
}

// Name returns "auto".
func (l *AutoLoader) Name() string { return string(ModeAuto) }

// Load delegates to WorkLoader if a go.work file is present, else WalkLoader.
func (l *AutoLoader) Load(ctx context.Context, v vcs.VCS, rev string) ([]*modgraph.Module, error) {
	workFile := cmp.Or(l.WorkFile, DefaultWorkFile)
	if data, err := v.ReadFile(ctx, rev, workFile); err == nil {
		return loadWorkBytes(ctx, v, rev, workFile, data)
	} else if l.WorkFile != "" {
		return nil, fmt.Errorf("configured work file %q not found at %s: %w", workFile, rev, err)
	}
	return (&WalkLoader{}).Load(ctx, v, rev)
}

// WorkLoader loads modules listed in a go.work file.
type WorkLoader struct {
	WorkFile string
}

// Name returns "work".
func (l *WorkLoader) Name() string { return string(ModeWork) }

// Load parses WorkFile (default "go.work") at rev and loads each used module.
func (l *WorkLoader) Load(ctx context.Context, v vcs.VCS, rev string) ([]*modgraph.Module, error) {
	workFile := cmp.Or(l.WorkFile, DefaultWorkFile)
	data, err := v.ReadFile(ctx, rev, workFile)
	if err != nil {
		return nil, fmt.Errorf("read %s at %s: %w", workFile, rev, err)
	}
	return loadWorkBytes(ctx, v, rev, workFile, data)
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

// Name returns "walk".
func (l *WalkLoader) Name() string { return string(ModeWalk) }

// Load lists tracked files at rev and parses every non-ignored go.mod file.
func (l *WalkLoader) Load(ctx context.Context, v vcs.VCS, rev string) ([]*modgraph.Module, error) {
	entries, err := v.ListFiles(ctx, rev, "")
	if err != nil {
		return nil, fmt.Errorf("list files at %s: %w", rev, err)
	}
	var modDirs []string
	for _, entry := range entries {
		if path.Base(entry.Path) != "go.mod" {
			continue
		}
		modDir := path.Dir(entry.Path)
		if shouldSkipWalkDir(modDir) {
			continue
		}
		modDirs = append(modDirs, modDir)
	}
	return readModules(ctx, v, rev, modDirs)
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
	goModPath := "go.mod"
	if modDir != "." {
		goModPath = path.Join(modDir, "go.mod")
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
