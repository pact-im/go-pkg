package modsum

import (
	"bytes"
	"cmp"
	"fmt"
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
// modules present in updates, and updates existing go.sum entries for any
// transitively bumped modules present in transitive.
func RewriteModule(
	filename string,
	origMod, origSum []byte,
	updates map[string]Checksums,
	transitive map[string]Checksums,
) (RewriteResult, error) {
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

	// Filter transitive updates to modules not already directly applied and not
	// locally replaced in mf.
	var eligibleTransitive map[string]Checksums
	for modPath, cs := range transitive {
		if _, direct := applied[modPath]; direct {
			continue
		}
		if isLocallyReplaced(mf.Replace, modPath, "") {
			continue
		}
		if eligibleTransitive == nil {
			eligibleTransitive = make(map[string]Checksums, len(transitive))
		}
		eligibleTransitive[modPath] = cs
	}

	if len(applied) == 0 && len(eligibleTransitive) == 0 {
		return RewriteResult{GoMod: origMod, GoSum: origSum}, nil
	}

	formattedMod := origMod
	if len(applied) > 0 {
		mf.Cleanup()
		formattedMod, err = mf.Format()
		if err != nil {
			return RewriteResult{}, fmt.Errorf("format %s: %w", filename, err)
		}
	}

	updatedSum := mergeGoSum(origSum, replaced, applied, eligibleTransitive)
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

type sumEntry struct {
	mod  string
	ver  string // may include "/go.mod" suffix
	hash string
}

type transitiveMatch struct {
	oldVer string
	hasZip bool
	hasMod bool
	cs     Checksums
}

func mergeGoSum(
	orig []byte,
	replaced map[string]string,
	applied map[string]Checksums,
	transitive map[string]Checksums,
) []byte {
	parsed := parseSumEntries(orig)

	// For each transitive module already present in orig, find its highest
	// existing version <= target version and remember whether it had zip and/or
	// /go.mod entries so we preserve the exact entry kind.
	var matchedTransitive map[string]transitiveMatch
	if len(transitive) > 0 && len(parsed) > 0 {
		matchedTransitive = matchTransitiveEntries(parsed, transitive)
	}

	if len(applied) == 0 && len(matchedTransitive) == 0 {
		return orig
	}

	var entries []sumEntry
	for _, e := range parsed {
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
		if tm, ok := matchedTransitive[e.mod]; ok {
			if e.ver == tm.oldVer || e.ver == tm.oldVer+"/go.mod" ||
				e.ver == tm.cs.Version || e.ver == tm.cs.Version+"/go.mod" {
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
	for _, tm := range matchedTransitive {
		if tm.hasZip {
			entries = append(entries, sumEntry{mod: tm.cs.Module, ver: tm.cs.Version, hash: tm.cs.ZipHash})
		}
		if tm.hasMod {
			entries = append(entries, sumEntry{mod: tm.cs.Module, ver: tm.cs.Version + "/go.mod", hash: tm.cs.ModHash})
		}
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

func parseSumEntries(orig []byte) []sumEntry {
	var entries []sumEntry
	for line := range strings.Lines(string(orig)) {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		entries = append(entries, sumEntry{mod: fields[0], ver: fields[1], hash: fields[2]})
	}
	return entries
}

func matchTransitiveEntries(parsed []sumEntry, transitive map[string]Checksums) map[string]transitiveMatch {
	var matched map[string]transitiveMatch
	for _, e := range parsed {
		cs, ok := transitive[e.mod]
		if !ok {
			continue
		}
		baseVer, isMod := strings.CutSuffix(e.ver, "/go.mod")
		if !semver.IsValid(baseVer) || !semver.IsValid(cs.Version) {
			continue
		}
		if semver.Compare(baseVer, cs.Version) > 0 {
			continue
		}
		cur, exists := matched[e.mod]
		if !exists || semver.Compare(baseVer, cur.oldVer) > 0 {
			if matched == nil {
				matched = make(map[string]transitiveMatch)
			}
			cur = transitiveMatch{oldVer: baseVer, cs: cs}
		}
		if baseVer == cur.oldVer {
			if isMod {
				cur.hasMod = true
			} else {
				cur.hasZip = true
			}
			matched[e.mod] = cur
		}
	}
	return matched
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
