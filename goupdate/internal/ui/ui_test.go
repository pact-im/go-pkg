package ui

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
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
		Command: CommandRun,
		Applied: true,
		Plan: &planner.Plan{
			Workspace: workspace.Info{Mode: workspace.ModeWork, File: "go.work.example"},
			GoVersion: "1.27.0",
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
					Reason: policy.HoldReason{
						Code:           policy.HoldCompileBreak,
						BrokenPackages: []string{"example.com/app"},
					},
				},
			},
			Warnings:  []planner.Warning{{Code: planner.WarningDeprecated, Module: "example.com/lib", Message: "use v2"}},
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
			Events:         []toolchain.TestEvent{{Action: toolchain.TestActionOutput, Output: &outLine}},
		},
	}
}

func TestParseColorModeAndFormat(t *testing.T) {
	colorTests := []struct {
		raw     string
		want    ColorMode
		wantErr bool
	}{
		{raw: "", want: ColorAuto},
		{raw: "auto", want: ColorAuto},
		{raw: "always", want: ColorAlways},
		{raw: "never", want: ColorNever},
		{raw: "rainbow", wantErr: true},
	}
	for _, tc := range colorTests {
		t.Run("color/"+tc.raw, func(t *testing.T) {
			got, err := ParseColorMode(tc.raw)
			if tc.wantErr {
				ic, ok := errors.AsType[*InvalidColorModeError](err)
				if !ok || ic.Value != tc.raw {
					t.Fatalf("ParseColorMode(%q) err = %v, want *InvalidColorModeError{Value:%q}", tc.raw, err, tc.raw)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseColorMode(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		})
	}

	formatTests := []struct {
		raw     string
		allowed []Format
		want    Format
		wantErr bool
	}{
		{raw: "", allowed: []Format{FormatText, FormatJSON}, want: FormatText},
		{raw: "", allowed: []Format{FormatJSON}, want: FormatJSON},
		{raw: "html", allowed: []Format{FormatText, FormatHTML}, want: FormatHTML},
		{raw: "html", allowed: []Format{FormatText, FormatJSON}, wantErr: true},
	}
	for _, tc := range formatTests {
		t.Run("format/"+tc.raw, func(t *testing.T) {
			got, err := ParseFormat(tc.raw, tc.allowed...)
			if tc.wantErr {
				inf, ok := errors.AsType[*InvalidFormatError](err)
				if !ok || inf.Value != tc.raw {
					t.Fatalf("ParseFormat(%q) err = %v, want *InvalidFormatError{Value:%q}", tc.raw, err, tc.raw)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseFormat(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		})
	}
}

func TestRenderGolden(t *testing.T) {
	rep := sampleReport()

	reportTests := []struct {
		name   string
		format Format
		golden string
	}{
		{name: "report text", format: FormatText, golden: "report.txt.golden"},
		{name: "report html", format: FormatHTML, golden: "report.html.golden"},
		{name: "report json", format: FormatJSON, golden: "report.json.golden"},
	}
	for _, tc := range reportTests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := New(&buf, ColorNever, nil).RenderReport(rep, tc.format); err != nil {
				t.Fatalf("RenderReport(%s) error = %v", tc.format, err)
			}
			assertGolden(t, tc.golden, buf.Bytes())
			if tc.format == FormatJSON {
				var decoded Report
				if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
					t.Fatalf("JSON round-trip failed: %v", err)
				}
				if decoded.Command != CommandRun || len(decoded.Plan.Held) != 1 || decoded.Plan.Held[0].Reason.Code != policy.HoldCompileBreak {
					t.Fatalf("unexpected decoded JSON report: %+v", decoded)
				}
			}
		})
	}

	t.Run("sync text", func(t *testing.T) {
		var buf bytes.Buffer
		err := New(&buf, ColorNever, nil).RenderSync(&SyncReport{
			Workspace:     workspace.Info{Mode: workspace.ModeWork, File: "go.work"},
			Check:         true,
			Clean:         false,
			Rounds:        2,
			TidiedModules: 4,
			Files:         []string{"a/go.mod"},
		}, FormatText)
		if err != nil {
			t.Fatalf("RenderSync error = %v", err)
		}
		assertGolden(t, "sync.txt.golden", buf.Bytes())
	})

	t.Run("oscillation text", func(t *testing.T) {
		var buf bytes.Buffer
		osc := &syncer.OscillationError{
			CycleRounds: 1,
			Round:       1,
			Modules: []syncer.ModuleOscillation{
				{
					RelDir: "zapjournal/tests",
					GoModDiff: []syncer.DiffLine{
						{Kind: syncer.DiffAdded, Text: "\tgithub.com/stretchr/testify v1.12.1 // indirect"},
					},
				},
			},
		}
		if err := New(&buf, ColorNever, nil).RenderOscillation(osc); err != nil {
			t.Fatalf("RenderOscillation error = %v", err)
		}
		assertGolden(t, "oscillation.txt.golden", buf.Bytes())
	})
}

func TestRenderReportEdgeCases(t *testing.T) {
	tests := []struct {
		name        string
		rep         *Report
		format      Format
		wantExact   string
		wantContain []string
		wantAbsent  []string
	}{
		{
			name:      "nil plan text",
			rep:       &Report{Command: CommandPlan},
			format:    FormatText,
			wantExact: "",
		},
		{
			name:      "nil plan html",
			rep:       &Report{Command: CommandPlan},
			format:    FormatHTML,
			wantExact: "",
		},
		{
			name:      "empty plan html",
			rep:       &Report{Command: CommandPlan, Plan: &planner.Plan{}},
			format:    FormatHTML,
			wantExact: "<p>No dependency updates.</p>",
		},
		{
			name: "held-only html omits leading hr and shows CurrentVersion on query error",
			rep: &Report{
				Command: CommandPlan,
				Plan: &planner.Plan{
					Held: []policy.HoldRecord{
						{
							Path:           "example.com/err",
							CurrentVersion: "v1.0.0",
							Reason:         policy.HoldReason{Code: policy.HoldQueryError, Detail: "404"},
						},
					},
				},
			},
			format:      FormatHTML,
			wantContain: []string{"(v1.0.0): query error: 404"},
			wantAbsent:  []string{"<hr>"},
		},
		{
			name: "plan without apidiff uses upgrade icon and renders GoVersion",
			rep: &Report{
				Command: CommandPlan,
				Plan: &planner.Plan{
					GoVersion: "1.27.0",
					Updated:   []planner.ModuleChange{{Path: "example.com/lib", OldVersion: "v1.0.0", NewVersion: "v1.1.0"}},
				},
			},
			format:      FormatHTML,
			wantContain: []string{"<code>1.27.0</code>", "\u2B06\uFE0F "},
			wantAbsent:  []string{"\U0001F7F0"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := New(&buf, ColorNever, nil).RenderReport(tc.rep, tc.format); err != nil {
				t.Fatalf("RenderReport error = %v", err)
			}
			got := buf.String()
			if tc.wantContain == nil && tc.wantAbsent == nil {
				if got != tc.wantExact {
					t.Fatalf("got %q, want %q", got, tc.wantExact)
				}
				return
			}
			for _, w := range tc.wantContain {
				if !strings.Contains(got, w) {
					t.Errorf("output missing %q:\n%s", w, got)
				}
			}
			for _, a := range tc.wantAbsent {
				if strings.Contains(got, a) {
					t.Errorf("output unexpectedly contains %q:\n%s", a, got)
				}
			}
		})
	}
}

func assertGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s (re-run with UPDATE_GOLDEN=1 to generate): %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("golden mismatch for %s (re-run with UPDATE_GOLDEN=1):\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}
