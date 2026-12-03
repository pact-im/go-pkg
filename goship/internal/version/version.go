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
	// BumpPre increments or switches the prerelease identifier on a prerelease version.
	BumpPre BumpKind = "pre"
	// BumpRelease strips the prerelease identifier to graduate a prerelease version.
	BumpRelease BumpKind = "release"
	// BumpAuto selects patch, minor, major, pre, or release automatically.
	BumpAuto BumpKind = "auto"
)

// Spec describes how target versions are computed for modules.
type Spec struct {
	// Explicit is a concrete canonical semver (e.g. "v0.2.0") when Bump is BumpNone.
	Explicit string
	// Bump is a relative semver bump ("auto", "patch", "minor", "major", "pre",
	// "release") when Explicit is empty.
	Bump BumpKind
	// Prerelease is an optional prerelease suffix (without leading "-", e.g. "rc" or "rc.1").
	Prerelease string
}

// ParseSpec parses either an explicit canonical semver ("v1.2.3", "v1.2.3-rc.1")
// or a relative bump expression ("<auto|patch|minor|major|pre|release>[-<pre>]").
func ParseSpec(raw string) (Spec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Spec{}, errors.New("version or bump (auto, patch, minor, major, pre, release) is required")
	}

	if strings.HasPrefix(raw, "v") {
		if !semver.IsValid(raw) {
			return Spec{}, fmt.Errorf("invalid version %q (expected canonical semver like v0.1.0)", raw)
		}
		if err := rejectBuildMetadata(raw); err != nil {
			return Spec{}, err
		}
		if canonical := semver.Canonical(raw); canonical != raw {
			return Spec{}, fmt.Errorf("version %q is not canonical (use %q)", raw, canonical)
		}
		return Spec{Explicit: raw}, nil
	}

	base, pre, hasPre := strings.Cut(raw, "-")
	switch kind := BumpKind(base); kind {
	case BumpAuto, BumpPatch, BumpMinor, BumpMajor, BumpPre:
		if hasPre {
			if pre == "" || !semver.IsValid("v0.0.0-"+pre) {
				return Spec{}, fmt.Errorf("invalid prerelease %q in %q", pre, raw)
			}
		}
		return Spec{Bump: kind, Prerelease: pre}, nil
	case BumpRelease:
		if hasPre {
			return Spec{}, fmt.Errorf("release cannot have a prerelease suffix in %q", raw)
		}
		return Spec{Bump: BumpRelease}, nil
	default:
		return Spec{}, fmt.Errorf(
			"invalid version spec %q (expected semver like v0.1.0 or auto/patch/minor/major/pre/release[-pre])",
			raw,
		)
	}
}

// ParseOverrides splits trailing arguments into per-module version spec overrides
// ("target=<spec>") and plain module targets.
func ParseOverrides(args []string) (overrides map[string]Spec, targets []string, err error) {
	overrides = make(map[string]Spec)
	for _, arg := range args {
		key, rawSpec, ok := strings.Cut(arg, "=")
		if !ok {
			targets = append(targets, arg)
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			return nil, nil, fmt.Errorf("invalid override %q: empty module target", arg)
		}
		spec, err := ParseSpec(rawSpec)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid override %q: %w", arg, err)
		}
		overrides[key] = spec
	}
	return overrides, targets, nil
}

// TagPrefix returns the VCS tag directory prefix for a module according to Go’s
// module version tagging rules. For a major-version subdirectory (e.g. dir "v2"
// for "example.com/foo/v2" or "bar/v2" for "example.com/foo/bar/v2"), the
// trailing major-version segment is stripped from the tag prefix.
func TagPrefix(modPath, modDir string) string {
	dir := path.Clean(strings.TrimPrefix(modDir, "./"))
	if dir == "" || dir == "." {
		return ""
	}
	if _, pathMajor, ok := module.SplitPathVersion(modPath); ok && strings.HasPrefix(pathMajor, "/v") {
		majorSeg := strings.TrimPrefix(pathMajor, "/")
		if dir == majorSeg {
			return ""
		}
		if trimmed, found := strings.CutSuffix(dir, "/"+majorSeg); found {
			return trimmed
		}
	}
	return dir
}

// TagFor returns the canonical VCS tag for a module at (modPath, modDir) and
// semantic version ver.
func TagFor(modPath, modDir, ver string) string {
	prefix := TagPrefix(modPath, modDir)
	if prefix == "" {
		return ver
	}
	return path.Join(prefix, ver)
}

// ParseTag extracts the canonical semver from tag if it belongs to the module
// at (modPath, modDir) and matches its major version path suffix.
func ParseTag(modPath, modDir, tag string) (string, bool) {
	prefix := TagPrefix(modPath, modDir)
	var ver string
	if prefix == "" {
		if strings.Contains(tag, "/") {
			return "", false
		}
		ver = tag
	} else {
		p := prefix + "/"
		if !strings.HasPrefix(tag, p) {
			return "", false
		}
		ver = strings.TrimPrefix(tag, p)
		if strings.Contains(ver, "/") {
			return "", false
		}
	}
	if !semver.IsValid(ver) || semver.Build(ver) != "" || semver.Canonical(ver) != ver {
		return "", false
	}
	_, pathMajor, ok := module.SplitPathVersion(modPath)
	if !ok {
		return "", false
	}
	if err := module.CheckPathMajor(ver, pathMajor); err != nil {
		return "", false
	}
	return ver, true
}

// LatestTag finds the highest valid semantic version among tags for (modPath, modDir).
// It returns empty strings if no matching semver tag exists.
func LatestTag(tags []string, modPath, modDir string) (tag, ver string) {
	for _, t := range tags {
		v, ok := ParseTag(modPath, modDir, t)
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

// ResolveSpec returns the effective Spec for a module after applying any
// matching entry from overrides. Precedence:
//  1. full module path
//  2. repo:dir (or repo:./dir) when repo is non-empty
//  3. bare dir (or ./dir)
//  4. repo name when repo is non-empty
//  5. base
func ResolveSpec(modPath, repo, modDir string, base Spec, overrides map[string]Spec) Spec {
	if len(overrides) == 0 {
		return base
	}
	if ov, ok := overrides[modPath]; ok {
		return ov
	}
	if repo != "" {
		for _, key := range []string{repo + ":" + modDir, repo + ":./" + modDir} {
			if ov, ok := overrides[key]; ok {
				return ov
			}
		}
	}
	for _, key := range []string{modDir, "./" + modDir} {
		if ov, ok := overrides[key]; ok {
			return ov
		}
	}
	if repo != "" {
		if ov, ok := overrides[repo]; ok {
			return ov
		}
	}
	return base
}

// Resolve computes and validates the target version for a module.
func Resolve(modPath, repo, modDir, latest string, spec Spec, overrides map[string]Spec) (string, error) {
	effective := ResolveSpec(modPath, repo, modDir, spec, overrides)
	target := effective.Explicit
	if target == "" {
		if latest == "" {
			if initVer, ok := initialMajorVersion(modPath, effective.Bump, effective.Prerelease); ok {
				target = initVer
			}
		}
		if target == "" {
			var err error
			target, err = Bump(latest, effective.Bump, effective.Prerelease)
			if err != nil {
				return "", err
			}
		}
	}

	if err := ValidateModuleVersion(modPath, target); err != nil {
		return "", err
	}
	return target, nil
}

func initialMajorVersion(modPath string, kind BumpKind, pre string) (string, bool) {
	switch kind {
	case BumpPatch, BumpMinor, BumpMajor:
	default:
		return "", false
	}
	_, pathMajor, ok := module.SplitPathVersion(modPath)
	if !ok || !strings.HasPrefix(pathMajor, "/v") {
		return "", false
	}
	ver := strings.TrimPrefix(pathMajor, "/") + ".0.0"
	if pre != "" {
		ver += "-" + formatInitialPre(pre)
	}
	return ver, true
}

// Bump increments a semantic version by kind. If latest is empty, patch/minor/major
// start from v0.0.0, while pre and release require an existing prerelease version.
func Bump(latest string, kind BumpKind, pre string) (string, error) {
	baseLatest := cmp.Or(latest, "v0.0.0")
	if !semver.IsValid(baseLatest) {
		return "", fmt.Errorf("invalid base version %q", latest)
	}

	core := strings.TrimPrefix(semver.Canonical(baseLatest), "v")
	if idx := strings.IndexByte(core, '-'); idx >= 0 {
		core = core[:idx]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("unexpected canonical version %q", baseLatest)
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

	curPre := strings.TrimPrefix(semver.Prerelease(baseLatest), "-")

	switch kind {
	case BumpRelease:
		if pre != "" {
			return "", errors.New("release cannot have a prerelease suffix")
		}
		if curPre == "" {
			return "", fmt.Errorf("%s is not a prerelease", baseLatest)
		}
		return fmt.Sprintf("v%d.%d.%d", major, minor, patch), nil

	case BumpPre:
		if curPre == "" {
			return "", fmt.Errorf(
				"%s is not a prerelease (use patch-<pre>, minor-<pre>, or major-<pre> to start one)",
				baseLatest,
			)
		}
		nextPre := nextPrerelease(curPre, pre)
		next := fmt.Sprintf("v%d.%d.%d-%s", major, minor, patch, nextPre)
		if !semver.IsValid(next) {
			return "", fmt.Errorf("computed invalid version %q", next)
		}
		if semver.Compare(next, baseLatest) <= 0 {
			return "", fmt.Errorf("prerelease %s is not greater than %s", next, baseLatest)
		}
		return next, nil

	case BumpPatch:
		// If latest is a prerelease and no new prerelease is requested, a patch
		// bump graduates the prerelease to its final version (e.g. v1.2.3-rc.1 -> v1.2.3).
		if curPre != "" && pre == "" {
			return fmt.Sprintf("v%d.%d.%d", major, minor, patch), nil
		}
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
		next += "-" + formatInitialPre(pre)
	}
	if !semver.IsValid(next) {
		return "", fmt.Errorf("computed invalid version %q", next)
	}
	return next, nil
}

func formatInitialPre(pre string) string {
	_, _, hasNum := splitPreNumber(pre)
	if hasNum {
		return pre
	}
	return pre + ".1"
}

func nextPrerelease(curPre, wantPre string) string {
	curLabel, curNum, curHasNum := splitPreNumber(curPre)
	if wantPre == "" {
		return incrementPre(curLabel, curNum, curHasNum)
	}
	_, _, wantHasNum := splitPreNumber(wantPre)
	if !wantHasNum && wantPre == curLabel {
		return incrementPre(curLabel, curNum, curHasNum)
	}
	return formatInitialPre(wantPre)
}

func incrementPre(label string, num int, hasNum bool) string {
	if !hasNum {
		return label + ".1"
	}
	if label == "" {
		return strconv.Itoa(num + 1)
	}
	return fmt.Sprintf("%s.%d", label, num+1)
}

// splitPreNumber splits a prerelease identifier at its trailing numeric dot-segment.
// Examples: "rc.1" -> ("rc", 1, true), "rc" -> ("rc", 0, false), "1" -> ("", 1, true).
func splitPreNumber(pre string) (label string, num int, ok bool) {
	if idx := strings.LastIndexByte(pre, '.'); idx >= 0 {
		if n, err := strconv.Atoi(pre[idx+1:]); err == nil && n >= 0 {
			return pre[:idx], n, true
		}
		return pre, 0, false
	}
	if n, err := strconv.Atoi(pre); err == nil && n >= 0 {
		return "", n, true
	}
	return pre, 0, false
}

// ValidateModuleVersion checks that ver is valid for modPath according to Go’s
// module path and major-version suffix rules.
func ValidateModuleVersion(modPath, ver string) error {
	if err := rejectBuildMetadata(ver); err != nil {
		return fmt.Errorf("module %s: %w", modPath, err)
	}
	if err := module.Check(modPath, ver); err != nil {
		return fmt.Errorf("module %s version %s: %w", modPath, ver, err)
	}
	return nil
}

func rejectBuildMetadata(ver string) error {
	build := semver.Build(ver)
	if build == "" {
		return nil
	}
	if build == "+incompatible" {
		return fmt.Errorf(
			"version %q: +incompatible is not valid for Go modules with a go.mod file (use a /vN module path suffix instead)",
			ver,
		)
	}
	return fmt.Errorf("version %q: build metadata %q is not valid in Go module versions", ver, build)
}
