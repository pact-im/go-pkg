package release_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/gitvcs"
	"go.pact.im/x/goship/internal/vcs/vcstest"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

func TestReleaseIntegration(t *testing.T) {
	vcstest.SkipIfShort(t)
	ctx := t.Context()
	policy := release.RepoPolicy{Tag: true, Exclude: []string{"_tools"}}
	ws := &workspace.WorkLoader{}

	for _, h := range vcstest.RealHarnesses() {
		t.Run(h.Name, func(t *testing.T) {
			vcstest.RequireBinaries(t, h.Binaries...)

			fx := h.Setup(t, "workspace.txtar")
			v := fx.VCS
			repos := []release.Repo{{VCS: v, Workspace: ws, Policy: policy}}

			// 1. Inspect discovers 3 layers and skips _tools.
			ins, err := release.Inspect(ctx, release.InspectOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if len(ins.Layers) != 3 {
				t.Fatalf("Inspect layers = %d, want 3", len(ins.Layers))
			}

			// 2. Plan & execute initial v0.1.0 release across all 3 layers.
			spec, err := version.ParseSpec("v0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			plan, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			if plan.TotalModules != 3 || plan.TotalCommits != 2 || plan.TotalTags != 3 {
				t.Fatalf(
					"plan = %d modules / %d commits / %d tags, want 3/2/3",
					plan.TotalModules, plan.TotalCommits, plan.TotalTags,
				)
			}

			res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(res.Repos) != 1 || len(res.Repos[0].Commits) != 2 {
				t.Fatalf("Execute repos = %+v, want 1 repo with 2 commits", res.Repos)
			}

			assertHasTags(ctx, t, v, []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"})

			finalID := res.Repos[0].Publish.FinalID
			cMod, err := v.ReadFile(ctx, finalID, "c/go.mod")
			if err != nil {
				t.Fatalf("ReadFile c/go.mod: %v", err)
			}
			for _, want := range []string{"example.com/a v0.1.0", "example.com/b v0.1.0"} {
				if !strings.Contains(string(cMod), want) {
					t.Fatalf("c/go.mod missing %q:\n%s", want, cMod)
				}
			}
			cSum, err := v.ReadFile(ctx, finalID, "c/go.sum")
			if err != nil {
				t.Fatalf("ReadFile c/go.sum: %v", err)
			}
			for _, want := range []string{"example.com/a v0.1.0 h1:", "example.com/b v0.1.0 h1:"} {
				if !strings.Contains(string(cSum), want) {
					t.Fatalf("c/go.sum missing %q:\n%s", want, cSum)
				}
			}

			// 3. Edit only b, then run a changed-only patch release.
			fx.CommitFile(t, "b/b.go", "package b\n\nconst V = 2\n")
			patchSpec, err := version.ParseSpec("patch")
			if err != nil {
				t.Fatal(err)
			}
			changedPlan, err := release.BuildPlan(ctx, release.PlanOptions{
				Repos:          repos,
				Spec:           patchSpec,
				ChangedOnly:    true,
				WithDependents: true,
			})
			if err != nil {
				t.Fatalf("BuildPlan changed: %v", err)
			}
			if changedPlan.TotalModules != 2 || changedPlan.TotalLayers != 2 {
				t.Fatalf(
					"changed plan = %d modules / %d layers, want 2/2",
					changedPlan.TotalModules, changedPlan.TotalLayers,
				)
			}
			_, err = release.Execute(ctx, changedPlan, release.ExecuteOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Execute changed: %v", err)
			}
			assertHasTags(ctx, t, v, []string{"b/v0.1.1", "c/v0.1.1"})
		})
	}
}

func TestSingleModuleIntegration(t *testing.T) {
	vcstest.SkipIfShort(t)
	ctx := t.Context()
	ws := &workspace.AutoLoader{}

	for _, h := range vcstest.RealHarnesses() {
		t.Run(h.Name, func(t *testing.T) {
			vcstest.RequireBinaries(t, h.Binaries...)

			fx := h.Setup(t, "single.txtar")
			repos := []release.Repo{{
				VCS:       fx.VCS,
				Workspace: ws,
				Policy:    release.RepoPolicy{Tag: true},
			}}

			// 1. Initial release with no go.work creates 0 commits and 1 tag.
			spec, err := version.ParseSpec("v0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			plan, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
			if err != nil {
				t.Fatalf("BuildPlan initial: %v", err)
			}
			if len(plan.Repos) != 1 || plan.Repos[0].Workspace.Mode != workspace.ModeWalk {
				t.Fatalf("Repos = %+v, want 1 walk repo", plan.Repos)
			}
			if plan.TotalCommits != 0 || plan.TotalTags != 1 {
				t.Fatalf("plan commits=%d tags=%d, want 0/1", plan.TotalCommits, plan.TotalTags)
			}
			res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Execute initial: %v", err)
			}
			if len(res.Repos) != 1 || len(res.Repos[0].Commits) != 0 {
				t.Fatalf("initial result = %+v, want 0 commits", res.Repos)
			}
			if !slices.Equal(res.Repos[0].Publish.Tags, []string{"v0.1.0"}) {
				t.Fatalf("initial tags = %v, want [v0.1.0]", res.Repos[0].Publish.Tags)
			}

			// 2. Edit single.go and run a changed-only patch release -> v0.1.1.
			updated := "package single\n\nfunc Hello() string { return \"updated\" }\n"
			fx.CommitFile(t, "single.go", updated)
			patchSpec, err := version.ParseSpec("patch")
			if err != nil {
				t.Fatal(err)
			}
			plan2, err := release.BuildPlan(ctx, release.PlanOptions{
				Repos:       repos,
				Spec:        patchSpec,
				ChangedOnly: true,
			})
			if err != nil {
				t.Fatalf("BuildPlan patch: %v", err)
			}
			res2, err := release.Execute(ctx, plan2, release.ExecuteOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Execute patch: %v", err)
			}
			if len(res2.Repos) != 1 || len(res2.Repos[0].Commits) != 0 {
				t.Fatalf("patch result = %+v, want 0 commits", res2.Repos)
			}
			if !slices.Equal(res2.Repos[0].Publish.Tags, []string{"v0.1.1"}) {
				t.Fatalf("patch tags = %v, want [v0.1.1]", res2.Repos[0].Publish.Tags)
			}
		})
	}
}

func TestMixedVCSMultiRepoIntegration(t *testing.T) {
	vcstest.SkipIfShort(t)
	vcstest.RequireBinaries(t, "git", "fossil")
	ctx := t.Context()

	// Upstream library repo in Git, downstream consumer-only app repo in Fossil.
	libVCS := vcstest.GitHarness().Setup(t, "single.txtar").VCS
	appVCS := vcstest.FossilHarness().Setup(t, "consumer_app.txtar").VCS

	repos := []release.Repo{
		{
			Name:      "lib",
			VCS:       libVCS,
			Workspace: &workspace.AutoLoader{},
			Policy:    release.RepoPolicy{Tag: true},
		},
		{
			Name:      "app",
			VCS:       appVCS,
			Workspace: &workspace.AutoLoader{},
			Policy:    release.RepoPolicy{Tag: false},
		},
	}

	spec, err := version.ParseSpec("v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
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
	if len(res.Repos) != 2 {
		t.Fatalf("result repos = %d, want 2", len(res.Repos))
	}

	assertHasTags(ctx, t, libVCS, []string{"v0.2.0"})
	appTags, err := appVCS.Tags(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(appTags, "v0.2.0") {
		t.Fatalf("consumer-only app repo was unexpectedly tagged: %v", appTags)
	}

	appFinalID := res.Repos[1].Publish.FinalID
	appMod, err := appVCS.ReadFile(ctx, appFinalID, "go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(appMod), "example.com/single v0.2.0") {
		t.Fatalf("app go.mod not bumped:\n%s", appMod)
	}
	appSum, err := appVCS.ReadFile(ctx, appFinalID, "go.sum")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(appSum), "example.com/single v0.2.0 h1:") {
		t.Fatalf("app go.sum missing checksum:\n%s", appSum)
	}
}

func TestMixedVCSPingPongIntegration(t *testing.T) {
	vcstest.SkipIfShort(t)
	vcstest.RequireBinaries(t, "git", "fossil")
	ctx := t.Context()

	// Cross-repo ping-pong across real VCS backends:
	// example.com/base (Git, L0) -> example.com/mid (Fossil, L1) -> example.com/top (Git, L2).
	repoAVCS := vcstest.GitHarness().Setup(t, "pingpong_a.txtar").VCS
	repoBVCS := vcstest.FossilHarness().Setup(t, "pingpong_b.txtar").VCS

	repos := []release.Repo{
		{
			Name:      "repoA",
			VCS:       repoAVCS,
			Workspace: &workspace.WorkLoader{},
			Policy:    release.RepoPolicy{Tag: true},
		},
		{
			Name:      "repoB",
			VCS:       repoBVCS,
			Workspace: &workspace.AutoLoader{},
			Policy:    release.RepoPolicy{Tag: true},
		},
	}

	spec, err := version.ParseSpec("patch")
	if err != nil {
		t.Fatal(err)
	}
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
		t.Fatalf(
			"plan layers=%d commits=%d tags=%d, want 3/2/3",
			plan.TotalLayers, plan.TotalCommits, plan.TotalTags,
		)
	}
	if !slices.Equal(plan.PushOrder, []string{"repoA", "repoB"}) {
		t.Fatalf("PushOrder = %v, want [repoA repoB]", plan.PushOrder)
	}

	res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Repos) != 2 {
		t.Fatalf("result repos = %d, want 2", len(res.Repos))
	}

	assertHasTags(ctx, t, repoAVCS, []string{"base/v0.0.1", "top/v0.0.1"})
	assertHasTags(ctx, t, repoBVCS, []string{"v0.1.0"})

	finalByRepo := make(map[string]string, len(res.Repos))
	for _, rr := range res.Repos {
		finalByRepo[rr.Repo] = rr.Publish.FinalID
	}

	midMod, err := repoBVCS.ReadFile(ctx, finalByRepo["repoB"], "go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(midMod), "example.com/base v0.0.1") {
		t.Fatalf("repoB go.mod not bumped:\n%s", midMod)
	}
	midSum, err := repoBVCS.ReadFile(ctx, finalByRepo["repoB"], "go.sum")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(midSum), "example.com/base v0.0.1 h1:") {
		t.Fatalf("repoB go.sum missing checksum:\n%s", midSum)
	}

	topMod, err := repoAVCS.ReadFile(ctx, finalByRepo["repoA"], "top/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(topMod), "example.com/mid v0.1.0") {
		t.Fatalf("repoA top/go.mod not bumped:\n%s", topMod)
	}
	topSum, err := repoAVCS.ReadFile(ctx, finalByRepo["repoA"], "top/go.sum")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(topSum), "example.com/mid v0.1.0 h1:") {
		t.Fatalf("repoA top/go.sum missing checksum:\n%s", topSum)
	}
}

// TestWorkingTreeIsolation verifies across all VCS backends that uncommitted
// edits and untracked files (including nested modules) do not break a release
// and are preserved in the working tree.
func TestWorkingTreeIsolation(t *testing.T) {
	vcstest.SkipIfShort(t)
	ctx := t.Context()
	policy := release.RepoPolicy{Tag: true, Exclude: []string{"_tools"}}
	spec, err := version.ParseSpec("v0.1.0")
	if err != nil {
		t.Fatal(err)
	}

	for _, h := range vcstest.RealHarnesses() {
		t.Run(h.Name, func(t *testing.T) {
			vcstest.RequireBinaries(t, h.Binaries...)

			fx := h.Setup(t, "workspace.txtar")
			dirtyA := filepath.Join(fx.Dir, "a", "a.go")
			scratch := filepath.Join(fx.Dir, "scratch.txt")
			nestedMod := filepath.Join(fx.Dir, "untracked_mod", "go.mod")

			vcstest.WriteFile(t, dirtyA, "package a\n\n// uncommitted edit\n")
			vcstest.WriteFile(t, scratch, "keep me\n")
			vcstest.WriteFile(t, nestedMod, "module example.com/untracked\n\ngo 1.27.0\n")

			repos := []release.Repo{{
				VCS:       fx.VCS,
				Workspace: &workspace.WorkLoader{},
				Policy:    policy,
			}}
			plan, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			if _, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos}); err != nil {
				t.Fatalf("Execute: %v", err)
			}

			assertHasTags(ctx, t, fx.VCS, []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"})
			gotA, err := os.ReadFile(dirtyA)
			if err != nil || !strings.Contains(string(gotA), "uncommitted edit") {
				t.Fatalf("dirty a/a.go was lost: %q (%v)", gotA, err)
			}
			gotScratch, err := os.ReadFile(scratch)
			if err != nil || string(gotScratch) != "keep me\n" {
				t.Fatalf("untracked scratch.txt was lost: %q (%v)", gotScratch, err)
			}
		})
	}
}

// TestNonCurrentBranchRelease verifies across branch/bookmark-capable VCS
// backends that releasing an explicit -rev advances only that branch/bookmark
// without moving main.
func TestNonCurrentBranchRelease(t *testing.T) {
	vcstest.SkipIfShort(t)
	ctx := t.Context()
	policy := release.RepoPolicy{Tag: true, Exclude: []string{"_tools"}}
	spec, err := version.ParseSpec("v0.1.0")
	if err != nil {
		t.Fatal(err)
	}

	for _, h := range vcstest.RealHarnesses() {
		t.Run(h.Name, func(t *testing.T) {
			vcstest.RequireBinaries(t, h.Binaries...)

			fx := h.Setup(t, "workspace.txtar")
			if fx.CreateBranch == nil {
				t.Skipf("%s harness does not define named non-current branch creation", h.Name)
			}

			fx.CreateBranch(t, "release-branch")
			startMain, err := fx.VCS.ResolveRev(ctx, "main")
			if err != nil {
				t.Fatalf("ResolveRev(main): %v", err)
			}

			repos := []release.Repo{{
				VCS:       fx.VCS,
				Workspace: &workspace.WorkLoader{},
				Rev:       "release-branch",
				Policy:    policy,
			}}
			plan, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}

			endMain, err := fx.VCS.ResolveRev(ctx, "main")
			if err != nil {
				t.Fatalf("ResolveRev(main) after release: %v", err)
			}
			if endMain.ID != startMain.ID {
				t.Fatalf("main moved from %s to %s", startMain.ID, endMain.ID)
			}
			endRel, err := fx.VCS.ResolveRev(ctx, "release-branch")
			if err != nil {
				t.Fatalf("ResolveRev(release-branch): %v", err)
			}
			if endRel.ID != res.Repos[0].Publish.FinalID {
				t.Fatalf("release-branch = %s, want %s", endRel.ID, res.Repos[0].Publish.FinalID)
			}
			assertHasTags(ctx, t, fx.VCS, []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"})
		})
	}
}

type layoutVerifyFunc func(t *testing.T, v vcs.VCS, res *release.Result)

// TestGitRepositoryLayouts covers Git-specific repository topologies and
// failure safeguards (bare clones, linked worktrees, submodules, symlinks,
// detached HEAD, and conflicting dirty go.mod files).
func TestGitRepositoryLayouts(t *testing.T) {
	vcstest.SkipIfShort(t)
	vcstest.RequireBinaries(t, "git")
	ctx := t.Context()
	policy := release.RepoPolicy{Tag: true, Exclude: []string{"_tools"}}
	spec, err := version.ParseSpec("v0.1.0")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		setup       func(t *testing.T, base vcstest.Fixture) (openDir string, verify layoutVerifyFunc)
		wantExecErr bool
	}{
		{
			name: "bare clone",
			setup: func(t *testing.T, base vcstest.Fixture) (string, layoutVerifyFunc) {
				t.Helper()
				bare := filepath.Join(t.TempDir(), "repo.git")
				vcstest.RunCmd(t, t.TempDir(), nil, "git", "clone", "--bare", base.Dir, bare)
				vcstest.RunCmd(t, bare, nil, "git", "config", "user.name", "Test User")
				vcstest.RunCmd(t, bare, nil, "git", "config", "user.email", "test@example.com")
				startHead := gitOutput(t, bare, "rev-parse", "refs/heads/main")
				return bare, func(t *testing.T, _ vcs.VCS, res *release.Result) {
					t.Helper()
					endHead := gitOutput(t, bare, "rev-parse", "refs/heads/main")
					wantHead := res.Repos[0].Publish.FinalID
					if endHead == startHead || endHead != wantHead {
						t.Fatalf("bare main = %s (start %s), want %s", endHead, startHead, wantHead)
					}
				}
			},
		},
		{
			name: "linked git worktree (.git file)",
			setup: func(t *testing.T, base vcstest.Fixture) (string, layoutVerifyFunc) {
				t.Helper()
				wt := filepath.Join(t.TempDir(), "linked-wt")
				vcstest.RunCmd(t, base.Dir, nil,
					"git", "worktree", "add", "-b", "release-wt", wt, "main",
				)
				return wt, func(t *testing.T, _ vcs.VCS, res *release.Result) {
					t.Helper()
					got := gitOutput(t, wt, "rev-parse", "HEAD")
					want := res.Repos[0].Publish.FinalID
					if got != want {
						t.Fatalf("worktree HEAD = %s, want %s", got, want)
					}
				}
			},
		},
		{
			name: "git submodule with its own go.mod is ignored",
			setup: func(t *testing.T, base vcstest.Fixture) (string, layoutVerifyFunc) {
				t.Helper()
				sub := vcstest.GitHarness().Setup(t, "single.txtar")
				vcstest.RunCmd(t, base.Dir, nil,
					"git", "-c", "protocol.file.allow=always",
					"submodule", "add", sub.Dir, "ext/submod",
				)
				vcstest.RunCmd(t, base.Dir, nil, "git", "commit", "-m", "add submodule")
				return base.Dir, nil
			},
		},
		{
			name: "tracked symlink (mode 120000) is skipped",
			setup: func(t *testing.T, base vcstest.Fixture) (string, layoutVerifyFunc) {
				t.Helper()
				vcstest.AddGitSymlink(t, base.Dir, nil, "a/link.go", "a.go")
				vcstest.RunCmd(t, base.Dir, nil, "git", "commit", "-m", "add symlink")
				return base.Dir, nil
			},
		},
		{
			name: "detached HEAD tags commits without moving main",
			setup: func(t *testing.T, base vcstest.Fixture) (string, layoutVerifyFunc) {
				t.Helper()
				startMain := gitOutput(t, base.Dir, "rev-parse", "refs/heads/main")
				vcstest.RunCmd(t, base.Dir, nil, "git", "checkout", "--detach", "HEAD")
				return base.Dir, func(t *testing.T, _ vcs.VCS, _ *release.Result) {
					t.Helper()
					got := gitOutput(t, base.Dir, "rev-parse", "refs/heads/main")
					if got != startMain {
						t.Fatalf("main moved from %s to %s on detached HEAD release", startMain, got)
					}
				}
			},
		},
		{
			name: "conflicting dirty go.mod fails safely with zero leaked tags",
			setup: func(t *testing.T, base vcstest.Fixture) (string, layoutVerifyFunc) {
				t.Helper()
				dirtyMod := filepath.Join(base.Dir, "b", "go.mod")
				vcstest.WriteFile(t, dirtyMod, "module example.com/b\n\n// conflicting local edit\n")
				return base.Dir, func(t *testing.T, v vcs.VCS, _ *release.Result) {
					t.Helper()
					tags, err := v.Tags(ctx)
					if err != nil {
						t.Fatal(err)
					}
					if len(tags) != 0 {
						t.Fatalf("leaked tags after failed publish: %v", tags)
					}
				}
			},
			wantExecErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := vcstest.GitHarness().Setup(t, "workspace.txtar")
			openDir, verify := tc.setup(t, base)
			v, err := gitvcs.Open(ctx, openDir, gitvcs.Config{})
			if err != nil {
				t.Fatalf("gitvcs.Open(%q): %v", openDir, err)
			}
			repos := []release.Repo{{
				VCS:       v,
				Workspace: &workspace.WorkLoader{},
				Policy:    policy,
			}}
			plan, err := release.BuildPlan(ctx, release.PlanOptions{Repos: repos, Spec: spec})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
			if tc.wantExecErr {
				if err == nil {
					t.Fatalf("Execute succeeded, want error")
				}
				if verify != nil {
					verify(t, v, nil)
				}
				return
			}
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			assertHasTags(ctx, t, v, []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"})
			if verify != nil {
				verify(t, v, res)
			}
		})
	}
}

func assertHasTags(ctx context.Context, t *testing.T, v vcs.VCS, want []string) {
	t.Helper()
	tags, err := v.Tags(ctx)
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}
	for _, w := range want {
		if !slices.Contains(tags, w) {
			t.Fatalf("missing tag %q in %v", w, tags)
		}
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return vcstest.RunCmdOutput(t, dir, nil, "git", args...)
}
