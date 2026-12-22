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

// IssueKind classifies a semantic version compatibility violation.
type IssueKind string

const (
	// IssueIncompatibleRequiresMajor reports breaking API changes on v1+
	// without a major version bump.
	IssueIncompatibleRequiresMajor IssueKind = "incompatibleRequiresMajor"

	// IssueIncompatibleRequiresMinor reports breaking API changes on v0.y.z
	// (y >= 1) without a minor version bump.
	IssueIncompatibleRequiresMinor IssueKind = "incompatibleRequiresMinor"

	// IssueCompatibleRequiresMinor reports backwards-compatible API additions
	// on v1+ without a minor version bump.
	IssueCompatibleRequiresMinor IssueKind = "compatibleRequiresMinor"
)

// CompatibilityIssue describes a semantic version compatibility violation
// between a module's previous and target versions.
type CompatibilityIssue struct {
	Kind         IssueKind        `json:"kind"`
	From         string           `json:"from"`
	To           string           `json:"to"`
	RequiredBump version.BumpKind `json:"requiredBump"`
}

// String returns a human-readable description of the compatibility violation.
func (i CompatibilityIssue) String() string {
	switch i.Kind {
	case IssueIncompatibleRequiresMajor:
		return fmt.Sprintf("incompatible API changes require a major version bump (%s -> %s)", i.From, i.To)
	case IssueIncompatibleRequiresMinor:
		return fmt.Sprintf("incompatible API changes in %s require at least a minor version bump (%s -> %s)", i.From, i.From, i.To)
	case IssueCompatibleRequiresMinor:
		return fmt.Sprintf("compatible API additions require at least a minor version bump (%s -> %s)", i.From, i.To)
	default:
		return fmt.Sprintf("API compatibility violation %s (%s -> %s)", i.Kind, i.From, i.To)
	}
}

// CheckCompatibility checks whether bumping from latestVer to targetVer
// satisfies the 3-tier semver compatibility rules for the detected API changes.
func (d ModuleDiff) CheckCompatibility(latestVer, targetVer string) []CompatibilityIssue {
	if latestVer == "" || !semver.IsValid(latestVer) || !semver.IsValid(targetVer) {
		return nil
	}
	if semver.MajorMinor(latestVer) == "v0.0" {
		return nil
	}

	var issues []CompatibilityIssue
	sameMajor := semver.Major(latestVer) == semver.Major(targetVer)
	sameMinor := semver.MajorMinor(latestVer) == semver.MajorMinor(targetVer)

	if semver.Major(latestVer) != "v0" {
		if d.HasIncompatible() && sameMajor {
			issues = append(issues, CompatibilityIssue{
				Kind:         IssueIncompatibleRequiresMajor,
				From:         latestVer,
				To:           targetVer,
				RequiredBump: version.BumpMajor,
			})
		}
		if d.HasCompatible() && sameMinor {
			issues = append(issues, CompatibilityIssue{
				Kind:         IssueCompatibleRequiresMinor,
				From:         latestVer,
				To:           targetVer,
				RequiredBump: version.BumpMinor,
			})
		}
		return issues
	}

	// Pre-1.0 (v0.y.z, y >= 1): incompatible changes require a minor bump.
	if d.HasIncompatible() && sameMinor {
		issues = append(issues, CompatibilityIssue{
			Kind:         IssueIncompatibleRequiresMinor,
			From:         latestVer,
			To:           targetVer,
			RequiredBump: version.BumpMinor,
		})
	}
	return issues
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
