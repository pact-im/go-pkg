package modgraph

import (
	"slices"
	"strings"
)

// Require represents a single module requirement from go.mod.
type Require struct {
	Path          string
	Version       string
	Indirect      bool
	LocalReplaced bool
}

// Loc identifies a module’s repository and repo-relative slash directory.
type Loc struct {
	Repo string `json:"repo,omitzero"`
	Dir  string `json:"dir"`
}

// String formats Loc as "repo:dir" when Repo is non-empty, or "dir" otherwise.
func (l Loc) String() string {
	if l.Repo == "" {
		return l.Dir
	}
	return l.Repo + ":" + l.Dir
}

// Module represents a Go module participating in the dependency graph.
type Module struct {
	// Path is the Go module path (from go.mod’s module directive).
	Path string
	// Repo is the owning repository’s name (empty for anonymous single-repo).
	Repo string
	// Dir is the repo-relative slash path (e.g. "." or "clock").
	Dir string
	// Requires lists all require directives in the module’s go.mod.
	Requires []Require
}

// Loc returns the module’s (Repo, Dir) location.
func (m *Module) Loc() Loc { return Loc{Repo: m.Repo, Dir: m.Dir} }

// Graph represents a directed acyclic dependency graph of Go modules.
type Graph struct {
	modules    map[string]*Module
	deps       map[string][]*Module // module -> intra-graph dependencies
	dependents map[string][]*Module // module -> intra-graph reverse dependencies
	layers     [][]*Module
}

// Build constructs a Graph from modules, detects dependency cycles, and
// partitions the modules into topological layers using Kahn’s algorithm.
//
// Layer 0 contains modules with no intra-graph dependencies. Each subsequent
// layer k contains modules whose intra-graph dependencies all appear in layers
// strictly less than k.
func Build(modules []*Module) (*Graph, error) {
	byPath := make(map[string]*Module, len(modules))
	byLoc := make(map[Loc]string, len(modules))
	for _, m := range modules {
		if _, dup := byPath[m.Path]; dup {
			return nil, &DuplicateModuleError{Path: m.Path}
		}
		loc := m.Loc()
		if prev, dup := byLoc[loc]; dup {
			return nil, &DuplicateDirError{Loc: loc, First: prev, Second: m.Path}
		}
		byPath[m.Path] = m
		byLoc[loc] = m.Path
	}

	deps := make(map[string][]*Module, len(modules))
	dependents := make(map[string][]*Module, len(modules))
	inDegree := make(map[string]int, len(modules))

	for _, m := range modules {
		seen := make(map[string]bool)
		for _, req := range m.Requires {
			if req.Path == m.Path || seen[req.Path] {
				continue
			}
			dep, ok := byPath[req.Path]
			if !ok {
				continue
			}
			seen[req.Path] = true
			deps[m.Path] = append(deps[m.Path], dep)
			dependents[dep.Path] = append(dependents[dep.Path], m)
			inDegree[m.Path]++
		}
	}

	for p := range deps {
		slices.SortFunc(deps[p], compareModules)
	}
	for p := range dependents {
		slices.SortFunc(dependents[p], compareModules)
	}

	// Kahn’s algorithm grouped by level so independent modules share a layer.
	var current []*Module
	for _, m := range modules {
		if inDegree[m.Path] == 0 {
			current = append(current, m)
		}
	}
	slices.SortFunc(current, compareModules)

	var layers [][]*Module
	placed := 0
	for len(current) > 0 {
		layers = append(layers, current)
		placed += len(current)

		var next []*Module
		for _, m := range current {
			for _, dependent := range dependents[m.Path] {
				inDegree[dependent.Path]--
				if inDegree[dependent.Path] == 0 {
					next = append(next, dependent)
				}
			}
		}
		slices.SortFunc(next, compareModules)
		current = next
	}

	if placed != len(modules) {
		cycle := findCycle(byPath, deps, inDegree)
		return nil, &CycleError{Path: cycle}
	}

	return &Graph{
		modules:    byPath,
		deps:       deps,
		dependents: dependents,
		layers:     layers,
	}, nil
}

// Layers returns the modules partitioned into topological layers.
func (g *Graph) Layers() [][]*Module {
	return g.layers
}

// Modules returns all modules in topological order.
func (g *Graph) Modules() []*Module {
	var all []*Module
	for _, layer := range g.layers {
		all = append(all, layer...)
	}
	return all
}

// Module looks up a module by its Go module path.
func (g *Graph) Module(path string) (*Module, bool) {
	m, ok := g.modules[path]
	return m, ok
}

// DepsOf returns the sorted intra-graph dependencies of modPath.
func (g *Graph) DepsOf(modPath string) []*Module {
	return g.deps[modPath]
}

// DependentsOf returns the sorted intra-graph modules that depend on modPath.
func (g *Graph) DependentsOf(modPath string) []*Module {
	return g.dependents[modPath]
}

// TransitiveDeps returns the set of all module paths in g that are either in
// seeds or depended on (directly or transitively) by a module in seeds.
func (g *Graph) TransitiveDeps(seeds []string) map[string]bool {
	result := make(map[string]bool, len(seeds))
	queue := make([]string, 0, len(seeds))
	for _, s := range seeds {
		if _, ok := g.modules[s]; ok && !result[s] {
			result[s] = true
			queue = append(queue, s)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range g.deps[cur] {
			if !result[dep.Path] {
				result[dep.Path] = true
				queue = append(queue, dep.Path)
			}
		}
	}
	return result
}

// TransitiveDependents returns the set of all module paths in g that are either
// in seeds or depend (directly or transitively) on a module in seeds.
func (g *Graph) TransitiveDependents(seeds []string) map[string]bool {
	result := make(map[string]bool, len(seeds))
	queue := make([]string, 0, len(seeds))
	for _, s := range seeds {
		if _, ok := g.modules[s]; ok && !result[s] {
			result[s] = true
			queue = append(queue, s)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range g.dependents[cur] {
			if !result[dep.Path] {
				result[dep.Path] = true
				queue = append(queue, dep.Path)
			}
		}
	}
	return result
}

// Subgraph returns a new layered Graph containing only modules whose Path is
// present in selected.
func (g *Graph) Subgraph(selected map[string]bool) (*Graph, error) {
	var subset []*Module
	for _, m := range g.Modules() {
		if selected[m.Path] {
			subset = append(subset, m)
		}
	}
	return Build(subset)
}

func compareModules(a, b *Module) int {
	return strings.Compare(a.Path, b.Path)
}

func findCycle(byPath map[string]*Module, deps map[string][]*Module, remaining map[string]int) []string {
	var candidates []string
	for p, deg := range remaining {
		if deg > 0 {
			candidates = append(candidates, p)
		}
	}
	slices.Sort(candidates)

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(byPath))
	var stack []string
	var cycle []string

	var dfs func(string) bool
	dfs = func(u string) bool {
		state[u] = visiting
		stack = append(stack, u)
		for _, dep := range deps[u] {
			v := dep.Path
			if remaining[v] == 0 {
				continue
			}
			if state[v] == visiting {
				idx := slices.Index(stack, v)
				cycle = append([]string(nil), stack[idx:]...)
				cycle = append(cycle, v)
				return true
			}
			if state[v] == unvisited && dfs(v) {
				return true
			}
		}
		stack = stack[:len(stack)-1]
		state[u] = visited
		return false
	}

	for _, start := range candidates {
		if state[start] == unvisited && dfs(start) {
			return cycle
		}
	}
	return candidates
}
