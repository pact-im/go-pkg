package modsum

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// RewriteResult holds the pure output of RewriteModule.
type RewriteResult struct {
	GoMod      []byte
	GoSum      []byte
	ModChanged bool
	SumChanged bool
}

// RewriteModule updates go.mod and go.sum bytes in memory for all required
// modules present in updates.
func RewriteModule(filename string, origMod, origSum []byte, updates map[string]Checksums) (RewriteResult, error) {
	mf, err := modfile.Parse(filename, origMod, nil)
	if err != nil {
		return RewriteResult{}, fmt.Errorf("parse %s: %w", filename, err)
	}

	replaced := make(map[string]string)
	applied := make(map[string]Checksums)
	for _, req := range mf.Require {
		if isLocallyReplaced(mf.Replace, req.Mod.Path, req.Mod.Version) {
			continue
		}
		cs, ok := updates[req.Mod.Path]
		if !ok {
			continue
		}
		if req.Mod.Version != cs.Version {
			replaced[req.Mod.Path] = req.Mod.Version
			if err := mf.AddRequire(req.Mod.Path, cs.Version); err != nil {
				return RewriteResult{}, fmt.Errorf("update require %s in %s: %w", req.Mod.Path, filename, err)
			}
		}
		applied[req.Mod.Path] = cs
	}
	if len(applied) == 0 {
		return RewriteResult{GoMod: origMod, GoSum: origSum}, nil
	}

	mf.Cleanup()
	formattedMod, err := mf.Format()
	if err != nil {
		return RewriteResult{}, fmt.Errorf("format %s: %w", filename, err)
	}

	updatedSum := mergeGoSum(origSum, replaced, applied)
	return RewriteResult{
		GoMod:      formattedMod,
		GoSum:      updatedSum,
		ModChanged: !bytes.Equal(origMod, formattedMod),
		SumChanged: !bytes.Equal(origSum, updatedSum),
	}, nil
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

// UpdateModule reads go.mod and go.sum from modAbsDir, applies RewriteModule,
// and writes back only the files that changed.
func UpdateModule(modAbsDir string, updates map[string]Checksums) ([]string, error) {
	goModPath := filepath.Join(modAbsDir, "go.mod")
	origMod, err := os.ReadFile(goModPath)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", goModPath, err)
	}

	goSumPath := filepath.Join(modAbsDir, "go.sum")
	origSum, err := os.ReadFile(goSumPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", goSumPath, err)
	}

	res, err := RewriteModule(goModPath, origMod, origSum, updates)
	if err != nil {
		return nil, err
	}

	var changed []string
	if res.ModChanged {
		if err := os.WriteFile(goModPath, res.GoMod, 0o644); err != nil {
			return nil, fmt.Errorf("write %s: %w", goModPath, err)
		}
		changed = append(changed, "go.mod")
	}
	if res.SumChanged {
		if err := os.WriteFile(goSumPath, res.GoSum, 0o644); err != nil {
			return nil, fmt.Errorf("write %s: %w", goSumPath, err)
		}
		changed = append(changed, "go.sum")
	}
	return changed, nil
}

type sumEntry struct {
	mod  string
	ver  string // may include "/go.mod" suffix
	hash string
}

func mergeGoSum(orig []byte, replaced map[string]string, applied map[string]Checksums) []byte {
	var entries []sumEntry
	for line := range strings.Lines(string(orig)) {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		e := sumEntry{mod: fields[0], ver: fields[1], hash: fields[2]}
		if oldVer, ok := replaced[e.mod]; ok {
			if e.ver == oldVer || e.ver == oldVer+"/go.mod" {
				continue
			}
		}
		if cs, ok := applied[e.mod]; ok {
			if e.ver == cs.Version || e.ver == cs.Version+"/go.mod" {
				continue
			}
		}
		entries = append(entries, e)
	}

	for _, cs := range applied {
		entries = append(entries,
			sumEntry{mod: cs.Module, ver: cs.Version, hash: cs.ZipHash},
			sumEntry{mod: cs.Module, ver: cs.Version + "/go.mod", hash: cs.ModHash},
		)
	}

	slices.SortFunc(entries, func(a, b sumEntry) int {
		return cmp.Or(
			cmp.Compare(a.mod, b.mod),
			compareSumVersion(a.ver, b.ver),
			cmp.Compare(a.hash, b.hash),
		)
	})
	entries = slices.Compact(entries)

	var buf bytes.Buffer
	for _, e := range entries {
		fmt.Fprintf(&buf, "%s %s %s\n", e.mod, e.ver, e.hash)
	}
	return buf.Bytes()
}

func compareSumVersion(a, b string) int {
	aBase, aMod := strings.CutSuffix(a, "/go.mod")
	bBase, bMod := strings.CutSuffix(b, "/go.mod")
	if c := semver.Compare(aBase, bBase); c != 0 {
		return c
	}
	if aMod != bMod {
		if aMod {
			return 1
		}
		return -1
	}
	return cmp.Compare(a, b)
}
