package apidiff

import (
	"fmt"
	"slices"
	"strings"

	expapidiff "golang.org/x/exp/apidiff"
	"golang.org/x/mod/semver"
	"golang.org/x/tools/go/packages"

	"go.pact.im/x/goship/internal/version"
)

// PackageDiff holds compatible and incompatible API changes for a single package.
type PackageDiff struct {
	Path         string   `json:"path"`
	Incompatible []string `json:"incompatible,omitzero"`
	Compatible   []string `json:"compatible,omitzero"`
}

// ModuleDiff summarizes exported API changes for a Go module between two revisions.
type ModuleDiff struct {
	AddedPackages   []string      `json:"addedPackages,omitzero"`
	RemovedPackages []string      `json:"removedPackages,omitzero"`
	Packages        []PackageDiff `json:"packages,omitzero"`
}

// HasIncompatible reports whether the diff contains any breaking API changes
// (incompatible symbol changes or removed exported packages).
func (d ModuleDiff) HasIncompatible() bool {
	if len(d.RemovedPackages) > 0 {
		return true
	}
	return slices.ContainsFunc(d.Packages, func(p PackageDiff) bool {
		return len(p.Incompatible) > 0
	})
}

// HasCompatible reports whether the diff contains any backwards-compatible API
// additions (new exported packages or compatible symbol additions).
func (d ModuleDiff) HasCompatible() bool {
	if len(d.AddedPackages) > 0 {
		return true
	}
	return slices.ContainsFunc(d.Packages, func(p PackageDiff) bool {
		return len(p.Compatible) > 0
	})
}

// IsEmpty reports whether no exported API changes were detected.
func (d ModuleDiff) IsEmpty() bool {
	return !d.HasIncompatible() && !d.HasCompatible()
}

// SuggestedBump returns the semantic version bump recommended for latestVer
// given this API diff:
//   - unreleased / v0.0.z: always patch
//   - v0.y.z (y >= 1):     incompatible -> minor; compatible or internal -> patch
//   - v1+:                 incompatible -> major; compatible -> minor; internal -> patch
func (d ModuleDiff) SuggestedBump(latestVer string) version.BumpKind {
	if latestVer == "" || semver.MajorMinor(latestVer) == "v0.0" {
		return version.BumpPatch
	}
	if semver.Major(latestVer) == "v0" {
		if d.HasIncompatible() {
			return version.BumpMinor
		}
		return version.BumpPatch
	}
	switch {
	case d.HasIncompatible():
		return version.BumpMajor
	case d.HasCompatible():
		return version.BumpMinor
	default:
		return version.BumpPatch
	}
}

// CheckCompatibility checks whether bumping from latestVer to targetVer
// satisfies the 3-tier semver compatibility rules for the detected API changes.
func (d ModuleDiff) CheckCompatibility(latestVer, targetVer string) []string {
	if latestVer == "" || !semver.IsValid(latestVer) || !semver.IsValid(targetVer) {
		return nil
	}
	if semver.MajorMinor(latestVer) == "v0.0" {
		return nil
	}

	var warnings []string
	sameMajor := semver.Major(latestVer) == semver.Major(targetVer)
	sameMinor := semver.MajorMinor(latestVer) == semver.MajorMinor(targetVer)

	if semver.Major(latestVer) != "v0" {
		if d.HasIncompatible() && sameMajor {
			warnings = append(warnings, fmt.Sprintf(
				"incompatible API changes require a major version bump (%s -> %s)",
				latestVer, targetVer,
			))
		}
		if d.HasCompatible() && sameMinor {
			warnings = append(warnings, fmt.Sprintf(
				"compatible API additions require at least a minor version bump (%s -> %s)",
				latestVer, targetVer,
			))
		}
		return warnings
	}

	// Pre-1.0 (v0.y.z, y >= 1): incompatible changes require a minor bump.
	if d.HasIncompatible() && sameMinor {
		warnings = append(warnings, fmt.Sprintf(
			"incompatible API changes in %s require at least a minor version bump (%s -> %s)",
			latestVer, latestVer, targetVer,
		))
	}
	return warnings
}

// DiffPackages compares two sets of loaded Go packages, ignoring main and
// internal packages.
func DiffPackages(oldPkgs, newPkgs []*packages.Package) ModuleDiff {
	oldByPath := indexPublicPackages(oldPkgs)
	newByPath := indexPublicPackages(newPkgs)

	var diff ModuleDiff
	for p := range newByPath {
		if _, ok := oldByPath[p]; !ok {
			diff.AddedPackages = append(diff.AddedPackages, p)
		}
	}
	for p := range oldByPath {
		if _, ok := newByPath[p]; !ok {
			diff.RemovedPackages = append(diff.RemovedPackages, p)
		}
	}
	slices.Sort(diff.AddedPackages)
	slices.Sort(diff.RemovedPackages)

	var shared []string
	for p := range oldByPath {
		if _, ok := newByPath[p]; ok {
			shared = append(shared, p)
		}
	}
	slices.Sort(shared)

	for _, p := range shared {
		oldPkg := oldByPath[p]
		newPkg := newByPath[p]
		if oldPkg.Types == nil || newPkg.Types == nil {
			continue
		}
		report := expapidiff.Changes(oldPkg.Types, newPkg.Types)
		if len(report.Changes) == 0 {
			continue
		}
		pd := PackageDiff{Path: p}
		for _, ch := range report.Changes {
			if ch.Compatible {
				pd.Compatible = append(pd.Compatible, ch.Message)
			} else {
				pd.Incompatible = append(pd.Incompatible, ch.Message)
			}
		}
		slices.Sort(pd.Incompatible)
		slices.Sort(pd.Compatible)
		diff.Packages = append(diff.Packages, pd)
	}

	return diff
}

func indexPublicPackages(pkgs []*packages.Package) map[string]*packages.Package {
	out := make(map[string]*packages.Package, len(pkgs))
	for _, p := range pkgs {
		if p == nil || p.Name == "main" || p.PkgPath == "" || isInternalPath(p.PkgPath) {
			continue
		}
		if len(p.Errors) > 0 {
			continue
		}
		out[p.PkgPath] = p
	}
	return out
}

const internalPkgSegment = "internal"

func isInternalPath(pkgPath string) bool {
	for seg := range strings.SplitSeq(pkgPath, "/") {
		if seg == internalPkgSegment {
			return true
		}
	}
	return false
}
