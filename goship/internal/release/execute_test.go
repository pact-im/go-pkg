package release_test

import (
	"context"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/vcs/memvcs"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

func TestLayeredReleaseInMemory(t *testing.T) {
	ctx := context.Background()
	repo := memvcs.New(map[string][]byte{
		"go.work":  []byte("go 1.27.0\n\nuse (\n\t./a\n\t./b\n\t./c\n)\n"),
		"a/go.mod": []byte("module example.com/a\n\ngo 1.27.0\n"),
		"a/a.go":   []byte("package a\n\nconst V = 1\n"),
		"b/go.mod": []byte("module example.com/b\n\ngo 1.27.0\n\nrequire example.com/a v0.0.1\n"),
		"b/b.go":   []byte("package b\n"),
		"c/go.mod": []byte("module example.com/c\n\ngo 1.27.0\n\nrequire (\n\texample.com/a v0.0.1\n\texample.com/b v0.0.1\n)\n"),
		"c/c.go":   []byte("package c\n"),
	})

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
	if len(plan.Layers) != 3 || plan.TotalCommits != 2 || plan.TotalTags != 3 {
		t.Fatalf("plan layers=%d commits=%d tags=%d, want 3/2/3", len(plan.Layers), plan.TotalCommits, plan.TotalTags)
	}

	res, err := release.Execute(ctx, plan, release.ExecuteOptions{VCS: repo})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Commits) != 2 || len(res.Publish.Tags) != 3 || res.Publish.PushHint == "" {
		t.Fatalf("result = %+v", res)
	}

	cMod, err := repo.ReadFile(ctx, res.Publish.FinalID, "c/go.mod")
	if err != nil {
		t.Fatalf("ReadFile c/go.mod: %v", err)
	}
	for _, want := range []string{"example.com/a v0.1.0", "example.com/b v0.1.0"} {
		if !strings.Contains(string(cMod), want) {
			t.Fatalf("c/go.mod missing %q:\n%s", want, cMod)
		}
	}

	cSum, err := repo.ReadFile(ctx, res.Publish.FinalID, "c/go.sum")
	if err != nil {
		t.Fatalf("ReadFile c/go.sum: %v", err)
	}
	for _, want := range []string{"example.com/a v0.1.0 h1:", "example.com/b v0.1.0 h1:"} {
		if !strings.Contains(string(cSum), want) {
			t.Fatalf("c/go.sum missing %q:\n%s", want, cSum)
		}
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

func TestExcludedConsumerPostUpdates(t *testing.T) {
	ctx := context.Background()
	repo := memvcs.New(map[string][]byte{
		"go.work": []byte("go 1.27.0\n\nuse (\n\t./a\n\t./b\n\t./b/tests\n\t./ex\n)\n"),
		"a/go.mod": []byte("module example.com/a\n\ngo 1.27.0\n"),
		"a/a.go":   []byte("package a\n"),
		"b/go.mod": []byte("module example.com/b\n\ngo 1.27.0\n\nrequire example.com/a v0.0.1\n"),
		"b/b.go":   []byte("package b\n"),
		"b/tests/go.mod": []byte(
			"module example.com/b/tests\n\ngo 1.27.0\n\n" +
				"replace example.com/b => ../\n\n" +
				"require (\n\texample.com/b v0.0.0-00010101000000-000000000000\n\texample.com/a v0.0.1 // indirect\n)\n",
		),
		"b/tests/b_test.go": []byte("package b_test\n"),
		"ex/go.mod":         []byte("module example.com/ex\n\ngo 1.27.0\n\nrequire example.com/b v0.0.1\n"),
		"ex/main.go":        []byte("package main\n"),
	})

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
		Filter: modgraph.FilterOptions{
			Exclude: []string{"**/tests", "ex"},
		},
	})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if plan.TotalTags != 2 || len(plan.PostUpdates) != 2 || plan.TotalCommits != 2 {
		t.Fatalf("plan tags=%d postUpdates=%d commits=%d, want 2/2/2", plan.TotalTags, len(plan.PostUpdates), plan.TotalCommits)
	}

	res, err := release.Execute(ctx, plan, release.ExecuteOptions{VCS: repo})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(res.Publish.Tags) != 2 || len(res.Commits) != 2 {
		t.Fatalf("tags=%v commits=%d, want 2 tags and 2 commits", res.Publish.Tags, len(res.Commits))
	}

	testsMod, err := repo.ReadFile(ctx, res.Publish.FinalID, "b/tests/go.mod")
	if err != nil {
		t.Fatalf("ReadFile b/tests/go.mod: %v", err)
	}
	if !strings.Contains(string(testsMod), "example.com/a v0.1.0") {
		t.Fatalf("b/tests/go.mod missing bumped a:\n%s", testsMod)
	}
	if !strings.Contains(string(testsMod), "example.com/b v0.0.0-00010101000000-000000000000") {
		t.Fatalf("b/tests/go.mod should preserve locally replaced b:\n%s", testsMod)
	}

	testsSum, err := repo.ReadFile(ctx, res.Publish.FinalID, "b/tests/go.sum")
	if err != nil {
		t.Fatalf("ReadFile b/tests/go.sum: %v", err)
	}
	if !strings.Contains(string(testsSum), "example.com/a v0.1.0 h1:") {
		t.Fatalf("b/tests/go.sum missing a checksum:\n%s", testsSum)
	}
	if strings.Contains(string(testsSum), "example.com/b v0.1.0") {
		t.Fatalf("b/tests/go.sum should not contain locally replaced b:\n%s", testsSum)
	}

	exMod, err := repo.ReadFile(ctx, res.Publish.FinalID, "ex/go.mod")
	if err != nil {
		t.Fatalf("ReadFile ex/go.mod: %v", err)
	}
	if !strings.Contains(string(exMod), "example.com/b v0.1.0") {
		t.Fatalf("ex/go.mod missing final-layer dep b:\n%s", exMod)
	}

	exSum, err := repo.ReadFile(ctx, res.Publish.FinalID, "ex/go.sum")
	if err != nil {
		t.Fatalf("ReadFile ex/go.sum: %v", err)
	}
	if !strings.Contains(string(exSum), "example.com/b v0.1.0 h1:") {
		t.Fatalf("ex/go.sum missing final-layer dep b checksum:\n%s", exSum)
	}
}
