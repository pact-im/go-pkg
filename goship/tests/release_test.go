package tests

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

func TestReleaseIntegration(t *testing.T) {
	ctx := context.Background()
	filter := modgraph.FilterOptions{Exclude: []string{"_tools"}}
	ws, err := workspace.New(workspace.ModeWork, "")
	if err != nil {
		t.Fatal(err)
	}

	for _, h := range allHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			if _, err := exec.LookPath(h.binary); err != nil {
				t.Skipf("%s binary not found in PATH: %v", h.binary, err)
			}

			v, editB := h.setup(t)

			// 1. Inspect discovers 3 layers and skips _tools.
			ins, err := release.Inspect(ctx, release.InspectOptions{
				VCS:       v,
				Workspace: ws,
				Filter:    filter,
			})
			if err != nil {
				t.Fatalf("Inspect: %v", err)
			}
			if len(ins.Layers) != 3 || len(ins.Skipped) != 1 {
				t.Fatalf("Inspect layers=%d skipped=%d, want 3/1", len(ins.Layers), len(ins.Skipped))
			}

			// 2. Plan and execute v0.1.0 across all 3 layers (2 commits, 3 tags).
			spec, err := version.ParseSpec("v0.1.0", "")
			if err != nil {
				t.Fatal(err)
			}
			plan, err := release.BuildPlan(ctx, release.PlanOptions{
				VCS:       v,
				Workspace: ws,
				Spec:      spec,
				Filter:    filter,
			})
			if err != nil {
				t.Fatalf("BuildPlan: %v", err)
			}
			if plan.TotalModules != 3 || plan.TotalCommits != 2 || plan.TotalTags != 3 {
				t.Fatalf("plan = %d/%d/%d, want 3/2/3", plan.TotalModules, plan.TotalCommits, plan.TotalTags)
			}

			res, err := release.Execute(ctx, plan, release.ExecuteOptions{VCS: v})
			if err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if len(res.Commits) != 2 || res.Publish.PushHint == "" {
				t.Fatalf("Execute result commits=%d pushHint=%q", len(res.Commits), res.Publish.PushHint)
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

			cMod, err := v.ReadFile(ctx, res.Publish.FinalID, "c/go.mod")
			if err != nil {
				t.Fatalf("ReadFile c/go.mod: %v", err)
			}
			for _, want := range []string{"example.com/a v0.1.0", "example.com/b v0.1.0"} {
				if !strings.Contains(string(cMod), want) {
					t.Fatalf("c/go.mod missing %q:\n%s", want, cMod)
				}
			}
			cSum, err := v.ReadFile(ctx, res.Publish.FinalID, "c/go.sum")
			if err != nil {
				t.Fatalf("ReadFile c/go.sum: %v", err)
			}
			for _, want := range []string{"example.com/a v0.1.0 h1:", "example.com/b v0.1.0 h1:"} {
				if !strings.Contains(string(cSum), want) {
					t.Fatalf("c/go.sum missing %q:\n%s", want, cSum)
				}
			}

			// 3. Edit only b, then run a changed-only patch release.
			editB(t)
			patchSpec, err := version.ParseSpec("patch", "")
			if err != nil {
				t.Fatal(err)
			}
			changedPlan, err := release.BuildPlan(ctx, release.PlanOptions{
				VCS:            v,
				Workspace:      ws,
				Spec:           patchSpec,
				Filter:         filter,
				ChangedOnly:    true,
				WithDependents: true,
			})
			if err != nil {
				t.Fatalf("BuildPlan changed: %v", err)
			}
			if changedPlan.TotalModules != 2 || len(changedPlan.Layers) != 2 {
				t.Fatalf("changed plan = %d modules / %d layers, want 2/2", changedPlan.TotalModules, len(changedPlan.Layers))
			}
			if _, err := release.Execute(ctx, changedPlan, release.ExecuteOptions{VCS: v}); err != nil {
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
