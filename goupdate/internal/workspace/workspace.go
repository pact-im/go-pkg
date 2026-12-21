package workspace

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"go.pact.im/x/atomicfile"
)

// Standard Go workspace and module filenames.
const (
	DefaultWorkFile = "go.work"
	GoModFile       = "go.mod"
	GoSumFile       = "go.sum"
)

// Mode selects how Go modules are discovered.
type Mode string

const (
	// ModeAuto checks GOWORK, then searches upward for go.work, then go.mod.
	ModeAuto Mode = "auto"
	// ModeWork loads modules listed in a go.work file.
	ModeWork Mode = "work"
	// ModeWalk discovers all go.mod files beneath the target directory.
	ModeWalk Mode = "walk"
	// ModeModules loads an explicit list of module directories.
	ModeModules Mode = "modules"
)

// Spec describes a parsed workspace selection specification.
type Spec struct {
	Mode Mode
	File string
	Dirs []string
}

// ParseSpec parses a -workspace specification string:
//   - "", "auto"
//   - "walk"
//   - "work" or "work:<file>"
//   - "modules:<dir1>,<dir2>,..."
func ParseSpec(raw string) (Spec, error) {
	if raw == "" {
		return Spec{Mode: ModeAuto}, nil
	}
	modeStr, arg, hasArg := strings.Cut(raw, ":")
	switch Mode(modeStr) {
	case ModeAuto:
		if hasArg {
			return Spec{}, &SpecError{Raw: raw, Mode: ModeAuto, Code: SpecUnexpectedArg}
		}
		return Spec{Mode: ModeAuto}, nil
	case ModeWalk:
		if hasArg {
			return Spec{}, &SpecError{Raw: raw, Mode: ModeWalk, Code: SpecUnexpectedArg}
		}
		return Spec{Mode: ModeWalk}, nil
	case ModeWork:
		if hasArg && arg == "" {
			return Spec{}, &SpecError{Raw: raw, Mode: ModeWork, Code: SpecEmptyWorkFile}
		}
		return Spec{Mode: ModeWork, File: arg}, nil
	case ModeModules:
		if !hasArg || arg == "" {
			return Spec{}, &SpecError{Raw: raw, Mode: ModeModules, Code: SpecMissingModules}
		}
		var dirs []string
		for p := range strings.SplitSeq(arg, ",") {
			trimmed := strings.TrimSpace(p)
			if trimmed == "" {
				return Spec{}, &SpecError{Raw: raw, Mode: ModeModules, Code: SpecEmptyModuleDir}
			}
			dirs = append(dirs, trimmed)
		}
		return Spec{Mode: ModeModules, Dirs: dirs}, nil
	default:
		return Spec{}, &SpecError{Raw: raw, Mode: Mode(modeStr), Code: SpecInvalidMode}
	}
}

// Info describes the resolved workspace source.
type Info struct {
	Mode Mode     `json:"mode"`
	File string   `json:"file,omitzero"`
	Dirs []string `json:"dirs,omitzero"`
}

// String returns a concise human-readable label for Info.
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

// Require records a single require entry parsed from a module's go.mod.
type Require struct {
	Path          string
	Version       string
	Indirect      bool
	Replaced      bool
	LocalReplaced bool
}

// LocalReplace records a local filesystem replace directive in a go.mod or go.work file.
type LocalReplace struct {
	OldPath    string
	OldVersion string
	RawTarget  string
	AbsTarget  string
}

type workReplaceRule struct {
	oldPath    string
	oldVersion string
}

// Module represents a single Go module in a workspace.
type Module struct {
	Path          string
	RelDir        string // slash-separated relative to Workspace.Root ("." for root)
	AbsDir        string
	GoVersion     string
	Requires      []Require
	LocalReplaces []LocalReplace
}

// Workspace holds the discovered workspace metadata and parsed modules.
type Workspace struct {
	Root              string
	WorkFile          string // absolute path to go.work (empty when not in workspace mode)
	WorkRel           string // slash-separated path of WorkFile relative to Root
	Info              Info
	Modules           []*Module
	ByPath            map[string]*Module
	ByRelDir          map[string]*Module
	WorkLocalReplaces []LocalReplace
	workReplaces      []workReplaceRule
}

// Load discovers the workspace or single module starting from dir using spec and env.
func Load(dir string, spec Spec, env []string) (*Workspace, error) {
	startDir, err := absClean(cmp.Or(dir, "."))
	if err != nil {
		return nil, fmt.Errorf("resolve directory %q: %w", dir, err)
	}

	var workFile string
	var modDirs []string
	var info Info

	switch spec.Mode {
	case "", ModeAuto:
		workFile, modDirs, info, err = discoverAuto(startDir, env)
	case ModeWork:
		wf := cmp.Or(spec.File, DefaultWorkFile)
		if !filepath.IsAbs(wf) {
			wf = filepath.Join(startDir, filepath.FromSlash(wf))
		}
		workFile, err = absClean(wf)
		if err == nil {
			modDirs, err = parseWorkModuleDirs(workFile)
		}
		info = Info{Mode: ModeWork, File: relDisplay(startDir, workFile)}
	case ModeWalk:
		modDirs, err = walkModuleDirs(startDir)
		info = Info{Mode: ModeWalk}
	case ModeModules:
		seen := make(map[string]bool, len(spec.Dirs))
		modDirs = make([]string, 0, len(spec.Dirs))
		for _, d := range spec.Dirs {
			p := d
			if !filepath.IsAbs(p) {
				p = filepath.Join(startDir, filepath.FromSlash(p))
			}
			abs, aerr := absClean(p)
			if aerr != nil {
				return nil, fmt.Errorf("resolve module dir %q: %w", d, aerr)
			}
			if seen[abs] {
				continue
			}
			seen[abs] = true
			modDirs = append(modDirs, abs)
		}
		info = Info{Mode: ModeModules, Dirs: slices.Clone(spec.Dirs)}
	default:
		return nil, &SpecError{Mode: spec.Mode, Code: SpecInvalidMode}
	}
	if err != nil {
		return nil, err
	}
	if len(modDirs) == 0 {
		return nil, &NoModulesError{}
	}

	return buildWorkspace(workFile, modDirs, info)
}

func discoverAuto(startDir string, env []string) (workFile string, modDirs []string, info Info, err error) {
	if gowork, ok := lookupEnv(env, "GOWORK"); ok {
		switch gowork {
		case "off":
			return discoverSingleModule(startDir)
		case "", "auto":
			// Fall through to upward search.
		default:
			wf := gowork
			if !filepath.IsAbs(wf) {
				wf = filepath.Join(startDir, filepath.FromSlash(wf))
			}
			wf, err = absClean(wf)
			if err != nil {
				return "", nil, Info{}, fmt.Errorf("resolve GOWORK %q: %w", gowork, err)
			}
			modDirs, err = parseWorkModuleDirs(wf)
			if err != nil {
				return "", nil, Info{}, err
			}
			return wf, modDirs, Info{Mode: ModeWork, File: relDisplay(startDir, wf)}, nil
		}
	}

	if wf, ok := findUpward(startDir, DefaultWorkFile); ok {
		modDirs, err = parseWorkModuleDirs(wf)
		if err != nil {
			return "", nil, Info{}, err
		}
		return wf, modDirs, Info{Mode: ModeWork, File: relDisplay(startDir, wf)}, nil
	}

	return discoverSingleModule(startDir)
}

func discoverSingleModule(startDir string) (workFile string, modDirs []string, info Info, err error) {
	goMod, ok := findUpward(startDir, GoModFile)
	if !ok {
		return "", nil, Info{}, &NoModulesError{Dir: startDir}
	}
	modDir := filepath.Dir(goMod)
	return "", []string{modDir}, Info{Mode: ModeModules, Dirs: []string{"."}}, nil
}

func parseWorkModuleDirs(workFile string) ([]string, error) {
	data, err := os.ReadFile(workFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", workFile, err)
	}
	wf, err := modfile.ParseWork(workFile, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", workFile, err)
	}
	workDir := filepath.Dir(workFile)
	seen := make(map[string]bool, len(wf.Use))
	dirs := make([]string, 0, len(wf.Use))
	for _, u := range wf.Use {
		p := filepath.FromSlash(u.Path)
		if !filepath.IsAbs(p) {
			p = filepath.Join(workDir, p)
		}
		abs, err := absClean(p)
		if err != nil {
			return nil, fmt.Errorf("resolve use %q in %s: %w", u.Path, workFile, err)
		}
		if seen[abs] {
			continue
		}
		seen[abs] = true
		dirs = append(dirs, abs)
	}
	return dirs, nil
}

func walkModuleDirs(rootDir string) ([]string, error) {
	var dirs []string
	err := filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if p != rootDir && shouldSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == GoModFile {
			dirs = append(dirs, filepath.Dir(p))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", rootDir, err)
	}
	slices.Sort(dirs)
	return slices.Compact(dirs), nil
}

func buildWorkspace(workFile string, modDirs []string, info Info) (*Workspace, error) {
	anchors := make([]string, 0, len(modDirs)+1)
	anchors = append(anchors, modDirs...)
	if workFile != "" {
		anchors = append(anchors, filepath.Dir(workFile))
	}
	root := commonAncestorDir(anchors)

	var (
		workRel           string
		workLocalReplaces []LocalReplace
		workReplaces      []workReplaceRule
	)
	if workFile != "" {
		rel, err := filepath.Rel(root, workFile)
		if err != nil {
			return nil, fmt.Errorf("relative path for %s: %w", workFile, err)
		}
		workRel = filepath.ToSlash(rel)
		workLocalReplaces, workReplaces, err = parseWorkReplaces(workFile)
		if err != nil {
			return nil, err
		}
	}

	ws := &Workspace{
		Root:              root,
		WorkFile:          workFile,
		WorkRel:           workRel,
		Info:              info,
		Modules:           make([]*Module, 0, len(modDirs)),
		ByPath:            make(map[string]*Module, len(modDirs)),
		ByRelDir:          make(map[string]*Module, len(modDirs)),
		WorkLocalReplaces: workLocalReplaces,
		workReplaces:      workReplaces,
	}

	for _, dir := range modDirs {
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return nil, fmt.Errorf("relative path for %s: %w", dir, err)
		}
		relSlash := path.Clean(filepath.ToSlash(rel))
		mod, err := parseModule(dir, relSlash)
		if err != nil {
			return nil, err
		}
		ws.Modules = append(ws.Modules, mod)
	}

	slices.SortFunc(ws.Modules, func(a, b *Module) int {
		return cmp.Compare(a.RelDir, b.RelDir)
	})
	for _, m := range ws.Modules {
		ws.ByPath[m.Path] = m
		ws.ByRelDir[m.RelDir] = m
	}
	return ws, nil
}

// Reload re-parses every go.mod file (and optional go.work) in ws from disk in place.
func (w *Workspace) Reload() error {
	if w.WorkFile != "" {
		localReplaces, replaces, err := parseWorkReplaces(w.WorkFile)
		if err != nil {
			return err
		}
		w.WorkLocalReplaces = localReplaces
		w.workReplaces = replaces
	}
	clear(w.ByPath)
	clear(w.ByRelDir)
	for i, m := range w.Modules {
		reloaded, err := parseModule(m.AbsDir, m.RelDir)
		if err != nil {
			return err
		}
		w.Modules[i] = reloaded
		w.ByPath[reloaded.Path] = reloaded
		w.ByRelDir[reloaded.RelDir] = reloaded
	}
	return nil
}

// IsWorkReplaced reports whether w's go.work file replaces modPath at ver.
func (w *Workspace) IsWorkReplaced(modPath, ver string) bool {
	for _, r := range w.workReplaces {
		if r.oldPath == modPath && (r.oldVersion == "" || r.oldVersion == ver) {
			return true
		}
	}
	return false
}

// RelDirs returns the sorted list of module relative directories in w.
func (w *Workspace) RelDirs() []string {
	out := make([]string, len(w.Modules))
	for i, m := range w.Modules {
		out[i] = m.RelDir
	}
	return out
}

// LocalReplaceLayers partitions modules into topological layers such that if
// module B locally replaces module A, A appears in an earlier layer than B.
// Running go mod tidy concurrently within each layer avoids races where B reads
// A/go.mod while A/go.mod is being written.
func (w *Workspace) LocalReplaceLayers(subset map[string]bool) [][]*Module {
	var selected []*Module
	for _, m := range w.Modules {
		if subset != nil && !subset[m.RelDir] {
			continue
		}
		selected = append(selected, m)
	}
	if len(selected) == 0 {
		return nil
	}

	byAbs := make(map[string]*Module, len(selected))
	for _, m := range selected {
		byAbs[m.AbsDir] = m
	}

	// Edge A -> B means A must be processed before B (B locally replaces A).
	dependents := make(map[string][]string, len(selected))
	inDegree := make(map[string]int, len(selected))
	for _, m := range selected {
		inDegree[m.RelDir] = 0
	}
	for _, b := range selected {
		seenDep := make(map[string]bool)
		for _, rep := range b.LocalReplaces {
			a, ok := byAbs[rep.AbsTarget]
			if !ok || a.RelDir == b.RelDir || seenDep[a.RelDir] {
				continue
			}
			seenDep[a.RelDir] = true
			dependents[a.RelDir] = append(dependents[a.RelDir], b.RelDir)
			inDegree[b.RelDir]++
		}
	}

	var layers [][]*Module
	remaining := len(selected)
	done := make(map[string]bool, len(selected))

	for remaining > 0 {
		var ready []*Module
		for _, m := range selected {
			if !done[m.RelDir] && inDegree[m.RelDir] == 0 {
				ready = append(ready, m)
			}
		}
		if len(ready) == 0 {
			// Cycle fallback: emit remaining modules as sequential single-module
			// layers so cyclic replace targets are never tidied concurrently.
			for _, m := range selected {
				if !done[m.RelDir] {
					layers = append(layers, []*Module{m})
					done[m.RelDir] = true
				}
			}
			break
		}
		layers = append(layers, ready)
		for _, m := range ready {
			done[m.RelDir] = true
			remaining--
			for _, dep := range dependents[m.RelDir] {
				inDegree[dep]--
			}
		}
	}
	return layers
}

// LocalReplaceDependents returns the transitive closure of changedDirs plus any
// workspace module that locally replaces a module in that set.
func (w *Workspace) LocalReplaceDependents(changedDirs []string) map[string]bool {
	byAbs := make(map[string]string, len(w.Modules))
	for _, m := range w.Modules {
		byAbs[m.AbsDir] = m.RelDir
	}

	// reverse[A] = modules B that locally replace A.
	reverse := make(map[string][]string)
	for _, b := range w.Modules {
		for _, rep := range b.LocalReplaces {
			if aRel, ok := byAbs[rep.AbsTarget]; ok && aRel != b.RelDir {
				reverse[aRel] = append(reverse[aRel], b.RelDir)
			}
		}
	}

	dirty := make(map[string]bool, len(changedDirs))
	queue := make([]string, 0, len(changedDirs))
	for _, d := range changedDirs {
		if !dirty[d] {
			dirty[d] = true
			queue = append(queue, d)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range reverse[cur] {
			if !dirty[dep] {
				dirty[dep] = true
				queue = append(queue, dep)
			}
		}
	}
	return dirty
}

// RewriteRequires updates required module versions in goModPath using modfile
// directly in memory. Replaced requirements are never modified.
func RewriteRequires(goModPath string, updates map[string]string) (bool, error) {
	return editFileBytes(goModPath, func(orig []byte) ([]byte, bool, error) {
		return rewriteRequiresBytes(goModPath, orig, updates)
	})
}

func rewriteRequiresBytes(filename string, orig []byte, updates map[string]string) ([]byte, bool, error) {
	return editGoModBytes(filename, orig, func(mf *modfile.File) (bool, error) {
		changed := false
		for _, req := range mf.Require {
			if isReplaced(mf.Replace, req.Mod.Path, req.Mod.Version) {
				continue
			}
			target, ok := updates[req.Mod.Path]
			if !ok || req.Mod.Version == target {
				continue
			}
			if err := mf.AddRequire(req.Mod.Path, target); err != nil {
				return false, fmt.Errorf("update require %s in %s: %w", req.Mod.Path, filename, err)
			}
			changed = true
		}
		return changed, nil
	})
}

// AddRequires adds or updates the given module@version requirements in
// goModPath in memory (used by -all mode for transitive upgrades). Replaced
// requirements are never modified.
func AddRequires(goModPath string, updates map[string]string) (bool, error) {
	return editFileBytes(goModPath, func(orig []byte) ([]byte, bool, error) {
		return addRequiresBytes(goModPath, orig, updates)
	})
}

func addRequiresBytes(filename string, orig []byte, updates map[string]string) ([]byte, bool, error) {
	return editGoModBytes(filename, orig, func(mf *modfile.File) (bool, error) {
		existing := make(map[string]string, len(mf.Require))
		for _, req := range mf.Require {
			existing[req.Mod.Path] = req.Mod.Version
		}

		changed := false
		for _, modPath := range slices.Sorted(maps.Keys(updates)) {
			target := updates[modPath]
			if isReplaced(mf.Replace, modPath, existing[modPath]) {
				continue
			}
			if existing[modPath] == target {
				continue
			}
			if err := mf.AddRequire(modPath, target); err != nil {
				return false, fmt.Errorf("add require %s@%s in %s: %w", modPath, target, filename, err)
			}
			changed = true
		}
		return changed, nil
	})
}

// SetGoVersion updates the go directive in goModPath in memory.
func SetGoVersion(goModPath, goVer string) (oldVer string, changed bool, err error) {
	changed, err = editFileBytes(goModPath, func(orig []byte) ([]byte, bool, error) {
		var out []byte
		var ch bool
		oldVer, out, ch, err = setGoVersionBytes(goModPath, orig, goVer)
		return out, ch, err
	})
	return oldVer, changed, err
}

func setGoVersionBytes(filename string, orig []byte, goVer string) (oldVer string, out []byte, changed bool, err error) {
	out, changed, err = editGoModBytes(filename, orig, func(mf *modfile.File) (bool, error) {
		if mf.Go != nil {
			oldVer = mf.Go.Version
		}
		if oldVer == goVer {
			return false, nil
		}
		if err := mf.AddGoStmt(goVer); err != nil {
			return false, fmt.Errorf("set go %s in %s: %w", goVer, filename, err)
		}
		return true, nil
	})
	return oldVer, out, changed, err
}

func editGoModBytes(filename string, orig []byte, mutate func(mf *modfile.File) (bool, error)) ([]byte, bool, error) {
	mf, err := modfile.Parse(filename, orig, nil)
	if err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", filename, err)
	}
	changed, err := mutate(mf)
	if err != nil || !changed {
		return nil, false, err
	}
	mf.Cleanup()
	formatted, err := mf.Format()
	if err != nil {
		return nil, false, fmt.Errorf("format %s: %w", filename, err)
	}
	return formatted, true, nil
}

func editFileBytes(path string, transform func(orig []byte) ([]byte, bool, error)) (bool, error) {
	orig, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", path, err)
	}
	updated, changed, err := transform(orig)
	if err != nil || !changed {
		return false, err
	}
	if err := atomicfile.WriteFile(path, updated, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// SetWorkGoVersion updates the go directive in a go.work file in memory.
func SetWorkGoVersion(workPath, goVer string) (bool, error) {
	return editFileBytes(workPath, func(orig []byte) ([]byte, bool, error) {
		return setWorkGoVersionBytes(workPath, orig, goVer)
	})
}

func setWorkGoVersionBytes(filename string, orig []byte, goVer string) ([]byte, bool, error) {
	wf, err := modfile.ParseWork(filename, orig, nil)
	if err != nil {
		return nil, false, fmt.Errorf("parse %s: %w", filename, err)
	}
	if wf.Go != nil && wf.Go.Version == goVer {
		return nil, false, nil
	}
	if err := wf.AddGoStmt(goVer); err != nil {
		return nil, false, fmt.Errorf("set go %s in %s: %w", goVer, filename, err)
	}
	wf.Cleanup()
	return modfile.Format(wf.Syntax), true, nil
}

func parseModule(absDir, relDir string) (*Module, error) {
	goModPath := filepath.Join(absDir, GoModFile)
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", goModPath, err)
	}
	return parseModuleBytes(absDir, relDir, goModPath, data)
}

func parseModuleBytes(absDir, relDir, goModPath string, data []byte) (*Module, error) {
	mf, err := modfile.Parse(goModPath, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", goModPath, err)
	}
	if mf.Module == nil || mf.Module.Mod.Path == "" {
		return nil, &MissingModuleDirectiveError{Path: goModPath}
	}

	var goVer string
	if mf.Go != nil {
		goVer = mf.Go.Version
	}

	var localReplaces []LocalReplace
	for _, rep := range mf.Replace {
		if rep.New.Version != "" {
			continue
		}
		target := filepath.FromSlash(rep.New.Path)
		if !filepath.IsAbs(target) {
			target = filepath.Join(absDir, target)
		}
		absTarget, err := absClean(target)
		if err != nil {
			absTarget = filepath.Clean(target)
		}
		localReplaces = append(localReplaces, LocalReplace{
			OldPath:    rep.Old.Path,
			OldVersion: rep.Old.Version,
			RawTarget:  rep.New.Path,
			AbsTarget:  absTarget,
		})
	}

	reqs := make([]Require, 0, len(mf.Require))
	for _, r := range mf.Require {
		reqs = append(reqs, Require{
			Path:          r.Mod.Path,
			Version:       r.Mod.Version,
			Indirect:      r.Indirect,
			Replaced:      isReplaced(mf.Replace, r.Mod.Path, r.Mod.Version),
			LocalReplaced: isLocallyReplaced(mf.Replace, r.Mod.Path, r.Mod.Version),
		})
	}

	return &Module{
		Path:          mf.Module.Mod.Path,
		RelDir:        relDir,
		AbsDir:        absDir,
		GoVersion:     goVer,
		Requires:      reqs,
		LocalReplaces: localReplaces,
	}, nil
}

func parseWorkReplaces(workFile string) ([]LocalReplace, []workReplaceRule, error) {
	data, err := os.ReadFile(workFile)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", workFile, err)
	}
	return parseWorkReplacesBytes(workFile, data)
}

func parseWorkReplacesBytes(workFile string, data []byte) ([]LocalReplace, []workReplaceRule, error) {
	wf, err := modfile.ParseWork(workFile, data, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s: %w", workFile, err)
	}
	workDir := filepath.Dir(workFile)
	var localReplaces []LocalReplace
	var rules []workReplaceRule
	for _, rep := range wf.Replace {
		rules = append(rules, workReplaceRule{
			oldPath:    rep.Old.Path,
			oldVersion: rep.Old.Version,
		})
		if rep.New.Version != "" {
			continue
		}
		target := filepath.FromSlash(rep.New.Path)
		if !filepath.IsAbs(target) {
			target = filepath.Join(workDir, target)
		}
		absTarget, err := absClean(target)
		if err != nil {
			absTarget = filepath.Clean(target)
		}
		localReplaces = append(localReplaces, LocalReplace{
			OldPath:    rep.Old.Path,
			OldVersion: rep.Old.Version,
			RawTarget:  rep.New.Path,
			AbsTarget:  absTarget,
		})
	}
	return localReplaces, rules, nil
}

func isReplaced(replaces []*modfile.Replace, modPath, ver string) bool {
	for _, rep := range replaces {
		if rep.Old.Path == modPath && (rep.Old.Version == "" || rep.Old.Version == ver) {
			return true
		}
	}
	return false
}

func isLocallyReplaced(replaces []*modfile.Replace, modPath, ver string) bool {
	for _, rep := range replaces {
		if rep.New.Version == "" && rep.Old.Path == modPath &&
			(rep.Old.Version == "" || rep.Old.Version == ver) {
			return true
		}
	}
	return false
}

func findUpward(startDir, name string) (string, bool) {
	dir := filepath.Clean(startDir)
	for {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func absClean(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	return filepath.Clean(abs), nil
}

func relDisplay(base, target string) string {
	if rel, err := filepath.Rel(base, target); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(target)
}

func lookupEnv(env []string, key string) (string, bool) {
	var val string
	found := false
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(k, key) {
			val = v
			found = true
		}
	}
	return val, found
}

func shouldSkipDir(name string) bool {
	switch name {
	case ".git", ".hg", ".jj", ".svn", "vendor", "testdata", "node_modules":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func commonAncestorDir(dirs []string) string {
	if len(dirs) == 0 {
		return "."
	}
	ancestor := filepath.Clean(dirs[0])
	for _, d := range dirs[1:] {
		ancestor = commonTwoDirs(ancestor, filepath.Clean(d))
	}
	return ancestor
}

func commonTwoDirs(a, b string) string {
	cur := a
	for {
		rel, err := filepath.Rel(cur, b)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}
