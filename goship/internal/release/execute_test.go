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
	ws := &workspace.AutoLoader{}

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
			name:        "single-module repo without go.work",
			fixture:     "single.txtar",
			spec:        "v0.1.0",
			wantLayers:  1,
			wantCommits: 0,
			wantTags:    []string{"v0.1.0"},
		},
		{
			name:        "major-branch v2 single-module repo",
			fixture:     "major_branch_v2.txtar",
			spec:        "patch",
			wantLayers:  1,
			wantCommits: 0,
			wantTags:    []string{"v2.0.0"},
		},
		{
			name:    "root module with nested submodule and excluded example",
			fixture: "root_nested.txtar",
			spec:    "v0.1.0",
			filter: modgraph.FilterOptions{
				Exclude: []string{"example"},
			},
			wantLayers:     2,
			wantCommits:    2,
			wantTags:       []string{"v0.1.0", "sub/v0.1.0"},
			wantPostUpdate: 1,
			wantFiles: []fileCheck{
				{
					path:    "sub/go.mod",
					contain: []string{"example.com/root v0.1.0"},
				},
				{
					path:    "sub/go.sum",
					contain: []string{"example.com/root v0.1.0 h1:"},
				},
				{
					path:    "example/go.mod",
					contain: []string{"example.com/root v0.1.0"},
				},
				{
					path:    "example/go.sum",
					contain: []string{"example.com/root v0.1.0 h1:"},
				},
			},
		},
		{
			name:        "indirect intra-workspace dependency is bumped",
			fixture:     "indirect_dep.txtar",
			spec:        "v0.1.0",
			wantLayers:  3,
			wantCommits: 2,
			wantTags:    []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"},
			wantFiles: []fileCheck{
				{
					path:    "c/go.mod",
					contain: []string{"example.com/b v0.1.0", "example.com/a v0.1.0 // indirect"},
				},
				{
					path:    "c/go.sum",
					contain: []string{"example.com/a v0.1.0 h1:", "example.com/b v0.1.0 h1:"},
				},
			},
		},
		{
			name:        "submodule sub and sub/v2 simultaneous release",
			fixture:     "sub_v2.txtar",
			spec:        "patch",
			wantLayers:  2,
			wantCommits: 1,
			wantTags:    []string{"sub/v0.0.1", "sub/v2.0.0", "app/v0.0.1"},
			wantFiles: []fileCheck{
				{
					path:    "app/go.mod",
					contain: []string{"example.com/repo/sub/v2 v2.0.0"},
				},
				{
					path:    "app/go.sum",
					contain: []string{"example.com/repo/sub/v2 v2.0.0 h1:"},
				},
			},
		},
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
			spec, err := version.ParseSpec(tc.spec)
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

func TestExecuteLifecycle(t *testing.T) {
	ctx := context.Background()
	ws := &workspace.AutoLoader{}

	type fileCheck struct {
		path    string
		contain []string
		absent  []string
	}
	type step struct {
		name         string
		commitMsg    string
		editFiles    map[string][]byte
		spec         string
		changedOnly  bool
		skipExisting bool
		wantPlanErr  bool
		wantCommits  int
		wantTags     []string
		wantFiles    []fileCheck
	}

	tests := []struct {
		name    string
		fixture string
		steps   []step
	}{
		{
			name:    "single-module patch -> minor-rc -> pre -> release",
			fixture: "single.txtar",
			steps: []step{
				{
					name:        "initial patch",
					spec:        "patch",
					wantCommits: 0,
					wantTags:    []string{"v0.0.1"},
				},
				{
					name:        "start minor rc",
					commitMsg:   "add feature",
					editFiles:   map[string][]byte{"single.go": []byte("package single\n\nfunc Hello() string { return \"hi\" }\n")},
					spec:        "minor-rc",
					changedOnly: true,
					wantCommits: 0,
					wantTags:    []string{"v0.1.0-rc.1"},
				},
				{
					name:        "bump rc counter",
					commitMsg:   "tweak feature",
					editFiles:   map[string][]byte{"single.go": []byte("package single\n\nfunc Hello() string { return \"hey\" }\n")},
					spec:        "pre",
					changedOnly: true,
					wantCommits: 0,
					wantTags:    []string{"v0.1.0-rc.2"},
				},
				{
					name:        "graduate release",
					spec:        "release",
					wantCommits: 0,
					wantTags:    []string{"v0.1.0"},
				},
			},
		},
		{
			name:    "layered prerelease lifecycle updates dependent go.mod",
			fixture: "layered.txtar",
			steps: []step{
				{
					name:        "minor-rc across layers",
					spec:        "minor-rc",
					wantCommits: 2,
					wantTags:    []string{"a/v0.1.0-rc.1", "b/v0.1.0-rc.1", "c/v0.1.0-rc.1"},
					wantFiles: []fileCheck{
						{path: "c/go.mod", contain: []string{"example.com/a v0.1.0-rc.1", "example.com/b v0.1.0-rc.1"}},
					},
				},
				{
					name:        "pre bumps rc counter across layers",
					spec:        "pre",
					wantCommits: 2,
					wantTags:    []string{"a/v0.1.0-rc.2", "b/v0.1.0-rc.2", "c/v0.1.0-rc.2"},
					wantFiles: []fileCheck{
						{path: "c/go.mod", contain: []string{"example.com/a v0.1.0-rc.2", "example.com/b v0.1.0-rc.2"}},
					},
				},
				{
					name:        "release graduates all layers",
					spec:        "release",
					wantCommits: 2,
					wantTags:    []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"},
					wantFiles: []fileCheck{
						{path: "c/go.mod", contain: []string{"example.com/a v0.1.0", "example.com/b v0.1.0"}},
					},
				},
			},
		},
		{
			name:    "duplicate tag error, skip-existing, and changed-only dependents",
			fixture: "layered.txtar",
			steps: []step{
				{
					name:        "initial v0.1.0",
					spec:        "v0.1.0",
					wantCommits: 2,
					wantTags:    []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"},
				},
				{
					name:        "duplicate tag fails without skip-existing",
					spec:        "v0.1.0",
					wantPlanErr: true,
				},
				{
					name:         "all skipped fails with ErrNoModules",
					spec:         "v0.1.0",
					skipExisting: true,
					wantPlanErr:  true,
				},
				{
					name:        "edit b triggers b and dependent c only",
					commitMsg:   "update b",
					editFiles:   map[string][]byte{"b/b.go": []byte("package b\n\nconst V = 2\n")},
					spec:        "patch",
					changedOnly: true,
					wantCommits: 1,
					wantTags:    []string{"b/v0.1.1", "c/v0.1.1"},
				},
			},
		},
		{
			name:    "multi-major v1+v2 simultaneous release and nested change isolation",
			fixture: "multimajor.txtar",
			steps: []step{
				{
					name:        "initial release starts root at v0.0.1 and v2 at v2.0.0",
					spec:        "patch",
					wantCommits: 1,
					wantTags:    []string{"consumer/v0.0.1", "v0.0.1", "v2.0.0"},
				},
				{
					name:        "edit v2 only leaves root unchanged",
					commitMsg:   "update v2",
					editFiles:   map[string][]byte{"v2/foo.go": []byte("package foo\n\nfunc V2() int { return 22 }\n")},
					spec:        "patch",
					changedOnly: true,
					wantCommits: 1,
					wantTags:    []string{"consumer/v0.0.2", "v2.0.1"},
					wantFiles: []fileCheck{
						{path: "consumer/go.mod", contain: []string{"example.com/foo v0.0.1", "example.com/foo/v2 v2.0.1"}},
					},
				},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := loadMemRepo(t, tc.fixture)
			for _, st := range tc.steps {
				if len(st.editFiles) > 0 {
					repo.CommitFiles(st.commitMsg, st.editFiles)
				}
				spec, err := version.ParseSpec(st.spec)
				if err != nil {
					t.Fatalf("%s: ParseSpec(%q): %v", st.name, st.spec, err)
				}
				plan, err := release.BuildPlan(ctx, release.PlanOptions{
					VCS:            repo,
					Workspace:      ws,
					Spec:           spec,
					ChangedOnly:    st.changedOnly,
					WithDependents: true,
					SkipExisting:   st.skipExisting,
				})
				if st.wantPlanErr {
					if err == nil {
						t.Fatalf("%s: BuildPlan succeeded, want error", st.name)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s: BuildPlan: %v", st.name, err)
				}
				res, err := release.Execute(ctx, plan, release.ExecuteOptions{VCS: repo})
				if err != nil {
					t.Fatalf("%s: Execute: %v", st.name, err)
				}
				if len(res.Commits) != st.wantCommits {
					t.Fatalf("%s: commits = %d, want %d", st.name, len(res.Commits), st.wantCommits)
				}
				gotTags := slices.Clone(res.Publish.Tags)
				wantTags := slices.Clone(st.wantTags)
				slices.Sort(gotTags)
				slices.Sort(wantTags)
				if !slices.Equal(gotTags, wantTags) {
					t.Fatalf("%s: tags = %v, want %v", st.name, gotTags, wantTags)
				}
				for _, fc := range st.wantFiles {
					data, err := repo.ReadFile(ctx, res.Publish.FinalID, fc.path)
					if err != nil {
						t.Fatalf("%s: ReadFile %s: %v", st.name, fc.path, err)
					}
					content := string(data)
					for _, sub := range fc.contain {
						if !strings.Contains(content, sub) {
							t.Errorf("%s: %s missing %q:\n%s", st.name, fc.path, sub, content)
						}
					}
					for _, sub := range fc.absent {
						if strings.Contains(content, sub) {
							t.Errorf("%s: %s unexpectedly contains %q:\n%s", st.name, fc.path, sub, content)
						}
					}
				}
			}
		})
	}
}
