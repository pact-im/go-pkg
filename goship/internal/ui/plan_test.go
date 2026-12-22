package ui_test

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/apidiff"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/ui"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/version"
	"go.pact.im/x/goship/internal/workspace"
)

func samplePlanAndResult() (*release.Plan, *release.Result) {
	plan := &release.Plan{
		Repos: []release.RepoInfo{{
			VCS:       "git",
			Workspace: workspace.Info{Mode: workspace.ModeWork, File: "go.work.example"},
			Revision:  vcs.Revision{ID: "0123456789abcdef", Label: "main"},
			Tag:       true,
		}},
		Ops: []release.Op{
			{
				Type: release.OpTag,
				Tag: release.TagOp{
					Layer: 0,
					Module: release.ModulePlan{
						Path:            "go.pact.im/x/httpclient",
						Dir:             "httpclient",
						PreviousVersion: "v1.0.0",
						TargetVersion:   "v1.0.1",
						Tag:             "httpclient/v1.0.1",
						Changed:         true,
					},
					NeedChecksum: true,
				},
			},
			{
				Type: release.OpCommit,
				Commit: release.CommitOp{
					Layer:   1,
					Message: "chore: bump workspace dependencies",
					Updates: []release.DepUpdate{{
						Path: "go.pact.im/x/httprange",
						Dir:  "httprange",
						Deps: []string{"go.pact.im/x/httpclient"},
					}},
				},
			},
			{
				Type: release.OpTag,
				Tag: release.TagOp{
					Layer: 1,
					Module: release.ModulePlan{
						Path:            "go.pact.im/x/httprange",
						Dir:             "httprange",
						PreviousVersion: "v0.0.29",
						TargetVersion:   "v0.0.30",
						Tag:             "httprange/v0.0.30",
						Deps:            []string{"go.pact.im/x/httpclient"},
					},
				},
			},
		},
		Skipped: []release.SkippedInfo{{
			Path:   "go.pact.im/x/_tools",
			Dir:    "_tools",
			Reason: release.SkipReason{Type: release.SkipExcluded},
		}},
		Diagnostics: []release.Diagnostic{
			{
				Type: release.DiagnosticAPICompatibility,
				APICompatibility: release.APICompatibilityDiagnostic{
					Module:       "go.pact.im/x/httpclient",
					Dir:          "httpclient",
					Kind:         apidiff.IssueIncompatibleRequiresMajor,
					From:         "v1.0.0",
					To:           "v1.0.1",
					RequiredBump: version.BumpMajor,
				},
			},
			{
				Type: release.DiagnosticModTidy,
				ModTidy: release.ModTidyDiagnostic{
					Module:      "go.pact.im/x/httprange",
					Dir:         "httprange",
					ChangedDeps: []string{"go.pact.im/x/httpclient"},
				},
			},
		},
		TotalModules: 2,
		TotalLayers:  2,
		TotalCommits: 1,
		TotalTags:    2,
	}

	res := &release.Result{
		Repos: []release.RepoResult{{
			Publish: vcs.PublishResult{
				StartID:  "0123456789abcdef",
				FinalID:  "fedcba9876543210",
				Tags:     []string{"httpclient/v1.0.1", "httprange/v0.0.30"},
				PushHint: "git push origin main httpclient/v1.0.1 httprange/v0.0.30",
			},
			Commits: []release.CommitRecord{{
				Layer:   1,
				ID:      "fedcba9876543210",
				Message: "chore: bump workspace dependencies",
				Files:   []string{"httprange/go.mod", "httprange/go.sum"},
			}},
		}},
	}
	return plan, res
}

func TestRenderPlanAndResult(t *testing.T) {
	plan, res := samplePlanAndResult()

	t.Run("plan text shows warnings, grouped modTidy notes, and skipped reasons", func(t *testing.T) {
		var buf bytes.Buffer
		r := ui.New(&buf, ui.ColorNever, nil)
		if err := r.RenderPlan(plan, ui.FormatText); err != nil {
			t.Fatalf("RenderPlan(text): %v", err)
		}
		out := buf.String()
		for _, want := range []string{
			"Release Plan: 2 modules, 2 layers, 1 commits, 2 tags",
			"Warnings (1):",
			"incompatible API changes require a major version bump (v1.0.0 -> v1.0.1)",
			"Notes (1):",
			"go mod tidy",
			"go work sync",
			"httprange (bumped: go.pact.im/x/httpclient)",
			"Skipped (1):",
			"(matched by exclude)",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("RenderPlan text missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("result text shows post-release modTidy note", func(t *testing.T) {
		var buf bytes.Buffer
		r := ui.New(&buf, ui.ColorNever, nil)
		if err := r.RenderResult(plan, res, ui.FormatText); err != nil {
			t.Fatalf("RenderResult(text): %v", err)
		}
		out := buf.String()
		for _, want := range []string{
			"Release complete: 2 modules tagged across 2 layers (1 commits).",
			"Next: git push origin main httpclient/v1.0.1 httprange/v0.0.30",
			"Notes (1):",
			"go mod tidy",
			"httprange (bumped: go.pact.im/x/httpclient)",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("RenderResult text missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("plan json round-trips externally tagged ops, diagnostics, and skipped", func(t *testing.T) {
		var buf bytes.Buffer
		r := ui.New(&buf, ui.ColorNever, nil)
		if err := r.RenderPlan(plan, ui.FormatJSON); err != nil {
			t.Fatalf("RenderPlan(json): %v", err)
		}
		var decoded release.Plan
		if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
			t.Fatalf("Unmarshal(plan): %v\njson:\n%s", err, buf.String())
		}
		if len(decoded.Ops) != 3 || len(decoded.Diagnostics) != 2 || len(decoded.Skipped) != 1 {
			t.Fatalf("decoded plan = %+v", decoded)
		}
		if decoded.Skipped[0].Reason.Type != release.SkipExcluded {
			t.Fatalf("decoded skip reason = %+v", decoded.Skipped[0].Reason)
		}
	})
}
