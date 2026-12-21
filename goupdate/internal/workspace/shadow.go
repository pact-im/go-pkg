package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/mod/modfile"
)

type externalReplace struct {
	OldPath    string
	OldVersion string
	RawTarget  string
	AbsTarget  string
}

// Shadow is an isolated hardlink-backed projection of a real Workspace inside a
// temporary directory. Source files are hard-linked (with copy fallback across
// filesystems) while go.mod, go.sum, and go.work are copied so the real tree is
// never mutated during planning.
type Shadow struct {
	Real             *Workspace
	Workspace        *Workspace
	TempDir          string
	externalReplaces map[string][]externalReplace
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

	for _, m := range orig.Modules {
		dstDir := tmpDir
		if m.RelDir != "." {
			dstDir = filepath.Join(tmpDir, filepath.FromSlash(m.RelDir))
		}
		if err := mirrorModuleDir(m.AbsDir, dstDir, modAbsSet); err != nil {
			return nil, fmt.Errorf("mirror module %s: %w", m.RelDir, err)
		}
	}

	var shadowWorkFile string
	if orig.WorkFile != "" {
		shadowWorkFile = filepath.Join(tmpDir, filepath.FromSlash(orig.WorkRel))
		if err := copyFile(orig.WorkFile, shadowWorkFile); err != nil {
			return nil, fmt.Errorf("copy %s: %w", orig.WorkRel, err)
		}
	}

	extReplaces := make(map[string][]externalReplace)
	for _, m := range orig.Modules {
		var ext []externalReplace
		for _, rep := range m.LocalReplaces {
			rel, err := filepath.Rel(orig.Root, rep.AbsTarget)
			if err == nil && (rel == "." || filepath.IsLocal(rel)) {
				continue
			}
			ext = append(ext, externalReplace(rep))
		}
		if len(ext) == 0 {
			continue
		}
		extReplaces[m.RelDir] = ext
		shadowModPath := filepath.Join(tmpDir, filepath.FromSlash(joinRel(m.RelDir, GoModFile)))
		if err := rewriteLocalReplaceTargets(shadowModPath, ext, true); err != nil {
			return nil, err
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
		Real:             orig,
		Workspace:        shadowWS,
		TempDir:          tmpDir,
		externalReplaces: extReplaces,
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
	if len(s.externalReplaces) == 0 {
		return snap, nil
	}
	for relDir, ext := range s.externalReplaces {
		mf := snap.Modules[relDir]
		restored, err := restoreExternalReplaceBytes(joinRel(relDir, GoModFile), mf.GoMod, ext)
		if err != nil {
			return nil, err
		}
		mf.GoMod = restored
		snap.Modules[relDir] = mf
	}
	snap.Digest = computeSnapshotDigest(snap)
	return snap, nil
}

// Reset restores the shadow workspace's mutable files (go.mod, go.sum, go.work)
// from snap in place without recreating source-file hardlinks.
func (s *Shadow) Reset(snap *Snapshot) error {
	if snap.HasWork {
		workPath := filepath.Join(s.Workspace.Root, filepath.FromSlash(snap.WorkRel))
		if err := WriteFileAtomic(workPath, snap.WorkFile, 0o644); err != nil {
			return err
		}
		// Remove any stale go.work.sum generated during an earlier attempt.
		_ = os.Remove(workPath + ".sum")
	}

	for _, relDir := range snap.RelDirs {
		mf := snap.Modules[relDir]
		modDir := s.Workspace.Root
		if relDir != "." {
			modDir = filepath.Join(s.Workspace.Root, filepath.FromSlash(relDir))
		}
		if err := WriteFileAtomic(filepath.Join(modDir, GoModFile), mf.GoMod, 0o644); err != nil {
			return err
		}
		sumPath := filepath.Join(modDir, GoSumFile)
		if mf.HasGoSum {
			if err := WriteFileAtomic(sumPath, mf.GoSum, 0o644); err != nil {
				return err
			}
		} else if err := os.Remove(sumPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale %s: %w", sumPath, err)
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

// Apply writes or removes the planned FileChanges atomically inside realRoot.
func Apply(realRoot string, changes []FileChange) error {
	for _, ch := range changes {
		target := filepath.Join(realRoot, filepath.FromSlash(ch.RelPath))
		if !ch.ExistsAfter {
			if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("remove %s: %w", ch.RelPath, err)
			}
			continue
		}
		if err := WriteFileAtomic(target, ch.After, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", ch.RelPath, err)
		}
	}
	return nil
}

func mirrorModuleDir(srcRoot, dstRoot string, modAbsSet map[string]bool) error {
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
		if isMutableGoFile(name) {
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
	return slices.Contains([]string{".git", ".hg", ".jj", ".svn", "node_modules"}, name)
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

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func rewriteLocalReplaceTargets(goModPath string, exts []externalReplace, toAbs bool) error {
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
	return WriteFileAtomic(goModPath, updated, 0o644)
}

func restoreExternalReplaceBytes(filename string, data []byte, exts []externalReplace) ([]byte, error) {
	return rewriteExternalReplaceBytes(filename, data, exts, false)
}

func rewriteExternalReplaceBytes(filename string, data []byte, exts []externalReplace, toAbs bool) ([]byte, error) {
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
