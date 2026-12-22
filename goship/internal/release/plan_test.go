package release

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/apidiff"
	"go.pact.im/x/goship/internal/config"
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
		checkErr    func(t *testing.T, err error)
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
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				tagErr, ok := errors.AsType[*TagExistsError](err)
				if !ok || tagErr.Tag != "a/v0.1.0" || tagErr.Module != "example.com/a" {
					t.Fatalf("error = %T (%v), want *TagExistsError for a/v0.1.0", err, err)
				}
			},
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
			if tc.checkErr != nil {
				if err == nil {
					t.Fatalf("PlanFromSnapshot() = %+v, want error", plan)
				}
				tc.checkErr(t, err)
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
				if op.Type == OpTag {
					gotTags = append(gotTags, op.Tag.Module.Tag)
				}
			}
			if !slices.Equal(gotTags, tc.wantTags) {
				t.Fatalf("tags = %v, want %v", gotTags, tc.wantTags)
			}
		})
	}
}

func TestPlanFromSnapshotDiagnosticsAndTransitiveDeps(t *testing.T) {
	snap := &Snapshot{
		Repos: []RepoSnapshot{{
			Info: RepoInfo{
				Name:      "x",
				VCS:       "mem",
				Workspace: workspace.Info{Mode: workspace.ModeWork, File: workspace.DefaultWorkFile},
				Revision:  vcs.Revision{ID: "abc1234567", Label: "main"},
				Tag:       true,
			},
			Tags:   []string{"a/v1.0.0", "b/v1.0.0", "c/v1.0.0"},
			Policy: RepoPolicy{Tag: true, Exclude: []string{"ex"}},
		}},
		Modules: []*modgraph.Module{
			{Repo: "x", Path: "example.com/a", Dir: "a"},
			{
				Repo:     "x",
				Path:     "example.com/b",
				Dir:      "b",
				Requires: []modgraph.Require{{Path: "example.com/a", Version: "v1.0.0"}},
			},
			{
				Repo:     "x",
				Path:     "example.com/c",
				Dir:      "c",
				Requires: []modgraph.Require{{Path: "example.com/b", Version: "v1.0.0"}},
			},
			{
				Repo:     "x",
				Path:     "example.com/ex",
				Dir:      "ex",
				Requires: []modgraph.Require{{Path: "example.com/b", Version: "v1.0.0"}},
			},
		},
		Changes: map[string]ModuleChange{
			"example.com/a": {
				LatestTag:    "a/v1.0.0",
				LatestVer:    "v1.0.0",
				Changed:      true,
				ChangedFiles: 1,
				GoModChanged: true,
				APIDiff: &apidiff.ModuleDiff{
					Packages: []apidiff.PackageDiff{{
						Path:       "example.com/a",
						Compatible: []string{"Added: func()"},
					}},
				},
			},
			"example.com/b": {LatestTag: "b/v1.0.0", LatestVer: "v1.0.0", Changed: false},
			"example.com/c": {LatestTag: "c/v1.0.0", LatestVer: "v1.0.0", Changed: false},
		},
	}

	t.Run("check warn emits typed compatibility and transitive modTidy diagnostics", func(t *testing.T) {
		plan, err := PlanFromSnapshot(snap, PlanSpec{
			Spec:  version.Spec{Bump: version.BumpPatch},
			Check: config.CheckWarn,
		})
		if err != nil {
			t.Fatalf("PlanFromSnapshot: %v", err)
		}

		// Verify consumer update records transitive dep example.com/a.
		var consumerUpdate *DepUpdate
		for _, op := range plan.Ops {
			if op.Type != OpCommit {
				continue
			}
			for i := range op.Commit.Updates {
				if op.Commit.Updates[i].Path == "example.com/ex" {
					consumerUpdate = &op.Commit.Updates[i]
				}
			}
		}
		if consumerUpdate == nil {
			t.Fatal("missing consumer DepUpdate for example.com/ex")
		}
		if !slices.Equal(consumerUpdate.Deps, []string{"example.com/b"}) {
			t.Fatalf("consumer Deps = %v, want [example.com/b]", consumerUpdate.Deps)
		}
		if !slices.Equal(consumerUpdate.TransitiveDeps, []string{"example.com/a"}) {
			t.Fatalf("consumer TransitiveDeps = %v, want [example.com/a]", consumerUpdate.TransitiveDeps)
		}

		// Expect 1 APICompatibilityDiagnostic (for a) + 3 ModTidyDiagnostics (b, c, ex via transitive propagation).
		wantDiags := []Diagnostic{
			{
				Type: DiagnosticAPICompatibility,
				APICompatibility: APICompatibilityDiagnostic{
					Repo:         "x",
					Module:       "example.com/a",
					Dir:          "a",
					Kind:         apidiff.IssueCompatibleRequiresMinor,
					From:         "v1.0.0",
					To:           "v1.0.1",
					RequiredBump: version.BumpMinor,
				},
			},
			{
				Type: DiagnosticModTidy,
				ModTidy: ModTidyDiagnostic{
					Repo:        "x",
					Module:      "example.com/b",
					Dir:         "b",
					ChangedDeps: []string{"example.com/a"},
				},
			},
			{
				Type: DiagnosticModTidy,
				ModTidy: ModTidyDiagnostic{
					Repo:        "x",
					Module:      "example.com/c",
					Dir:         "c",
					ChangedDeps: []string{"example.com/b"},
				},
			},
			{
				Type: DiagnosticModTidy,
				ModTidy: ModTidyDiagnostic{
					Repo:        "x",
					Module:      "example.com/ex",
					Dir:         "ex",
					ChangedDeps: []string{"example.com/b"},
				},
			},
		}
		if len(plan.Diagnostics) != len(wantDiags) {
			t.Fatalf("Diagnostics = %+v, want %+v", plan.Diagnostics, wantDiags)
		}
		for i, want := range wantDiags {
			got := plan.Diagnostics[i]
			if got.Type != want.Type {
				t.Fatalf("diag[%d].Type = %q, want %q", i, got.Type, want.Type)
			}
			switch want.Type {
			case DiagnosticAPICompatibility:
				if got.APICompatibility != want.APICompatibility {
					t.Fatalf("diag[%d] = %+v, want %+v", i, got.APICompatibility, want.APICompatibility)
				}
			case DiagnosticModTidy:
				if got.ModTidy.Repo != want.ModTidy.Repo ||
					got.ModTidy.Module != want.ModTidy.Module ||
					got.ModTidy.Dir != want.ModTidy.Dir ||
					!slices.Equal(got.ModTidy.ChangedDeps, want.ModTidy.ChangedDeps) {
					t.Fatalf("diag[%d] = %+v, want %+v", i, got.ModTidy, want.ModTidy)
				}
			}
		}
	})

	t.Run("check error returns CompatibilityError", func(t *testing.T) {
		_, err := PlanFromSnapshot(snap, PlanSpec{
			Spec:  version.Spec{Bump: version.BumpPatch},
			Check: config.CheckError,
		})
		compatErr, ok := errors.AsType[*CompatibilityError](err)
		if !ok || compatErr.Module != "example.com/a" || len(compatErr.Issues) != 1 {
			t.Fatalf("error = %T (%v), want *CompatibilityError for example.com/a", err, err)
		}
	})

	t.Run("auto bump on v1 breaking returns MajorBumpRequiredError", func(t *testing.T) {
		breakingSnap := *snap
		breakingSnap.Changes = map[string]ModuleChange{
			"example.com/a": {
				LatestTag: "a/v1.0.0",
				LatestVer: "v1.0.0",
				Changed:   true,
				APIDiff: &apidiff.ModuleDiff{
					RemovedPackages: []string{"example.com/a/sub"},
				},
			},
			"example.com/b": {LatestTag: "b/v1.0.0", LatestVer: "v1.0.0"},
			"example.com/c": {LatestTag: "c/v1.0.0", LatestVer: "v1.0.0"},
		}
		_, err := PlanFromSnapshot(&breakingSnap, PlanSpec{
			Spec: version.Spec{Bump: version.BumpAuto},
		})
		majorErr, ok := errors.AsType[*MajorBumpRequiredError](err)
		if !ok || majorErr.Module != "example.com/a" || majorErr.From != "v1.0.0" {
			t.Fatalf("error = %T (%v), want *MajorBumpRequiredError", err, err)
		}
		if !strings.Contains(majorErr.Error(), "major bump") || majorErr.Unwrap() == nil {
			t.Fatalf("unexpected MajorBumpRequiredError formatting/unwrap: %v", majorErr)
		}
	})
}
