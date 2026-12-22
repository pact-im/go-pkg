package modgraph

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// FilterOptions configures module filtering.
type FilterOptions struct {
	Include         []string
	Exclude         []string
	ExcludeVersions []string
	Targets         []string
}

// SkipKind identifies why [Filter] excluded a module.
type SkipKind string

const (
	// SkipExcludedVersion reports a module requiring a dependency at an excluded version.
	SkipExcludedVersion SkipKind = "excludedVersion"
	// SkipNotIncluded reports a module that did not match any include pattern.
	SkipNotIncluded SkipKind = "notIncluded"
	// SkipExcluded reports a module matching an exclude pattern.
	SkipExcluded SkipKind = "excluded"
	// SkipNotTargeted reports a module not matching the explicit target list.
	SkipNotTargeted SkipKind = "notTargeted"
)

// SkipReason describes why [Filter] excluded a module.
type SkipReason struct {
	Kind       SkipKind
	Version    string
	Dependency string
}

// SkippedModule pairs a filtered-out module with the reason it was skipped.
type SkippedModule struct {
	Module *Module
	Reason SkipReason
}

// Filter partitions modules into kept and skipped according to opts.
func Filter(modules []*Module, opts FilterOptions) (kept []*Module, skipped []SkippedModule, err error) {
	normalizedTargets := make([]string, len(opts.Targets))
	for i, t := range opts.Targets {
		normalizedTargets[i] = normalizeTarget(t)
	}

	// Detect ambiguous bare directory targets across multiple repositories.
	for _, target := range normalizedTargets {
		if err := CheckAmbiguousTarget(modules, target); err != nil {
			return nil, nil, err
		}
	}

	for _, m := range modules {
		if reason, ok := matchExcludeVersion(m, opts.ExcludeVersions); ok {
			skipped = append(skipped, SkippedModule{Module: m, Reason: reason})
			continue
		}
		if len(opts.Include) > 0 {
			ok, err := matchAny(opts.Include, m)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				skipped = append(skipped, SkippedModule{
					Module: m,
					Reason: SkipReason{Kind: SkipNotIncluded},
				})
				continue
			}
		}
		if len(opts.Exclude) > 0 {
			ok, err := matchAny(opts.Exclude, m)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				skipped = append(skipped, SkippedModule{
					Module: m,
					Reason: SkipReason{Kind: SkipExcluded},
				})
				continue
			}
		}
		if len(normalizedTargets) > 0 && !matchesTargets(m, normalizedTargets) {
			skipped = append(skipped, SkippedModule{
				Module: m,
				Reason: SkipReason{Kind: SkipNotTargeted},
			})
			continue
		}
		kept = append(kept, m)
	}

	for _, target := range normalizedTargets {
		if !slices.ContainsFunc(kept, func(m *Module) bool { return MatchesTarget(m, target) }) {
			return nil, nil, &TargetNotFoundError{Target: target}
		}
	}

	return kept, skipped, nil
}

// CheckAmbiguousTarget returns an [*AmbiguousTargetError] if target is an
// unqualified directory name (not a module path, repo name, or repo:dir) that
// matches modules in multiple repositories.
func CheckAmbiguousTarget(modules []*Module, target string) error {
	target = normalizeTarget(target)
	if strings.Contains(target, ":") {
		return nil
	}
	var dirRepos []string
	for _, m := range modules {
		if m.Path == target || (m.Repo != "" && m.Repo == target) {
			return nil
		}
		if m.Dir == target && !slices.Contains(dirRepos, m.Repo) {
			dirRepos = append(dirRepos, m.Repo)
		}
	}
	if len(dirRepos) > 1 {
		slices.Sort(dirRepos)
		return &AmbiguousTargetError{Target: target, Repos: dirRepos}
	}
	return nil
}

func matchExcludeVersion(m *Module, excludeVers []string) (SkipReason, bool) {
	if len(excludeVers) == 0 {
		return SkipReason{}, false
	}
	for _, r := range m.Requires {
		if slices.Contains(excludeVers, r.Version) {
			return SkipReason{
				Kind:       SkipExcludedVersion,
				Version:    r.Version,
				Dependency: r.Path,
			}, true
		}
	}
	return SkipReason{}, false
}

func normalizeTarget(t string) string {
	t = strings.TrimSpace(t)
	if repo, dir, ok := strings.Cut(t, ":"); ok {
		return strings.TrimSpace(repo) + ":" + normalizeDir(dir)
	}
	return normalizeDir(t)
}

func normalizeDir(t string) string {
	t = strings.TrimSpace(filepath.ToSlash(t))
	if t == "." || t == "./" {
		return "."
	}
	return strings.TrimPrefix(path.Clean(t), "./")
}

func matchesTargets(m *Module, targets []string) bool {
	return slices.ContainsFunc(targets, func(t string) bool { return MatchesTarget(m, t) })
}

// MatchesTarget reports whether m matches a target selector (module path,
// repo:dir, repo name, or bare dir).
func MatchesTarget(m *Module, target string) bool {
	target = normalizeTarget(target)
	if repo, dir, ok := strings.Cut(target, ":"); ok {
		return m.Repo == repo && m.Dir == dir
	}
	if m.Path == target {
		return true
	}
	if m.Repo != "" && m.Repo == target {
		return true
	}
	return m.Dir == target
}

func matchAny(patterns []string, m *Module) (bool, error) {
	for _, p := range patterns {
		if p == "" {
			continue
		}
		if repo, dirPat, ok := strings.Cut(p, ":"); ok {
			if m.Repo != repo {
				continue
			}
			okDir, err := matchGlob(dirPat, m.Dir)
			if err != nil {
				return false, &InvalidGlobError{Pattern: p, Err: err}
			}
			if okDir {
				return true, nil
			}
			continue
		}
		okPath, err := matchGlob(p, m.Path)
		if err != nil {
			return false, &InvalidGlobError{Pattern: p, Err: err}
		}
		if okPath {
			return true, nil
		}
		okDir, err := matchGlob(p, m.Dir)
		if err != nil {
			return false, &InvalidGlobError{Pattern: p, Err: err}
		}
		if okDir {
			return true, nil
		}
	}
	return false, nil
}

// matchGlob matches pattern against name using slash-separated path segments,
// supporting "*", "?", "[...]", and "**" (zero or more segments).
func matchGlob(pattern, name string) (bool, error) {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	name = strings.TrimPrefix(filepath.ToSlash(name), "./")
	if !strings.Contains(pattern, "**") {
		return path.Match(pattern, name)
	}
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegments(pSegs, nSegs []string) (bool, error) {
	if len(pSegs) == 0 {
		return len(nSegs) == 0, nil
	}
	if pSegs[0] == "**" {
		if ok, err := matchSegments(pSegs[1:], nSegs); err != nil || ok {
			return ok, err
		}
		if len(nSegs) > 0 {
			return matchSegments(pSegs, nSegs[1:])
		}
		return false, nil
	}
	if len(nSegs) == 0 {
		return false, nil
	}
	ok, err := path.Match(pSegs[0], nSegs[0])
	if err != nil || !ok {
		return ok, err
	}
	return matchSegments(pSegs[1:], nSegs[1:])
}
