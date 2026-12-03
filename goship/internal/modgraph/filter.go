package modgraph

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ErrNoModules is returned when loading or filtering yields zero modules.
var ErrNoModules = errors.New("no modules matched")

// FilterOptions configures module filtering.
type FilterOptions struct {
	Include         []string
	Exclude         []string
	ExcludeVersions []string
	Targets         []string
}

// SkippedModule pairs a filtered-out module with the reason it was skipped.
type SkippedModule struct {
	Module *Module
	Reason string
}

// Filter partitions modules into kept and skipped according to opts.
func Filter(modules []*Module, opts FilterOptions) (kept []*Module, skipped []SkippedModule, err error) {
	normalizedTargets := make([]string, len(opts.Targets))
	for i, t := range opts.Targets {
		normalizedTargets[i] = normalizeTarget(t)
	}

	for _, m := range modules {
		if reason := matchExcludeVersion(m, opts.ExcludeVersions); reason != "" {
			skipped = append(skipped, SkippedModule{Module: m, Reason: reason})
			continue
		}
		if len(opts.Include) > 0 {
			ok, err := matchAny(opts.Include, m)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				skipped = append(skipped, SkippedModule{Module: m, Reason: "not matched by include"})
				continue
			}
		}
		if len(opts.Exclude) > 0 {
			ok, err := matchAny(opts.Exclude, m)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				skipped = append(skipped, SkippedModule{Module: m, Reason: "matched by exclude"})
				continue
			}
		}
		if len(normalizedTargets) > 0 && !matchesTargets(m, normalizedTargets) {
			skipped = append(skipped, SkippedModule{Module: m, Reason: "not in target list"})
			continue
		}
		kept = append(kept, m)
	}

	for _, target := range normalizedTargets {
		if !slices.ContainsFunc(kept, func(m *Module) bool { return matchesTarget(m, target) }) {
			return nil, nil, fmt.Errorf("target %q did not match any eligible module", target)
		}
	}

	return kept, skipped, nil
}

func matchExcludeVersion(m *Module, excludeVers []string) string {
	if len(excludeVers) == 0 {
		return ""
	}
	for _, r := range m.Requires {
		if slices.Contains(excludeVers, r.Version) {
			return fmt.Sprintf("requires excluded version %s (%s)", r.Version, r.Path)
		}
	}
	return ""
}

func normalizeTarget(t string) string {
	t = strings.TrimSpace(filepath.ToSlash(t))
	if t == "." || t == "./" {
		return "."
	}
	return strings.TrimPrefix(path.Clean(t), "./")
}

func matchesTargets(m *Module, targets []string) bool {
	return slices.ContainsFunc(targets, func(t string) bool { return matchesTarget(m, t) })
}

func matchesTarget(m *Module, target string) bool {
	return m.Path == target || m.Dir == target
}

func matchAny(patterns []string, m *Module) (bool, error) {
	for _, p := range patterns {
		if p == "" {
			continue
		}
		okPath, err := matchGlob(p, m.Path)
		if err != nil {
			return false, fmt.Errorf("invalid glob pattern %q: %w", p, err)
		}
		if okPath {
			return true, nil
		}
		okDir, err := matchGlob(p, m.Dir)
		if err != nil {
			return false, fmt.Errorf("invalid glob pattern %q: %w", p, err)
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
