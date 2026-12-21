package policy

import (
	"fmt"
	"maps"
	"os"
	"slices"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"
)

// ImplicationEdge records that upgrading From implies To >= MinVersion under MVS.
type ImplicationEdge struct {
	From       string
	To         string
	MinVersion string
}

// Graph is the directed MVS implication graph built from candidate .mod files.
type Graph struct {
	// Edges maps From module path -> required dependencies of From@target.
	Edges map[string][]ImplicationEdge
}

// HoldRecord explains why a candidate upgrade was held back at CurrentVersion.
type HoldRecord struct {
	Path           string `json:"path"`
	CurrentVersion string `json:"currentVersion,omitzero"`
	TargetVersion  string `json:"targetVersion,omitzero"`
	Reason         string `json:"reason"`
	CausedBy       string `json:"causedBy,omitzero"`
}

// NewGraph allocates an empty MVS implication Graph.
func NewGraph() *Graph {
	return &Graph{
		Edges: make(map[string][]ImplicationEdge),
	}
}

// AddGoModFile parses goModPath in memory and records all require edges for modPath.
func (g *Graph) AddGoModFile(modPath, goModPath string) error {
	if goModPath == "" {
		return nil
	}
	data, err := os.ReadFile(goModPath)
	if err != nil {
		return fmt.Errorf("read cached go.mod for %s (%s): %w", modPath, goModPath, err)
	}
	return g.AddGoModBytes(modPath, goModPath, data)
}

// AddGoModBytes parses raw go.mod bytes and records all require edges for modPath.
func (g *Graph) AddGoModBytes(modPath, filename string, data []byte) error {
	mf, err := modfile.ParseLax(filename, data, nil)
	if err != nil {
		return fmt.Errorf("parse cached go.mod for %s: %w", modPath, err)
	}
	edges := make([]ImplicationEdge, 0, len(mf.Require))
	for _, r := range mf.Require {
		edges = append(edges, ImplicationEdge{
			From:       modPath,
			To:         r.Mod.Path,
			MinVersion: r.Mod.Version,
		})
	}
	g.Edges[modPath] = edges
	return nil
}

// ReverseClose computes the reverse MVS closure of initialHolds over g in
// O(|V| + |E|). Whenever candidate A@target requires a held module B at a
// version strictly higher than B's current version, A is also held with a
// causal explanation pointing to B.
func ReverseClose(
	g *Graph,
	currentVersions map[string]string,
	candidateVersions map[string]string,
	initialHolds map[string]HoldRecord,
) map[string]HoldRecord {
	held := make(map[string]HoldRecord, len(initialHolds))
	maps.Copy(held, initialHolds)

	if g == nil || len(held) == 0 {
		return held
	}

	// Build reverse adjacency: to -> sorted incoming edges from active candidates.
	rev := make(map[string][]ImplicationEdge)
	for _, from := range slices.Sorted(maps.Keys(g.Edges)) {
		if _, ok := candidateVersions[from]; !ok {
			continue
		}
		for _, edge := range g.Edges[from] {
			rev[edge.To] = append(rev[edge.To], edge)
		}
	}

	queue := slices.Sorted(maps.Keys(held))
	for len(queue) > 0 {
		b := queue[0]
		queue = queue[1:]
		curB := currentVersions[b]
		reasonB := held[b].Reason

		for _, edge := range rev[b] {
			a := edge.From
			if _, alreadyHeld := held[a]; alreadyHeld {
				continue
			}
			// Upgrading A forces B >= edge.MinVersion. If B is held at curB and
			// edge.MinVersion > curB (or B wasn't in the graph at all), A cannot upgrade.
			if curB != "" && semver.IsValid(curB) && semver.IsValid(edge.MinVersion) &&
				semver.Compare(edge.MinVersion, curB) <= 0 {
				continue
			}
			held[a] = HoldRecord{
				Path:           a,
				CurrentVersion: currentVersions[a],
				TargetVersion:  candidateVersions[a],
				Reason:         fmt.Sprintf("requires %s@%s (held: %s)", b, edge.MinVersion, reasonB),
				CausedBy:       b,
			}
			queue = append(queue, a)
		}
	}
	return held
}

// SortedHolds returns hold records sorted deterministically by module path.
func SortedHolds(held map[string]HoldRecord) []HoldRecord {
	keys := slices.Sorted(maps.Keys(held))
	out := make([]HoldRecord, len(keys))
	for i, k := range keys {
		out[i] = held[k]
	}
	return out
}
