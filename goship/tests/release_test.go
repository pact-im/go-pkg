package tests

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

func TestReleaseIntegration(t *testing.T) {
	ctx := context.Background()
	policy := release.RepoPolicy{Tag: true, Exclude: []string{"_tools"}}
	ws := &workspace.WorkLoader{}

	for _, h := range allHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			if _, err := exec.LookPath(h.binary); err != nil {
				t.Skipf("%s binary not found in PATH: %v", h.binary, err)
			}

			v, commitFile := h.setup(t, "workspace.txtar")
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
			plan, err := release.BuildPlan(ctx, release.PlanOptions{
				Repos: repos,
				Spec:  spec,
			})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			if plan.TotalModules != 3 || plan.TotalCommits != 2 || plan.TotalTags != 3 {
				t.Fatalf("plan = %d modules / %d commits / %d tags, want 3/2/3", plan.TotalModules, plan.TotalCommits, plan.TotalTags)
			}

			res, err := release.Execute(ctx, plan, release.ExecuteOptions{Repos: repos})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(res.Repos) != 1 || len(res.Repos[0].Commits) != 2 {
				t.Fatalf("Execute repos = %+v, want 1 repo with 2 commits", res.Repos)
			}

			tags, err := v.Tags(ctx)
			if err != nil {
				t.Fatalf("Tags: %v", err)
			}
			for _, want := range []string{"a/v0.1.0", "b/v0.1.0", "c/v0.1.0"} {
				if !slices.Contains(tags, want) {
					t.Fatalf("missing tag %q in %v", want, tags)
				}
			}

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
			commitFile(t, "b/b.go", "package b\n\nconst V = 2\n")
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
				t.Fatalf("changed plan = %d modules / %d layers, want 2/2", changedPlan.TotalModules, changedPlan.TotalLayers)
			}
			if _, err := release.Execute(ctx, changedPlan, release.ExecuteOptions{Repos: repos}); err != nil {
				t.Fatalf("Execute changed: %v", err)
			}

			tags, err = v.Tags(ctx)
			if err != nil {
				t.Fatalf("Tags after patch: %v", err)
			}
			for _, want := range []string{"b/v0.1.1", "c/v0.1.1"} {
				if !slices.Contains(tags, want) {
					t.Fatalf("missing patch tag %q in %v", want, tags)
				}
			}
		})
	}
}

func TestSingleModuleIntegration(t *testing.T) {
	ctx := context.Background()
	ws := &workspace.AutoLoader{}

	for _, h := range allHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			if _, err := exec.LookPath(h.binary); err != nil {
				t.Skipf("%s binary not found in PATH: %v", h.binary, err)
			}

			v, commitFile := h.setup(t, "single.txtar")
			repos := []release.Repo{{VCS: v, Workspace: ws, Policy: release.RepoPolicy{Tag: true}}}

			// 1. Initial release with no go.work creates 0 commits and 1 tag.
			spec, err := version.ParseSpec("v0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			plan, err := release.BuildPlan(ctx, release.PlanOptions{
				Repos: repos,
				Spec:  spec,
			})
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
			if len(res.Repos) != 1 || len(res.Repos[0].Commits) != 0 || !slices.Equal(res.Repos[0].Publish.Tags, []string{"v0.1.0"}) {
				t.Fatalf("initial result = %+v", res.Repos)
			}

			// 2. Edit single.go and run a changed-only patch release -> v0.1.1.
			commitFile(t, "single.go", "package single\n\nfunc Hello() string { return \"updated\" }\n")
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
			if len(res2.Repos) != 1 || len(res2.Repos[0].Commits) != 0 || !slices.Equal(res2.Repos[0].Publish.Tags, []string{"v0.1.1"}) {
				t.Fatalf("patch result = %+v", res2.Repos)
			}
		})
	}
}

func TestMixedVCSMultiRepoIntegration(t *testing.T) {
	ctx := context.Background()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not found in PATH")
	}
	if _, err := exec.LookPath("fossil"); err != nil {
		t.Skip("fossil not found in PATH")
	}

	// Upstream library repo in Git, downstream consumer-only app repo in Fossil.
	libVCS, _ := gitHarness().setup(t, "single.txtar")
	appVCS, _ := fossilHarness().setup(t, "consumer_app.txtar")

	repos := []release.Repo{
		{Name: "lib", VCS: libVCS, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: true}},
		{Name: "app", VCS: appVCS, Workspace: &workspace.AutoLoader{}, Policy: release.RepoPolicy{Tag: false}},
	}

	spec, err := version.ParseSpec("v0.2.0")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := release.BuildPlan(ctx, release.PlanOptions{
		Repos: repos,
		Spec:  spec,
	})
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

	libTags, err := libVCS.Tags(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(libTags, "v0.2.0") {
		t.Fatalf("lib tags = %v, want v0.2.0", libTags)
	}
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
