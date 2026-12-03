// Package version resolves and validates Go module semantic versions and VCS tags.
package version

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// BumpKind identifies a relative semantic version increment.
type BumpKind string

const (
	// BumpNone indicates an explicit version rather than a relative bump.
	BumpNone BumpKind = ""
	// BumpPatch increments the patch component (vX.Y.Z -> vX.Y.(Z+1)).
	BumpPatch BumpKind = "patch"
	// BumpMinor increments the minor component (vX.Y.Z -> vX.(Y+1).0).
	BumpMinor BumpKind = "minor"
	// BumpMajor increments the major component (vX.Y.Z -> v(X+1).0.0).
	BumpMajor BumpKind = "major"
	// BumpAuto selects patch, minor, or major automatically from apidiff.
	BumpAuto BumpKind = "auto"
)

// Spec describes how target versions are computed for modules.
type Spec struct {
	// Explicit is a concrete canonical semver (e.g. "v0.2.0") when Bump is BumpNone.
	Explicit string
	// Bump is a relative semver bump ("patch", "minor", "major") when Explicit is empty.
	Bump BumpKind
	// Prerelease is an optional prerelease suffix (without leading "-", e.g. "rc.1").
	Prerelease string
}

// ParseSpec parses either an explicit semver ("v1.2.3") or a relative bump keyword
// ("patch", "minor", "major").
func ParseSpec(raw, pre string) (Spec, error) {
	raw = strings.TrimSpace(raw)
	pre = strings.TrimPrefix(strings.TrimSpace(pre), "-")
	if raw == "" {
		return Spec{}, errors.New("version or bump (patch, minor, major) is required")
	}

	switch BumpKind(raw) {
	case BumpPatch, BumpMinor, BumpMajor, BumpAuto:
		if pre != "" && !semver.IsValid("v0.0.0-"+pre) {
			return Spec{}, fmt.Errorf("invalid prerelease %q", pre)
		}
		return Spec{Bump: BumpKind(raw), Prerelease: pre}, nil
	}

	if !semver.IsValid(raw) {
		return Spec{}, fmt.Errorf("invalid version %q (expected semver like v0.1.0 or auto/patch/minor/major)", raw)
	}
	if canonical := semver.Canonical(raw); canonical != raw && semver.Build(raw) == "" {
		return Spec{}, fmt.Errorf("version %q is not canonical (use %q)", raw, canonical)
	}
	if pre != "" {
		return Spec{}, errors.New("--pre cannot be combined with an explicit version")
	}
	return Spec{Explicit: raw}, nil
}

// ParseOverrides splits trailing arguments into per-module version overrides
// ("target=vX.Y.Z") and plain module targets.
func ParseOverrides(args []string) (overrides map[string]string, targets []string, err error) {
	overrides = make(map[string]string)
	for _, arg := range args {
		key, ver, ok := strings.Cut(arg, "=")
		if !ok {
			targets = append(targets, arg)
			continue
		}
		key = strings.TrimSpace(key)
		ver = strings.TrimSpace(ver)
		if key == "" {
			return nil, nil, fmt.Errorf("invalid override %q: empty module target", arg)
		}
		if !semver.IsValid(ver) {
			return nil, nil, fmt.Errorf("invalid override %q: %q is not a valid semver", arg, ver)
		}
		overrides[key] = ver
	}
	return overrides, targets, nil
}

// TagFor returns the canonical VCS tag for a module at repo-relative slash dir
// and semantic version ver.
func TagFor(modDir, ver string) string {
	dir := path.Clean(strings.TrimPrefix(modDir, "./"))
	if dir == "" || dir == "." {
		return ver
	}
	return path.Join(dir, ver)
}

// ParseTag extracts the semver from tag if it belongs to the module at modDir.
func ParseTag(modDir, tag string) (string, bool) {
	dir := path.Clean(strings.TrimPrefix(modDir, "./"))
	if dir == "" || dir == "." {
		if strings.Contains(tag, "/") || !semver.IsValid(tag) {
			return "", false
		}
		return tag, true
	}
	prefix := dir + "/"
	if !strings.HasPrefix(tag, prefix) {
		return "", false
	}
	ver := strings.TrimPrefix(tag, prefix)
	if strings.Contains(ver, "/") || !semver.IsValid(ver) {
		return "", false
	}
	return ver, true
}

// LatestTag finds the highest valid semantic version among tags for modDir.
// It returns empty strings if no matching semver tag exists.
func LatestTag(tags []string, modDir string) (tag, ver string) {
	for _, t := range tags {
		v, ok := ParseTag(modDir, t)
		if !ok {
			continue
		}
		if ver == "" || semver.Compare(v, ver) > 0 {
			ver = v
			tag = t
		}
	}
	return tag, ver
}

// Resolve computes and validates the target version for a module.
func Resolve(modPath, modDir, latest string, spec Spec, overrides map[string]string) (string, error) {
	target := cmp.Or(
		overrides[modPath],
		overrides[modDir],
		overrides["./"+modDir],
		spec.Explicit,
	)
	if target == "" {
		var err error
		target, err = Bump(latest, spec.Bump, spec.Prerelease)
		if err != nil {
			return "", err
		}
	}

	if err := ValidateModuleVersion(modPath, target); err != nil {
		return "", err
	}
	return target, nil
}

// Bump increments a semantic version by kind. If latest is empty, it starts
// from v0.0.0.
func Bump(latest string, kind BumpKind, pre string) (string, error) {
	latest = cmp.Or(latest, "v0.0.0")
	if !semver.IsValid(latest) {
		return "", fmt.Errorf("invalid base version %q", latest)
	}

	core := strings.TrimPrefix(semver.Canonical(latest), "v")
	if idx := strings.IndexByte(core, '-'); idx >= 0 {
		core = core[:idx]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("unexpected canonical version %q", latest)
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return "", fmt.Errorf("parse major version %q: %w", parts[0], err)
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return "", fmt.Errorf("parse minor version %q: %w", parts[1], err)
	}
	patch, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", fmt.Errorf("parse patch version %q: %w", parts[2], err)
	}

	// If latest is a prerelease and no new prerelease is requested, a patch
	// bump graduates the prerelease to its final version (e.g. v1.2.3-rc.1 -> v1.2.3).
	if semver.Prerelease(latest) != "" && kind == BumpPatch && pre == "" {
		return fmt.Sprintf("v%d.%d.%d", major, minor, patch), nil
	}

	switch kind {
	case BumpPatch:
		patch++
	case BumpMinor:
		minor++
		patch = 0
	case BumpMajor:
		major++
		minor = 0
		patch = 0
	default:
		return "", fmt.Errorf("unsupported bump kind %q", kind)
	}

	next := fmt.Sprintf("v%d.%d.%d", major, minor, patch)
	if pre != "" {
		next += "-" + pre
	}
	if !semver.IsValid(next) {
		return "", fmt.Errorf("computed invalid version %q", next)
	}
	return next, nil
}

// ValidateModuleVersion checks that ver is valid for modPath according to Go’s
// module path and major-version suffix rules.
func ValidateModuleVersion(modPath, ver string) error {
	if err := module.Check(modPath, ver); err != nil {
		return fmt.Errorf("module %s version %s: %w", modPath, ver, err)
	}
	return nil
}
