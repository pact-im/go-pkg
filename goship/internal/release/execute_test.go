package release_test

import (
	"context"
	"errors"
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

func singleRepo(repo *memvcs.Repo, policy release.RepoPolicy) []release.Repo {
	policy.Tag = true
	return []release.Repo{{
		VCS:       repo,
		Workspace: &workspace.AutoLoader{},
		Policy:    policy,
	}}
}

func collectResultStats(res *release.Result) (commits int, tags []string) {
	for _, rr := range res.Repos {
		commits += len(rr.Commits)
		tags = append(tags, rr.Publish.Tags...)
	}
	return commits, tags
}

type fileCheck struct {
	repo    string
	path    string
	contain []string
	absent  []string
}

func checkFiles(ctx context.Context, t *testing.T, repos map[string]*memvcs.Repo, res *release.Result, checks []fileCheck) {
	t.Helper()
	finalID := make(map[string]string, len(res.Repos))
	for _, rr := range res.Repos {
		finalID[rr.Repo] = rr.Publish.FinalID
	}
	for _, fc := range checks {
		repo := repos[fc.repo]
		id := finalID[fc.repo]
		data, err := repo.ReadFile(ctx, id, fc.path)
		if err != nil {
			t.Fatalf("ReadFile %s:%s: %v", fc.repo, fc.path, err)
		}
		content := string(data)
		for _, sub := range fc.contain {
			if !strings.Contains(content, sub) {
				t.Errorf("%s:%s missing %q:\n%s", fc.repo, fc.path, sub, content)
			}
		}
		for _, sub := range fc.absent {
			if strings.Contains(content, sub) {
				t.Errorf("%s:%s unexpectedly contains %q:\n%s", fc.repo, fc.path, sub, content)
			}
		}
	}
}

func TestExecute(t *testing.T) {
	ctx := t.Context()

	tests := []struct {
		name        string
		fixture     string
		spec        string
		exclude     []string
		wantLayers  int
		wantCommits int
		wantTags    []string
		wantFiles   []fileCheck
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
			name:        "root module with nested submodule and excluded example",
			fixture:     "root_nested.txtar",
			spec:        "v0.1.0",
			exclude:     []string{"example"},
			wantLayers:  2,
			wantCommits: 2,
			wantTags:    []string{"v0.1.0", "sub/v0.1.0"},
			wantFiles: []fileCheck{
				{path: "sub/go.mod", contain: []string{"example.com/root v0.1.0"}},
				{path: "sub/go.sum", contain: []string{"example.com/root v0.1.0 h1:"}},
				{path: "example/go.mod", contain: []string{"example.com/root v0.1.0"}},
				{path: "example/go.sum", contain: []string{"example.com/root v0.1.0 h1:"}},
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
				{path: "c/go.mod", contain: []string{"example.com/b v0.1.0", "example.com/a v0.1.0 // indirect"}},
				{path: "c/go.sum", contain: []string{"example.com/a v0.1.0 h1:", "example.com/b v0.1.0 h1:"}},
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
				{path: "app/go.mod", contain: []string{"example.com/repo/sub/v2 v2.0.0"}},
				{path: "app/go.sum", contain: []string{"example.com/repo/sub/v2 v2.0.0 h1:"}},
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
				{path: "c/go.mod", contain: []string{"example.com/a v0.1.0", "example.com/b v0.1.0"}},
				{path: "c/go.sum", contain: []string{"example.com/a v0.1.0 h1:", "example.com/b v0.1.0 h1:"}},
			},
		},
		{
			name:        "excluded consumer post-updates preserve local replace",
			fixture:     "excluded_consumers.txtar",
			spec:        "v0.1.0",
			exclude:     []string{"**/tests", "ex"},
			wantLayers:  2,
			wantCommits: 2,
			wantTags:    []string{"a/v0.1.0", "b/v0.1.0"},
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
				{path: "ex/go.mod", contain: []string{"example.com/b v0.1.0"}},
				{path: "ex/go.sum", contain: []string{"example.com/b v0.1.0 h1:"}},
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
			repos := singleRepo(repo, release.RepoPolicy{Exclude: tc.exclude})

			plan, err := release.BuildPlan(ctx, release.PlanOptions{
				Repos: repos,
				Spec:  spec,
			})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			if plan.TotalLayers != tc.wantLayers ||
				plan.TotalCommits != tc.wantCommits ||
				plan.TotalTags != len(tc.wantTags) {
				t.Fatalf(
					"plan layers=%d commits=%d tags=%d, want %d/%d/%d",
					plan.TotalLayers, plan.TotalCommits, plan.TotalTags,
					tc.wantLayers, tc.wantCommits, len(tc.wantTags),
				)
			}

			res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			commits, tags := collectResultStats(res)
			if commits != tc.wantCommits || len(res.Repos) != 1 || res.Repos[0].Publish.PushHint == "" {
				t.Fatalf("result commits=%d repos=%+v", commits, res.Repos)
			}
			if !slices.Equal(tags, tc.wantTags) {
				t.Fatalf("tags = %v, want %v", tags, tc.wantTags)
			}
			checkFiles(ctx, t, map[string]*memvcs.Repo{"": repo}, res, tc.wantFiles)
		})
	}
}

func TestExecuteLifecycle(t *testing.T) {
	ctx := t.Context()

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
			repos := singleRepo(repo, release.RepoPolicy{})
			for _, st := range tc.steps {
				if len(st.editFiles) > 0 {
					repo.CommitFiles(st.commitMsg, st.editFiles)
				}
				spec, err := version.ParseSpec(st.spec)
				if err != nil {
					t.Fatalf("%s: ParseSpec(%q): %v", st.name, st.spec, err)
				}
				plan, err := release.BuildPlan(ctx, release.PlanOptions{
					Repos:          repos,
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
				res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
				if err != nil {
					t.Fatalf("%s: Execute: %v", st.name, err)
				}
				commits, gotTags := collectResultStats(res)
				if commits != st.wantCommits {
					t.Fatalf("%s: commits = %d, want %d", st.name, commits, st.wantCommits)
				}
				wantTags := slices.Clone(st.wantTags)
				slices.Sort(gotTags)
				slices.Sort(wantTags)
				if !slices.Equal(gotTags, wantTags) {
					t.Fatalf("%s: tags = %v, want %v", st.name, gotTags, wantTags)
				}
				checkFiles(ctx, t, map[string]*memvcs.Repo{"": repo}, res, st.wantFiles)
			}
		})
	}
}

func TestExecuteMultiRepo(t *testing.T) {
	ctx := t.Context()

	t.Run("polyrepo lib + consumer-only app bumps app without tagging", func(t *testing.T) {
		lib := memvcs.New(map[string][]byte{
			"LICENSE": []byte("MIT\n"),
			"go.mod":  []byte("module example.com/lib\n\ngo 1.27.0\n"),
			"lib.go":  []byte("package lib\n\nfunc V() int { return 1 }\n"),
		})
		app := memvcs.New(map[string][]byte{
			"go.mod":  []byte("module example.com/app\n\ngo 1.27.0\n\nrequire example.com/lib v0.0.0\n"),
			"main.go": []byte("package main\n\nimport \"example.com/lib\"\n\nfunc main() { _ = lib.V() }\n"),
		})

		repos := []release.Repo{
			{Name: "lib", VCS: lib, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: true}},
			{Name: "app", VCS: app, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: false}},
		}
		spec, _ := version.ParseSpec("v0.1.0")

		plan, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
		if err != nil {
			t.Fatalf("BuildPlan: %v", err)
		}
		if !slices.Equal(plan.PushOrder, []string{"lib", "app"}) {
			t.Fatalf("PushOrder = %v, want [lib app]", plan.PushOrder)
		}
		if plan.TotalTags != 1 || plan.TotalCommits != 1 {
			t.Fatalf("plan tags=%d commits=%d, want 1/1", plan.TotalTags, plan.TotalCommits)
		}

		res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		commits, tags := collectResultStats(res)
		if commits != 1 || !slices.Equal(tags, []string{"v0.1.0"}) {
			t.Fatalf("commits=%d tags=%v, want 1/[v0.1.0]", commits, tags)
		}
		checkFiles(ctx, t, map[string]*memvcs.Repo{"lib": lib, "app": app}, res, []fileCheck{
			{repo: "app", path: "go.mod", contain: []string{"example.com/lib v0.1.0"}},
			{repo: "app", path: "go.sum", contain: []string{"example.com/lib v0.1.0 h1:"}},
		})
	})

	t.Run("cross-repo ping-pong repoA -> repoB -> repoA and repo overrides", func(t *testing.T) {
		repoA := memvcs.New(map[string][]byte{
			"go.work":     []byte("go 1.27.0\n\nuse (\n\t./base\n\t./top\n)\n"),
			"base/go.mod": []byte("module example.com/base\n\ngo 1.27.0\n"),
			"base/b.go":   []byte("package base\n"),
			"top/go.mod":  []byte("module example.com/top\n\ngo 1.27.0\n\nrequire example.com/mid v0.0.0\n"),
			"top/t.go":    []byte("package top\n"),
		})
		repoB := memvcs.New(map[string][]byte{
			"go.mod": []byte("module example.com/mid\n\ngo 1.27.0\n\nrequire example.com/base v0.0.0\n"),
			"m.go":   []byte("package mid\n"),
		})

		repos := []release.Repo{
			{Name: "repoA", VCS: repoA, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: true}},
			{Name: "repoB", VCS: repoB, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: true}},
		}
		spec, _ := version.ParseSpec("patch")
		overrides, _, err := version.ParseOverrides([]string{"repoB=minor"})
		if err != nil {
			t.Fatal(err)
		}

		plan, err := release.BuildPlan(ctx, release.PlanOptions{
			Repos:     repos,
			Spec:      spec,
			Overrides: overrides,
		})
		if err != nil {
			t.Fatalf("BuildPlan: %v", err)
		}
		if plan.TotalLayers != 3 || plan.TotalCommits != 2 || plan.TotalTags != 3 {
			t.Fatalf("plan layers=%d commits=%d tags=%d, want 3/2/3", plan.TotalLayers, plan.TotalCommits, plan.TotalTags)
		}
		if !slices.Equal(plan.PushOrder, []string{"repoA", "repoB"}) {
			t.Fatalf("PushOrder = %v, want [repoA repoB]", plan.PushOrder)
		}

		res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		_, tags := collectResultStats(res)
		slices.Sort(tags)
		wantTags := []string{"base/v0.0.1", "top/v0.0.1", "v0.1.0"}
		if !slices.Equal(tags, wantTags) {
			t.Fatalf("tags = %v, want %v", tags, wantTags)
		}
		checkFiles(ctx, t, map[string]*memvcs.Repo{"repoA": repoA, "repoB": repoB}, res, []fileCheck{
			{repo: "repoB", path: "go.mod", contain: []string{"example.com/base v0.0.1"}},
			{repo: "repoB", path: "go.sum", contain: []string{"example.com/base v0.0.1 h1:"}},
			{repo: "repoA", path: "top/go.mod", contain: []string{"example.com/mid v0.1.0"}},
			{repo: "repoA", path: "top/go.sum", contain: []string{"example.com/mid v0.1.0 h1:"}},
		})
	})

	t.Run("ambiguous bare dir target across repos fails with hint", func(t *testing.T) {
		r1 := memvcs.New(map[string][]byte{"go.mod": []byte("module example.com/r1\n\ngo 1.27.0\n"), "a.go": []byte("package r1\n")})
		r2 := memvcs.New(map[string][]byte{"go.mod": []byte("module example.com/r2\n\ngo 1.27.0\n"), "a.go": []byte("package r2\n")})
		repos := []release.Repo{
			{Name: "r1", VCS: r1, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: true}},
			{Name: "r2", VCS: r2, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: true}},
		}
		spec, _ := version.ParseSpec("patch")
		_, err := release.BuildPlan(ctx, release.PlanOptions{
			Repos:   repos,
			Targets: []string{"."},
			Spec:    spec,
		})
		ambErr, ok := errors.AsType[*modgraph.AmbiguousTargetError](err)
		if !ok || ambErr.Target != "." || !slices.Equal(ambErr.Repos, []string{"r1", "r2"}) {
			t.Fatalf("expected *modgraph.AmbiguousTargetError, got %T (%v)", err, err)
		}
	})
}

func TestExecuteTransitiveGoSumAndModTidyDiagnostics(t *testing.T) {
	ctx := t.Context()

	// netchan (L0) <- process (L1) <- example (excluded consumer).
	// example/go.mod requires only process (not netchan, pruned under Go 1.17+),
	// while example/go.sum carries checksums for both process and netchan.
	repo := memvcs.New(map[string][]byte{
		"go.work":            []byte("go 1.27.0\n\nuse (\n\t./netchan\n\t./process\n\t./example\n)\n"),
		"netchan/go.mod":     []byte("module example.com/netchan\n\ngo 1.27.0\n"),
		"netchan/netchan.go": []byte("package netchan\n\nconst V = 1\n"),
		"process/go.mod":     []byte("module example.com/process\n\ngo 1.27.0\n\nrequire example.com/netchan v0.0.29\n"),
		"process/go.sum":     []byte("example.com/netchan v0.0.29 h1:oldnetzip=\nexample.com/netchan v0.0.29/go.mod h1:oldnetmod=\n"),
		"process/process.go": []byte("package process\n\nconst V = 1\n"),
		"example/go.mod":     []byte("module example.com/example\n\ngo 1.27.0\n\nrequire example.com/process v0.0.29\n"),
		"example/go.sum": []byte(
			"example.com/netchan v0.0.29 h1:oldnetzip=\n" +
				"example.com/netchan v0.0.29/go.mod h1:oldnetmod=\n" +
				"example.com/process v0.0.29 h1:oldproczip=\n" +
				"example.com/process v0.0.29/go.mod h1:oldprocmod=\n",
		),
		"example/main.go": []byte("package main\n\nfunc main() {}\n"),
	})
	rev0, err := repo.ResolveRev(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	repo.AddTag("netchan/v0.0.29", rev0.ID)
	repo.AddTag("process/v0.0.29", rev0.ID)

	// Code-only edit in netchan (no go.mod change) should emit zero ModTidyDiagnostics
	// while still updating transitive netchan checksums in example/go.sum.
	repo.CommitFiles("edit netchan code only", map[string][]byte{
		"netchan/netchan.go": []byte("package netchan\n\nconst V = 2\n"),
	})

	repos := singleRepo(repo, release.RepoPolicy{Exclude: []string{"example"}})
	spec, err := version.ParseSpec("patch")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if len(plan.Diagnostics) != 0 {
		t.Fatalf("unexpected diagnostics for code-only edit: %+v", plan.Diagnostics)
	}

	res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	checkFiles(ctx, t, map[string]*memvcs.Repo{"": repo}, res, []fileCheck{
		{
			path:    "example/go.mod",
			contain: []string{"example.com/process v0.0.30"},
			absent:  []string{"example.com/netchan"},
		},
		{
			path: "example/go.sum",
			contain: []string{
				"example.com/netchan v0.0.30 h1:",
				"example.com/netchan v0.0.30/go.mod h1:",
				"example.com/process v0.0.30 h1:",
				"example.com/process v0.0.30/go.mod h1:",
			},
			absent: []string{
				"example.com/netchan v0.0.29",
				"example.com/process v0.0.29",
			},
		},
	})

	// Now modify netchan/go.mod and plan the next patch release:
	// process and example should both receive ModTidyDiagnostic via transitive propagation.
	repo.CommitFiles("update netchan go.mod", map[string][]byte{
		"netchan/go.mod": []byte("module example.com/netchan\n\ngo 1.27.0\n\nrequire example.com/ext v1.0.0\n"),
	})
	plan2, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
	if err != nil {
		t.Fatalf("BuildPlan after go.mod edit: %v", err)
	}
	var gotTidyMods []string
	for _, d := range plan2.Diagnostics {
		if d.Type == release.DiagnosticModTidy {
			gotTidyMods = append(gotTidyMods, d.ModTidy.Module)
		}
	}
	wantTidyMods := []string{"example.com/process", "example.com/example"}
	if !slices.Equal(gotTidyMods, wantTidyMods) {
		t.Fatalf("ModTidyDiagnostic modules = %v, want %v", gotTidyMods, wantTidyMods)
	}
}
