package release_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/txtar"

	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/vcs/memvcs"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

func loadMemRepo(t *testing.T, fixture string) *memvcs.Repo {
	t.Helper()
	ar, err := txtar.ParseFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatalf("parse fixture %s: %v", fixture, err)
	}
	files := make(map[string][]byte, len(ar.Files))
	for _, f := range ar.Files {
		files[f.Name] = f.Data
	}
	return memvcs.New(files)
}

func TestExecute(t *testing.T) {
	ctx := context.Background()
	ws, err := workspace.New(workspace.ModeAuto, "")
	if err != nil {
		t.Fatal(err)
	}

	type fileCheck struct {
		path    string
		contain []string
		absent  []string
	}

	tests := []struct {
		name           string
		fixture        string
		spec           string
		filter         modgraph.FilterOptions
		wantLayers     int
		wantCommits    int
		wantTags       []string
		wantPostUpdate int
		wantFiles      []fileCheck
	}{
		{
			name:        "layered 3-module release",
			fixture:     "layered.txtar",
			spec:        "v0.1.0",
			wantLayers:  3,
			wantCommits: 2,
			wantTags:    []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"},
			wantFiles: []fileCheck{
				{
					path:    "c/go.mod",
					contain: []string{"example.com/a v0.1.0", "example.com/b v0.1.0"},
				},
				{
					path:    "c/go.sum",
					contain: []string{"example.com/a v0.1.0 h1:", "example.com/b v0.1.0 h1:"},
				},
			},
		},
		{
			name:    "excluded consumer post-updates preserve local replace",
			fixture: "excluded_consumers.txtar",
			spec:    "v0.1.0",
			filter: modgraph.FilterOptions{
				Exclude: []string{"**/tests", "ex"},
			},
			wantLayers:     2,
			wantCommits:    2,
			wantTags:       []string{"a/v0.1.0", "b/v0.1.0"},
			wantPostUpdate: 2,
			wantFiles: []fileCheck{
				{
					path: "b/tests/go.mod",
					contain: []string{
						"example.com/a v0.1.0",
						"example.com/b v0.0.0-00010101000000-000000000000",
					},
				},
				{
					path:    "b/tests/go.sum",
					contain: []string{"example.com/a v0.1.0 h1:"},
					absent:  []string{"example.com/b v0.1.0"},
				},
				{
					path:    "ex/go.mod",
					contain: []string{"example.com/b v0.1.0"},
				},
				{
					path:    "ex/go.sum",
					contain: []string{"example.com/b v0.1.0 h1:"},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := loadMemRepo(t, tc.fixture)
			spec, err := version.ParseSpec(tc.spec, "")
			if err != nil {
				t.Fatal(err)
			}

			plan, err := release.BuildPlan(ctx, release.PlanOptions{
				VCS:       repo,
				Workspace: ws,
				Spec:      spec,
				Filter:    tc.filter,
			})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			if len(plan.Layers) != tc.wantLayers ||
				plan.TotalCommits != tc.wantCommits ||
				plan.TotalTags != len(tc.wantTags) ||
				len(plan.PostUpdates) != tc.wantPostUpdate {
				t.Fatalf(
					"plan layers=%d commits=%d tags=%d postUpdates=%d, want %d/%d/%d/%d",
					len(plan.Layers), plan.TotalCommits, plan.TotalTags, len(plan.PostUpdates),
					tc.wantLayers, tc.wantCommits, len(tc.wantTags), tc.wantPostUpdate,
				)
			}

			res, err := release.Execute(ctx, plan, release.ExecuteOptions{VCS: repo})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(res.Commits) != tc.wantCommits || res.Publish.PushHint == "" {
				t.Fatalf("result commits=%d pushHint=%q", len(res.Commits), res.Publish.PushHint)
			}
			if !slices.Equal(res.Publish.Tags, tc.wantTags) {
				t.Fatalf("tags = %v, want %v", res.Publish.Tags, tc.wantTags)
			}

			for _, fc := range tc.wantFiles {
				data, err := repo.ReadFile(ctx, res.Publish.FinalID, fc.path)
				if err != nil {
					t.Fatalf("ReadFile %s: %v", fc.path, err)
				}
				content := string(data)
				for _, sub := range fc.contain {
					if !strings.Contains(content, sub) {
						t.Errorf("%s missing %q:\n%s", fc.path, sub, content)
					}
				}
				for _, sub := range fc.absent {
					if strings.Contains(content, sub) {
						t.Errorf("%s unexpectedly contains %q:\n%s", fc.path, sub, content)
					}
				}
			}
		})
	}
}

func TestExecuteDuplicateTagAndChangedOnly(t *testing.T) {
	ctx := context.Background()
	repo := loadMemRepo(t, "layered.txtar")
	ws, err := workspace.New(workspace.ModeAuto, "")
	if err != nil {
		t.Fatal(err)
	}
	spec, err := version.ParseSpec("v0.1.0", "")
	if err != nil {
		t.Fatal(err)
	}

	plan, err := release.BuildPlan(ctx, release.PlanOptions{
		VCS:       repo,
		Workspace: ws,
		Spec:      spec,
	})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if _, err := release.Execute(ctx, plan, release.ExecuteOptions{VCS: repo}); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if _, err := release.BuildPlan(ctx, release.PlanOptions{
		VCS:       repo,
		Workspace: ws,
		Spec:      spec,
	}); err == nil {
		t.Fatal("expected tag conflict error on duplicate version")
	}

	repo.CommitFiles("update b", map[string][]byte{
		"b/b.go": []byte("package b\n\nconst V = 2\n"),
	})
	patchSpec, err := version.ParseSpec("patch", "")
	if err != nil {
		t.Fatal(err)
	}
	changedPlan, err := release.BuildPlan(ctx, release.PlanOptions{
		VCS:            repo,
		Workspace:      ws,
		Spec:           patchSpec,
		ChangedOnly:    true,
		WithDependents: true,
	})
	if err != nil {
		t.Fatalf("BuildPlan changed-only: %v", err)
	}
	if changedPlan.TotalModules != 2 || len(changedPlan.Layers) != 2 {
		t.Fatalf("changed plan modules=%d layers=%d, want 2/2", changedPlan.TotalModules, len(changedPlan.Layers))
	}
	if changedPlan.Layers[0].Modules[0].Tag != "b/v0.1.1" || changedPlan.Layers[1].Modules[0].Tag != "c/v0.1.1" {
		t.Fatalf("unexpected changed tags: %+v", changedPlan.Layers)
	}
}
