package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"

	"go.pact.im/x/atomicfile"
)

// Shadow is an isolated hardlink-backed projection of a real Workspace inside a
// temporary directory. Source files are hard-linked (with copy fallback across
// filesystems) while go.mod, go.sum, and go.work are copied so the real tree is
// never mutated during planning.
type Shadow struct {
	Real                *Workspace
	Workspace           *Workspace
	TempDir             string
	externalReplaces    map[string][]LocalReplace
	origModBytes        map[string][]byte
	baseShadowModBytes  map[string][]byte
	workExternalReplace []LocalReplace
	origWorkBytes       []byte
	baseShadowWorkBytes []byte
}

// NewShadow creates a temporary hard-linked shadow workspace for orig.
func NewShadow(orig *Workspace) (_ *Shadow, retErr error) {
	tmpDir, err := os.MkdirTemp("", "goupdate-shadow-*")
	if err != nil {
		return nil, fmt.Errorf("create shadow workspace: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(tmpDir); err == nil {
		tmpDir = resolved
	}
	defer func() {
		if retErr != nil {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	// Collect all module directories so mirroring a parent module skips nested
	// submodules (which are mirrored on their own pass).
	modAbsSet := make(map[string]bool, len(orig.Modules))
	for _, m := range orig.Modules {
		modAbsSet[m.AbsDir] = true
	}

	// Never hard-link the active go.work file (even with a custom name such as
	// go.work.example) or its companion .sum file.
	mutableAbs := make(map[string]bool, 2)
	if orig.WorkFile != "" {
		mutableAbs[orig.WorkFile] = true
		mutableAbs[orig.WorkFile+".sum"] = true
	}

	for _, m := range orig.Modules {
		dstDir := tmpDir
		if m.RelDir != "." {
			dstDir = filepath.Join(tmpDir, filepath.FromSlash(m.RelDir))
		}
		if err := mirrorModuleDir(m.AbsDir, dstDir, modAbsSet, mutableAbs); err != nil {
			return nil, fmt.Errorf("mirror module %s: %w", m.RelDir, err)
		}
	}

	var shadowWorkFile string
	if orig.WorkFile != "" {
		shadowWorkFile = filepath.Join(tmpDir, filepath.FromSlash(orig.WorkRel))
		if err := copyFile(orig.WorkFile, shadowWorkFile); err != nil {
			return nil, fmt.Errorf("copy %s: %w", orig.WorkRel, err)
		}
		if err := copyFile(orig.WorkFile+".sum", shadowWorkFile+".sum"); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("copy %s.sum: %w", orig.WorkRel, err)
		}
	}

	extReplaces := make(map[string][]LocalReplace)
	origModBytes := make(map[string][]byte)
	baseShadowModBytes := make(map[string][]byte)
	for _, m := range orig.Modules {
		var ext []LocalReplace
		for _, rep := range m.LocalReplaces {
			if isMirroredPath(rep.AbsTarget, orig.Modules) {
				continue
			}
			ext = append(ext, rep)
		}
		if len(ext) == 0 {
			continue
		}
		extReplaces[m.RelDir] = ext
		realModPath := filepath.Join(m.AbsDir, GoModFile)
		origBytes, err := os.ReadFile(realModPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", realModPath, err)
		}
		origModBytes[m.RelDir] = origBytes

		shadowModPath := filepath.Join(tmpDir, filepath.FromSlash(joinRel(m.RelDir, GoModFile)))
		if err := rewriteLocalReplaceTargets(shadowModPath, ext, true); err != nil {
			return nil, err
		}
		shadowBytes, err := os.ReadFile(shadowModPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", shadowModPath, err)
		}
		baseShadowModBytes[m.RelDir] = shadowBytes
	}

	var (
		workExtReplaces     []LocalReplace
		origWorkBytes       []byte
		baseShadowWorkBytes []byte
	)
	if shadowWorkFile != "" {
		for _, rep := range orig.WorkLocalReplaces {
			if isMirroredPath(rep.AbsTarget, orig.Modules) {
				continue
			}
			workExtReplaces = append(workExtReplaces, rep)
		}
		if len(workExtReplaces) > 0 {
			origWorkBytes, err = os.ReadFile(orig.WorkFile)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", orig.WorkFile, err)
			}
			if err := rewriteWorkLocalReplaceTargets(shadowWorkFile, workExtReplaces, true); err != nil {
				return nil, err
			}
			baseShadowWorkBytes, err = os.ReadFile(shadowWorkFile)
			if err != nil {
				return nil, fmt.Errorf("read %s: %w", shadowWorkFile, err)
			}
		}
	}

	shadowModDirs := make([]string, len(orig.Modules))
	for i, m := range orig.Modules {
		if m.RelDir == "." {
			shadowModDirs[i] = tmpDir
		} else {
			shadowModDirs[i] = filepath.Join(tmpDir, filepath.FromSlash(m.RelDir))
		}
	}
	shadowWS, err := buildWorkspace(shadowWorkFile, shadowModDirs, orig.Info)
	if err != nil {
		return nil, fmt.Errorf("load shadow workspace: %w", err)
	}

	return &Shadow{
		Real:                orig,
		Workspace:           shadowWS,
		TempDir:             tmpDir,
		externalReplaces:    extReplaces,
		origModBytes:        origModBytes,
		baseShadowModBytes:  baseShadowModBytes,
		workExternalReplace: workExtReplaces,
		origWorkBytes:       origWorkBytes,
		baseShadowWorkBytes: baseShadowWorkBytes,
	}, nil
}

// Snapshot captures the current state of the shadow workspace's go.mod/go.sum
// (and optional go.work) files.
func (s *Shadow) Snapshot() (*Snapshot, error) {
	return TakeSnapshot(s.Workspace.Root, s.Workspace.RelDirs(), s.Workspace.WorkRel)
}

// FinalSnapshot captures the shadow workspace state with any external local
// replace paths restored to their original relative spellings so DiffFiles
// produces exact bytes ready to apply to the real workspace.
func (s *Shadow) FinalSnapshot() (*Snapshot, error) {
	snap, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	if len(s.externalReplaces) == 0 && len(s.workExternalReplace) == 0 {
		return snap, nil
	}
	for relDir, ext := range s.externalReplaces {
		mf := snap.Modules[relDir]
		if bytes.Equal(mf.GoMod, s.baseShadowModBytes[relDir]) {
			mf.GoMod = bytes.Clone(s.origModBytes[relDir])
		} else {
			restored, err := restoreExternalReplaceBytes(joinRel(relDir, GoModFile), mf.GoMod, ext)
			if err != nil {
				return nil, err
			}
			mf.GoMod = restored
		}
		snap.Modules[relDir] = mf
	}
	if len(s.workExternalReplace) > 0 && snap.HasWork {
		if bytes.Equal(snap.WorkFile, s.baseShadowWorkBytes) {
			snap.WorkFile = bytes.Clone(s.origWorkBytes)
		} else {
			restored, err := restoreWorkExternalReplaceBytes(snap.WorkRel, snap.WorkFile, s.workExternalReplace)
			if err != nil {
				return nil, err
			}
			snap.WorkFile = restored
		}
	}
	snap.Digest = computeSnapshotDigest(snap)
	return snap, nil
}

// Reset restores the shadow workspace's mutable files (go.mod, go.sum, go.work)
// from snap in place without recreating source-file hard links.
func (s *Shadow) Reset(snap *Snapshot) (retErr error) {
	root, err := os.OpenRoot(s.Workspace.Root)
	if err != nil {
		return fmt.Errorf("open shadow root: %w", err)
	}
	defer func() {
		retErr = errors.Join(retErr, root.Close())
	}()

	af := atomicfile.InRoot(root)
	if snap.HasWork {
		if err := af.WriteFile(snap.WorkRel, snap.WorkFile, 0o644); err != nil {
			return err
		}
		// Remove any stale go.work.sum generated during an earlier attempt.
		_ = root.Remove(snap.WorkRel + ".sum")
	}

	for _, relDir := range snap.RelDirs {
		mf := snap.Modules[relDir]
		if err := af.WriteFile(joinRel(relDir, GoModFile), mf.GoMod, 0o644); err != nil {
			return err
		}
		sumRel := joinRel(relDir, GoSumFile)
		if mf.HasGoSum {
			if err := af.WriteFile(sumRel, mf.GoSum, 0o644); err != nil {
				return err
			}
		} else if err := root.Remove(sumRel); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale %s: %w", sumRel, err)
		}
	}
	return s.Workspace.Reload()
}

// Close deletes the temporary shadow directory.
func (s *Shadow) Close() error {
	if s == nil || s.TempDir == "" {
		return nil
	}
	return os.RemoveAll(s.TempDir)
}

// Apply writes or removes the planned FileChanges atomically inside realRoot
// using os.Root to prevent path traversal outside realRoot.
func Apply(realRoot string, changes []FileChange) (retErr error) {
	if len(changes) == 0 {
		return nil
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return fmt.Errorf("open workspace root %s: %w", realRoot, err)
	}
	defer func() {
		retErr = errors.Join(retErr, root.Close())
	}()

	af := atomicfile.InRoot(root)
	for _, ch := range changes {
		if !ch.ExistsAfter {
			if err := root.Remove(ch.RelPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove %s: %w", ch.RelPath, err)
			}
			continue
		}
		if err := af.WriteFile(ch.RelPath, ch.After, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", ch.RelPath, err)
		}
	}
	return nil
}

func mirrorModuleDir(srcRoot, dstRoot string, modAbsSet, mutableAbs map[string]bool) error {
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(srcRoot, func(srcPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if srcPath == srcRoot {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if isSkippedShadowDir(name) || modAbsSet[srcPath] {
				return filepath.SkipDir
			}
			rel, err := filepath.Rel(srcRoot, srcPath)
			if err != nil {
				return err
			}
			return os.MkdirAll(filepath.Join(dstRoot, rel), 0o755)
		}

		rel, err := filepath.Rel(srcRoot, srcPath)
		if err != nil {
			return err
		}
		dstPath := filepath.Join(dstRoot, rel)

		if d.Type()&os.ModeSymlink != 0 {
			return mirrorSymlink(srcPath, dstPath)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if isMutableGoFile(name) || mutableAbs[srcPath] {
			return copyFile(srcPath, dstPath)
		}
		if err := os.Link(srcPath, dstPath); err == nil {
			return nil
		}
		return copyFile(srcPath, dstPath)
	})
}

func mirrorSymlink(srcPath, dstPath string) error {
	target, err := os.Readlink(srcPath)
	if err != nil {
		return nil // skip unreadable symlink
	}
	if err := os.Symlink(target, dstPath); err == nil {
		return nil
	}
	// Fallback on systems without symlink privileges: copy target if regular file.
	info, err := os.Stat(srcPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	return copyFile(srcPath, dstPath)
}

func isSkippedShadowDir(name string) bool {
	switch name {
	case ".git", ".hg", ".jj", ".svn", "node_modules":
		return true
	}
	return false
}

func isMutableGoFile(name string) bool {
	switch name {
	case GoModFile, GoSumFile, DefaultWorkFile, DefaultWorkFile + ".sum":
		return true
	}
	return false
}

func copyFile(src, dst string) (retErr error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		retErr = errors.Join(retErr, in.Close())
	}()

	// Unlink any pre-existing entry at dst before creating a fresh inode so
	// copyFile can never truncate through a hard link.
	if err := os.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func isMirroredPath(absTarget string, mods []*Module) bool {
	for _, m := range mods {
		rel, err := filepath.Rel(m.AbsDir, absTarget)
		if err != nil {
			continue
		}
		if rel == "." {
			return true
		}
		if !filepath.IsLocal(rel) {
			continue
		}
		skipped := false
		for seg := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
			if isSkippedShadowDir(seg) {
				skipped = true
				break
			}
		}
		if !skipped {
			return true
		}
	}
	return false
}

func rewriteLocalReplaceTargets(goModPath string, exts []LocalReplace, toAbs bool) error {
	orig, err := os.ReadFile(goModPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", goModPath, err)
	}
	updated, err := rewriteExternalReplaceBytes(goModPath, orig, exts, toAbs)
	if err != nil {
		return err
	}
	if bytes.Equal(orig, updated) {
		return nil
	}
	return atomicfile.WriteFile(goModPath, updated, 0o644)
}

func restoreExternalReplaceBytes(filename string, data []byte, exts []LocalReplace) ([]byte, error) {
	return rewriteExternalReplaceBytes(filename, data, exts, false)
}

func rewriteExternalReplaceBytes(filename string, data []byte, exts []LocalReplace, toAbs bool) ([]byte, error) {
	mf, err := modfile.Parse(filename, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	for _, ext := range exts {
		target := ext.RawTarget
		if toAbs {
			target = ext.AbsTarget
		}
		if err := mf.AddReplace(ext.OldPath, ext.OldVersion, target, ""); err != nil {
			return nil, fmt.Errorf("rewrite replace %s in %s: %w", ext.OldPath, filename, err)
		}
	}
	mf.Cleanup()
	return mf.Format()
}

func rewriteWorkLocalReplaceTargets(workPath string, exts []LocalReplace, toAbs bool) error {
	orig, err := os.ReadFile(workPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", workPath, err)
	}
	updated, err := rewriteWorkExternalReplaceBytes(workPath, orig, exts, toAbs)
	if err != nil {
		return err
	}
	if bytes.Equal(orig, updated) {
		return nil
	}
	return atomicfile.WriteFile(workPath, updated, 0o644)
}

func restoreWorkExternalReplaceBytes(filename string, data []byte, exts []LocalReplace) ([]byte, error) {
	return rewriteWorkExternalReplaceBytes(filename, data, exts, false)
}

func rewriteWorkExternalReplaceBytes(filename string, data []byte, exts []LocalReplace, toAbs bool) ([]byte, error) {
	wf, err := modfile.ParseWork(filename, data, nil)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	for _, ext := range exts {
		target := ext.RawTarget
		if toAbs {
			target = ext.AbsTarget
		}
		if err := wf.AddReplace(ext.OldPath, ext.OldVersion, target, ""); err != nil {
			return nil, fmt.Errorf("rewrite replace %s in %s: %w", ext.OldPath, filename, err)
		}
	}
	wf.Cleanup()
	return modfile.Format(wf.Syntax), nil
}
