package release

import (
	"slices"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

func TestPlanFromSnapshot(t *testing.T) {
	baseSnap := &Snapshot{
		Repos: []RepoSnapshot{{
			Info: RepoInfo{
				VCS:       "mem",
				Workspace: workspace.Info{Mode: workspace.ModeWork, File: workspace.DefaultWorkFile},
				Revision:  vcs.Revision{ID: "abc1234567", Label: "main"},
				Tag:       true,
			},
			Tags:   []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"},
			Policy: RepoPolicy{Tag: true},
		}},
		Modules: []*modgraph.Module{
			{Path: "example.com/a", Dir: "a"},
			{
				Path:     "example.com/b",
				Dir:      "b",
				Requires: []modgraph.Require{{Path: "example.com/a", Version: "v0.1.0"}},
			},
			{
				Path: "example.com/c",
				Dir:  "c",
				Requires: []modgraph.Require{
					{Path: "example.com/a", Version: "v0.1.0"},
					{Path: "example.com/b", Version: "v0.1.0"},
				},
			},
		},
		Changes: map[string]ModuleChange{
			"example.com/a": {LatestTag: "a/v0.1.0", LatestVer: "v0.1.0", Changed: false},
			"example.com/b": {
				LatestTag:    "b/v0.1.0",
				LatestVer:    "v0.1.0",
				Changed:      true,
				ChangedFiles: 2,
			},
			"example.com/c": {LatestTag: "c/v0.1.0", LatestVer: "v0.1.0", Changed: false},
		},
	}

	tests := []struct {
		name        string
		spec        PlanSpec
		wantLayers  int
		wantCommits int
		wantTags    []string
		wantErrSub  string
	}{
		{
			name: "uniform explicit version across all 3 layers",
			spec: PlanSpec{
				Spec: version.Spec{Explicit: "v0.2.0"},
			},
			wantLayers:  3,
			wantCommits: 2,
			wantTags:    []string{"a/v0.2.0", "b/v0.2.0", "c/v0.2.0"},
		},
		{
			name: "changed only with transitive dependents",
			spec: PlanSpec{
				Spec:           version.Spec{Bump: version.BumpPatch},
				ChangedOnly:    true,
				WithDependents: true,
			},
			wantLayers:  2,
			wantCommits: 1,
			wantTags:    []string{"b/v0.1.1", "c/v0.1.1"},
		},
		{
			name: "changed only without dependents",
			spec: PlanSpec{
				Spec:           version.Spec{Bump: version.BumpPatch},
				ChangedOnly:    true,
				WithDependents: false,
			},
			wantLayers:  1,
			wantCommits: 0,
			wantTags:    []string{"b/v0.1.1"},
		},
		{
			name: "existing tag fails without skip-existing",
			spec: PlanSpec{
				Spec: version.Spec{Explicit: "v0.1.0"},
			},
			wantErrSub: "already exists",
		},
		{
			name: "per-module override with skip-existing",
			spec: PlanSpec{
				Spec:         version.Spec{Explicit: "v0.1.0"},
				Overrides:    map[string]version.Spec{"b": {Explicit: "v0.2.0"}},
				SkipExisting: true,
			},
			wantLayers:  1,
			wantCommits: 0,
			wantTags:    []string{"b/v0.2.0"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := PlanFromSnapshot(baseSnap, tc.spec)
			if tc.wantErrSub != "" {
				if err == nil {
					t.Fatalf("PlanFromSnapshot() = %+v, want error", plan)
				}
				if !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("error = %q, want substring %q", err, tc.wantErrSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("PlanFromSnapshot() unexpected error: %v", err)
			}
			if plan.TotalLayers != tc.wantLayers {
				t.Fatalf("layers = %d, want %d", plan.TotalLayers, tc.wantLayers)
			}
			if plan.TotalCommits != tc.wantCommits {
				t.Fatalf("commits = %d, want %d", plan.TotalCommits, tc.wantCommits)
			}
			var gotTags []string
			for _, op := range plan.Ops {
				if op.Kind == OpTag {
					gotTags = append(gotTags, op.Module.Tag)
				}
			}
			if !slices.Equal(gotTags, tc.wantTags) {
				t.Fatalf("tags = %v, want %v", gotTags, tc.wantTags)
			}
		})
	}
}
