package ui

import (
	"bytes"
	"encoding/json/v2"
	"strings"
	"testing"

	"go.pact.im/x/goupdate/internal/apidiff"
	"go.pact.im/x/goupdate/internal/planner"
	"go.pact.im/x/goupdate/internal/policy"
	"go.pact.im/x/goupdate/internal/syncer"
	"go.pact.im/x/goupdate/internal/testrun"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

func sampleReport() *Report {
	outLine := "ok  \texample.com/app\t0.010s\n"
	return &Report{
		Command: "run",
		Applied: true,
		Plan: &planner.Plan{
			Workspace: workspace.Info{Mode: workspace.ModeWork, File: "go.work.example"},
			Updated: []planner.ModuleChange{
				{
					Path:       "example.com/lib",
					OldVersion: "v1.0.0",
					NewVersion: "v1.1.0",
					Deprecated: "use v2",
				},
			},
			Added:   []planner.ModuleRef{{Path: "example.com/newdep", Version: "v0.1.0"}},
			Removed: []planner.ModuleRef{{Path: "example.com/olddep", Version: "v0.9.0"}},
			Held: []policy.HoldRecord{
				{
					Path:           "example.com/breaking",
					CurrentVersion: "v1.0.0",
					TargetVersion:  "v1.2.0",
					Reason:         "breaks workspace compilation (example.com/app)",
				},
			},
			Warnings:  []planner.Warning{{Module: "example.com/lib", Message: "deprecated: use v2"}},
			FilePaths: []string{"app/go.mod", "app/go.sum"},
			APIDiff: &apidiff.Result{
				Modules: []apidiff.ModuleDiff{
					{
						Path:            "example.com/lib",
						OldVersion:      "v1.0.0",
						NewVersion:      "v1.1.0",
						AddedPackages:   []string{"example.com/lib/addedpkg"},
						RemovedPackages: []string{"example.com/lib/removedpkg"},
						ChangedPackages: []apidiff.PackageDiff{
							{
								Path:         "example.com/lib",
								Incompatible: []string{"Old: removed"},
								Compatible:   []string{"New: added"},
							},
						},
						OldBroken: []apidiff.BrokenPackage{{Path: "example.com/lib/olderr", Errors: []string{"old boom"}}},
						NewBroken: []apidiff.BrokenPackage{{Path: "example.com/lib/newerr", Errors: []string{"new boom"}}},
					},
				},
			},
		},
		Tests: &testrun.Report{
			Mode:           testrun.ModeWork,
			PassedPackages: 1,
			Events:         []toolchain.TestEvent{{Action: "output", Output: &outLine}},
		},
	}
}

func TestRenderReportFormats(t *testing.T) {
	rep := sampleReport()

	// Text format checks: verify both OldBroken and NewBroken render distinctly
	// (regression check against old textgen copy-paste bug).
	var textBuf bytes.Buffer
	if err := New(&textBuf, ColorNever, nil).RenderReport(rep, FormatText); err != nil {
		t.Fatalf("RenderReport(text) error = %v", err)
	}
	textOut := textBuf.String()
	for _, want := range []string{
		"example.com/lib",
		"old boom",
		"new boom",
		"example.com/breaking",
		"breaks workspace compilation",
		"example.com/lib/addedpkg",
		"example.com/lib/removedpkg",
		"Tests passed",
	} {
		if !strings.Contains(textOut, want) {
			t.Errorf("text output missing %q:\n%s", want, textOut)
		}
	}

	// HTML format checks: verify AddedPackages & RemovedPackages render separately
	// (regression check against old htmlgen copy-paste bug) and quoted hrefs.
	var htmlBuf bytes.Buffer
	if err := New(&htmlBuf, ColorNever, nil).RenderReport(rep, FormatHTML); err != nil {
		t.Fatalf("RenderReport(html) error = %v", err)
	}
	htmlOut := htmlBuf.String()
	for _, want := range []string{
		`<a href="https://pkg.go.dev/example.com/lib">example.com/lib</a>`,
		`<h4>Added packages</h4><ul><li><code>example.com/lib/addedpkg</code></li></ul>`,
		`<h4>Removed packages</h4><ul><li><code>example.com/lib/removedpkg</code></li></ul>`,
		`<h4>Old package errors</h4>`,
		`<h4>New package errors</h4>`,
		`Held / skipped dependencies (1)`,
		`Tests: passed`,
		`&#10;`,
	} {
		if !strings.Contains(htmlOut, want) {
			t.Errorf("HTML output missing %q:\n%s", want, htmlOut)
		}
	}

	// JSON format round-trips cleanly.
	var jsonBuf bytes.Buffer
	if err := New(&jsonBuf, ColorNever, nil).RenderReport(rep, FormatJSON); err != nil {
		t.Fatalf("RenderReport(json) error = %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("JSON unmarshal failed: %v\n%s", err, jsonBuf.String())
	}
	if decoded.Command != "run" || len(decoded.Plan.Held) != 1 || len(decoded.Plan.Updated) != 1 {
		t.Fatalf("unexpected decoded JSON report: %+v", decoded)
	}
}

func TestRenderSyncAndOscillation(t *testing.T) {
	var syncBuf bytes.Buffer
	if err := New(&syncBuf, ColorNever, nil).RenderSync(&SyncReport{
		Workspace:     workspace.Info{Mode: workspace.ModeWork, File: "go.work"},
		Check:         true,
		Clean:         false,
		Rounds:        2,
		TidiedModules: 4,
		Files:         []string{"a/go.mod"},
	}, FormatText); err != nil {
		t.Fatalf("RenderSync error = %v", err)
	}
	if !strings.Contains(syncBuf.String(), "out of sync") || !strings.Contains(syncBuf.String(), "a/go.mod") {
		t.Fatalf("unexpected sync output:\n%s", syncBuf.String())
	}

	var oscBuf bytes.Buffer
	osc := &syncer.OscillationError{
		CycleRounds: 1,
		Round:       1,
		Modules: []syncer.ModuleOscillation{
			{
				RelDir: "zapjournal/tests",
				GoModDiff: []syncer.DiffLine{
					{Kind: "+", Text: "\tgithub.com/stretchr/testify v1.12.1 // indirect"},
				},
			},
		},
	}
	if err := New(&oscBuf, ColorNever, nil).RenderOscillation(osc); err != nil {
		t.Fatalf("RenderOscillation error = %v", err)
	}
	if !strings.Contains(oscBuf.String(), "zapjournal/tests") ||
		!strings.Contains(oscBuf.String(), "+ ") ||
		!strings.Contains(oscBuf.String(), "github.com/stretchr/testify") {
		t.Fatalf("unexpected oscillation output:\n%s", oscBuf.String())
	}
}
