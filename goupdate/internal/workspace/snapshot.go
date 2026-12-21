package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// ModuleFiles holds the raw go.mod and optional go.sum bytes for one module.
type ModuleFiles struct {
	GoMod    []byte
	GoSum    []byte
	HasGoSum bool
}

// Snapshot is an immutable in-memory capture of every go.mod, go.sum, and
// optional go.work file in a workspace, together with a canonical SHA-256 digest.
type Snapshot struct {
	Modules  map[string]ModuleFiles
	RelDirs  []string
	WorkRel  string
	WorkFile []byte
	HasWork  bool
	Digest   [32]byte
}

// FileChange describes a single planned file write or removal relative to Root.
type FileChange struct {
	RelPath       string
	Before        []byte
	After         []byte
	ExistedBefore bool
	ExistsAfter   bool
}

// TakeSnapshot reads all module go.mod/go.sum files (and optional go.work) under
// root and computes a collision-resistant SHA-256 digest.
func TakeSnapshot(root string, relDirs []string, workRel string) (*Snapshot, error) {
	sorted := slices.Clone(relDirs)
	slices.Sort(sorted)

	snap := &Snapshot{
		Modules: make(map[string]ModuleFiles, len(sorted)),
		RelDirs: sorted,
		WorkRel: workRel,
	}

	if workRel != "" {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(workRel)))
		if err != nil {
			return nil, fmt.Errorf("snapshot %s: %w", workRel, err)
		}
		snap.WorkFile = data
		snap.HasWork = true
	}

	for _, relDir := range sorted {
		modDir := root
		if relDir != "." {
			modDir = filepath.Join(root, filepath.FromSlash(relDir))
		}
		modBytes, err := os.ReadFile(filepath.Join(modDir, GoModFile))
		if err != nil {
			return nil, fmt.Errorf("snapshot %s/go.mod: %w", relDir, err)
		}
		var mf ModuleFiles
		mf.GoMod = modBytes

		sumBytes, err := os.ReadFile(filepath.Join(modDir, GoSumFile))
		if err == nil {
			mf.GoSum = sumBytes
			mf.HasGoSum = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("snapshot %s/go.sum: %w", relDir, err)
		}
		snap.Modules[relDir] = mf
	}

	snap.Digest = computeSnapshotDigest(snap)
	return snap, nil
}

// ChangedModules returns the sorted RelDirs whose go.mod or go.sum differs
// between before and after.
func ChangedModules(before, after *Snapshot) []string {
	var changed []string
	for _, relDir := range after.RelDirs {
		b := before.Modules[relDir]
		a := after.Modules[relDir]
		if !bytes.Equal(b.GoMod, a.GoMod) || b.HasGoSum != a.HasGoSum || !bytes.Equal(b.GoSum, a.GoSum) {
			changed = append(changed, relDir)
		}
	}
	return changed
}

// DiffFiles computes the exact list of file writes/removals turning before into after.
func DiffFiles(before, after *Snapshot) []FileChange {
	var changes []FileChange

	if after.HasWork && (!before.HasWork || !bytes.Equal(before.WorkFile, after.WorkFile)) {
		changes = append(changes, FileChange{
			RelPath:       after.WorkRel,
			Before:        bytes.Clone(before.WorkFile),
			After:         bytes.Clone(after.WorkFile),
			ExistedBefore: before.HasWork,
			ExistsAfter:   true,
		})
	}

	for _, relDir := range after.RelDirs {
		b := before.Modules[relDir]
		a := after.Modules[relDir]

		if !bytes.Equal(b.GoMod, a.GoMod) {
			changes = append(changes, FileChange{
				RelPath:       joinRel(relDir, GoModFile),
				Before:        bytes.Clone(b.GoMod),
				After:         bytes.Clone(a.GoMod),
				ExistedBefore: true,
				ExistsAfter:   true,
			})
		}

		if b.HasGoSum != a.HasGoSum || !bytes.Equal(b.GoSum, a.GoSum) {
			changes = append(changes, FileChange{
				RelPath:       joinRel(relDir, GoSumFile),
				Before:        bytes.Clone(b.GoSum),
				After:         bytes.Clone(a.GoSum),
				ExistedBefore: b.HasGoSum,
				ExistsAfter:   a.HasGoSum,
			})
		}
	}
	return changes
}

func computeSnapshotDigest(snap *Snapshot) [32]byte {
	h := sha256.New()
	writeLenBytes := func(b []byte) {
		var lenBuf [8]byte
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(b)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write(b)
	}
	writeLenString := func(s string) {
		writeLenBytes([]byte(s))
	}

	if snap.HasWork {
		_, _ = h.Write([]byte{1})
		writeLenString(snap.WorkRel)
		writeLenBytes(snap.WorkFile)
	} else {
		_, _ = h.Write([]byte{0})
	}

	for _, relDir := range snap.RelDirs {
		mf := snap.Modules[relDir]
		writeLenString(relDir)
		writeLenBytes(mf.GoMod)
		if mf.HasGoSum {
			_, _ = h.Write([]byte{1})
			writeLenBytes(mf.GoSum)
		} else {
			_, _ = h.Write([]byte{0})
		}
	}

	var out [32]byte
	h.Sum(out[:0])
	return out
}

func joinRel(relDir, name string) string {
	if relDir == "." || relDir == "" {
		return name
	}
	return path.Join(relDir, name)
}
