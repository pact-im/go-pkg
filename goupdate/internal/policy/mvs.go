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
	Path           string     `json:"path"`
	CurrentVersion string     `json:"currentVersion,omitzero"`
	TargetVersion  string     `json:"targetVersion,omitzero"`
	Reason         HoldReason `json:"reason"`
	CausedBy       string     `json:"causedBy,omitzero"`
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

// ReverseClose computes the reverse MVS closure of initialHolds over g.
// Any candidate requiring a held module at a disallowed version is also held.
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

	// Build reverse adjacency across all modules in g.Edges so multi-hop
	// transitive chains through intermediate non-candidate modules propagate.
	rev := make(map[string][]ImplicationEdge)
	for _, from := range slices.Sorted(maps.Keys(g.Edges)) {
		for _, edge := range g.Edges[from] {
			rev[edge.To] = append(rev[edge.To], edge)
		}
	}

	blocked := make(map[string]HoldRecord, len(held))
	maps.Copy(blocked, held)

	queue := slices.Sorted(maps.Keys(blocked))
	for len(queue) > 0 {
		b := queue[0]
		queue = queue[1:]
		curB := currentVersions[b]
		recB := blocked[b]

		for _, edge := range rev[b] {
			a := edge.From
			if _, alreadyBlocked := blocked[a]; alreadyBlocked {
				continue
			}
			// Upgrading A forces B >= edge.MinVersion. If B is already at or above
			// edge.MinVersion, A does not force B upward.
			if curB != "" && semver.IsValid(curB) && semver.IsValid(edge.MinVersion) &&
				semver.Compare(edge.MinVersion, curB) <= 0 {
				continue
			}
			// Version-specific policy holds (bump level, cooldown, Go version ceiling)
			// only block edges that actually force a disallowed version of B.
			switch recB.Reason.Code {
			case HoldBump:
				if curB != "" && CheckBump(recB.Reason.Bump, curB, edge.MinVersion) == nil {
					continue
				}
			case HoldGoVersion, HoldCooldown:
				if semver.IsValid(edge.MinVersion) && semver.IsValid(recB.TargetVersion) &&
					semver.Compare(edge.MinVersion, recB.TargetVersion) < 0 {
					continue
				}
			}

			causedBy := b
			if _, bHeld := held[b]; !bHeld && recB.CausedBy != "" {
				causedBy = recB.CausedBy
			}
			cause := recB.Reason
			recA := HoldRecord{
				Path:           a,
				CurrentVersion: currentVersions[a],
				TargetVersion:  candidateVersions[a],
				Reason: HoldReason{
					Code:            HoldTransitive,
					RequiredModule:  b,
					RequiredVersion: edge.MinVersion,
					Cause:           &cause,
				},
				CausedBy: causedBy,
			}
			blocked[a] = recA
			if _, isCand := candidateVersions[a]; isCand {
				held[a] = recA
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
