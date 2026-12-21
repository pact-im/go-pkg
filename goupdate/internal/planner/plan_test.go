package planner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/mod/modfile"

	"go.pact.im/x/goupdate/internal/apidiff"
	"go.pact.im/x/goupdate/internal/policy"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

func TestCollectCandidatePaths(t *testing.T) {
	ws := &workspace.Workspace{
		Modules: []*workspace.Module{
			{
				Path:   "example.com/ws/a",
				RelDir: "a",
				Requires: []workspace.Require{
					{Path: "example.com/ws/b", Version: "v0.0.0"},
					{Path: "example.com/direct", Version: "v1.0.0"},
					{Path: "example.com/localrep", Version: "v0.0.0", Replaced: true, LocalReplaced: true},
					{Path: "example.com/remoterep", Version: "v1.0.0", Replaced: true},
				},
			},
			{
				Path:   "example.com/ws/b",
				RelDir: "b",
			},
		},
		ByPath: map[string]*workspace.Module{
			"example.com/ws/a": {Path: "example.com/ws/a"},
			"example.com/ws/b": {Path: "example.com/ws/b"},
		},
	}
	modList := []toolchain.ModuleInfo{
		{Path: "example.com/ws/a", Main: true},
		{Path: "example.com/ws/b", Main: true},
		{Path: "example.com/direct", Version: "v1.0.0"},
		{Path: "example.com/transitive", Version: "v0.5.0"},
		{Path: "example.com/remoterep", Version: "v1.0.0", Replace: &toolchain.ModuleReplace{Path: "example.com/fork", Version: "v1.0.0"}},
	}

	tests := []struct {
		name     string
		allScope bool
		want     []string
	}{
		{name: "go.mod requires only", allScope: false, want: []string{"example.com/direct"}},
		{name: "all build list", allScope: true, want: []string{"example.com/direct", "example.com/transitive"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := collectCandidatePaths(ws, modList, tc.allScope); !slices.Equal(got, tc.want) {
				t.Fatalf("collectCandidatePaths(all=%v) = %v, want %v", tc.allScope, got, tc.want)
			}
		})
	}
}

func TestComputeGoCeilingsAndFilterUpgrades(t *testing.T) {
	ws := &workspace.Workspace{
		Modules: []*workspace.Module{
			{
				Path:      "example.com/m1",
				GoVersion: "1.27.0",
				Requires: []workspace.Require{
					{Path: "example.com/only127", Version: "v1.0.0"},
					{Path: "example.com/shared", Version: "v1.0.0"},
				},
			},
			{
				Path:      "example.com/m2",
				GoVersion: "1.25.0",
				Requires: []workspace.Require{
					{Path: "example.com/shared", Version: "v1.0.0"},
				},
			},
		},
	}

	ceilings := computeGoCeilings(ws, "")
	if got := effectiveCeiling(ceilings, "example.com/only127"); got != "1.27.0" {
		t.Fatalf("ceiling(only127) = %q, want 1.27.0", got)
	}
	if got := effectiveCeiling(ceilings, "example.com/shared"); got != "1.25.0" {
		t.Fatalf("ceiling(shared) = %q, want 1.25.0", got)
	}
	if got := effectiveCeiling(ceilings, "example.com/transitive"); got != "1.25.0" {
		t.Fatalf("ceiling(transitive) = %q, want global min 1.25.0", got)
	}

	overrideCeilings := computeGoCeilings(ws, "1.28.0")
	if got := effectiveCeiling(overrideCeilings, "example.com/shared"); got != "1.28.0" {
		t.Fatalf("override ceiling = %q, want 1.28.0", got)
	}

	upgrades := map[string]string{
		"example.com/only127": "v1.1.0",
		"example.com/shared":  "v1.1.0",
	}
	cache := map[string]toolchain.ModuleInfo{
		"example.com/only127": {Path: "example.com/only127", Version: "v1.1.0", GoVersion: "1.27.0"},
		"example.com/shared":  {Path: "example.com/shared", Version: "v1.1.0", GoVersion: "1.25.0"},
	}

	// Module m2 (go 1.25.0) must not receive only127 (requires go 1.27.0) unless AllowGoUpgrade.
	m2 := ws.Modules[1]
	filtered := filterUpgradesForModule(m2, ws, upgrades, cache, false)
	if _, ok := filtered["example.com/only127"]; ok {
		t.Fatalf("filterUpgradesForModule leaked go 1.27 dep into go 1.25 module: %+v", filtered)
	}
	if filtered["example.com/shared"] != "v1.1.0" {
		t.Fatalf("filterUpgradesForModule dropped compatible dep: %+v", filtered)
	}
	unfiltered := filterUpgradesForModule(m2, ws, upgrades, cache, true)
	if len(unfiltered) != 2 {
		t.Fatalf("AllowGoUpgrade=true expected 2 upgrades, got %+v", unfiltered)
	}
}

func TestAllowedUpgradesDiffMapsAndMergeModuleLists(t *testing.T) {
	current := map[string]string{"example.com/a": "v1.0.0", "example.com/b": "v1.2.0"}
	candidates := map[string]string{
		"example.com/a":      "v1.1.0",
		"example.com/b":      "v1.2.0", // already current
		"example.com/absent": "v1.0.0", // not in current -> must be skipped
		"example.com/held":   "v2.0.0",
	}
	held := map[string]policy.HoldRecord{
		"example.com/held": {Path: "example.com/held", Reason: policy.HoldReason{Code: policy.HoldExcluded}},
	}
	allowed := allowedUpgrades(current, candidates, held)
	if len(allowed) != 1 || allowed["example.com/a"] != "v1.1.0" {
		t.Fatalf("allowedUpgrades = %+v, want only example.com/a@v1.1.0", allowed)
	}

	updated, added, removed, updatedMap := diffModuleMaps(
		map[string]string{"example.com/a": "v1.0.0", "example.com/old": "v0.1.0"},
		map[string]string{"example.com/a": "v1.1.0", "example.com/new": "v0.2.0"},
		map[string]string{"example.com/a": "use v2"},
	)
	if len(updated) != 1 || updated[0].Deprecated != "use v2" ||
		updatedMap["example.com/a"] != (apidiff.VersionPair{Old: "v1.0.0", New: "v1.1.0"}) ||
		len(added) != 1 || added[0].Path != "example.com/new" ||
		len(removed) != 1 || removed[0].Path != "example.com/old" {
		t.Fatalf("diffModuleMaps unexpected: updated=%+v added=%+v removed=%+v map=%+v", updated, added, removed, updatedMap)
	}
	warnings := collectDeprecatedWarnings(updated)
	if len(warnings) != 1 || warnings[0].Code != WarningDeprecated || warnings[0].Module != "example.com/a" {
		t.Fatalf("collectDeprecatedWarnings = %+v", warnings)
	}

	merged := mergeModuleLists([][]toolchain.ModuleInfo{
		{{Path: "example.com/m1", Main: true}, {Path: "example.com/dep", Version: "v1.0.0"}},
		{{Path: "example.com/m2", Main: true}, {Path: "example.com/dep", Version: "v1.2.0"}},
	})
	if len(merged) != 3 || merged[0].Path != "example.com/dep" || merged[0].Version != "v1.2.0" {
		t.Fatalf("mergeModuleLists = %+v", merged)
	}
}

func TestBreakingReason(t *testing.T) {
	diffRes := &apidiff.Result{
		Modules: []apidiff.ModuleDiff{
			{
				Path:            "example.com/api",
				RemovedPackages: []string{"example.com/api/old"},
			},
		},
		CompileErrors: []apidiff.CompileError{
			{Package: "example.com/app", SuspectDeps: []string{"example.com/comp"}},
		},
	}

	tests := []struct {
		name       string
		modPath    string
		includeAPI bool
		wantCode   policy.HoldCode
	}{
		{name: "compile break", modPath: "example.com/comp", includeAPI: false, wantCode: policy.HoldCompileBreak},
		{name: "api break when included", modPath: "example.com/api", includeAPI: true, wantCode: policy.HoldAPIBreak},
		{name: "generic fallback", modPath: "example.com/api", includeAPI: false, wantCode: policy.HoldBreaking},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := breakingReason(tc.modPath, diffRes, tc.includeAPI)
			if got.Code != tc.wantCode {
				t.Fatalf("breakingReason(%q, %v) = %+v, want code %q", tc.modPath, tc.includeAPI, got, tc.wantCode)
			}
		})
	}
}

type fakePlanRunner struct {
	upgrades map[string]toolchain.ModuleInfo
	onTidy   func(moduleDir string) error
}

func (f *fakePlanRunner) QueryUpgrades(_ context.Context, _, _ string, paths []string) ([]toolchain.ModuleInfo, error) {
	out := make([]toolchain.ModuleInfo, 0, len(paths))
	for _, p := range paths {
		if info, ok := f.upgrades[p]; ok {
			out = append(out, info)
		}
	}
	return out, nil
}

func (f *fakePlanRunner) ListModules(_ context.Context, dir, _ string) ([]toolchain.ModuleInfo, error) {
	data, err := os.ReadFile(filepath.Join(dir, workspace.GoModFile))
	if err != nil {
		return nil, err
	}
	mf, err := modfile.Parse(workspace.GoModFile, data, nil)
	if err != nil {
		return nil, err
	}
	out := []toolchain.ModuleInfo{{Path: mf.Module.Mod.Path, Main: true}}
	for _, req := range mf.Require {
		out = append(out, toolchain.ModuleInfo{Path: req.Mod.Path, Version: req.Mod.Version, Indirect: req.Indirect})
	}
	return out, nil
}

func (f *fakePlanRunner) ListReachablePackages(context.Context, string, string, []string) ([]toolchain.PackageRef, error) {
	return nil, nil
}

func (f *fakePlanRunner) ModTidy(_ context.Context, moduleDir string) error {
	if f.onTidy != nil {
		return f.onTidy(moduleDir)
	}
	return nil
}

func (f *fakePlanRunner) WorkSync(context.Context, string, string) error { return nil }

func (f *fakePlanRunner) RunTests(context.Context, string, string, toolchain.TestOptions) (*toolchain.TestOutput, error) {
	return &toolchain.TestOutput{}, nil
}

func TestBuildInMemoryScenarios(t *testing.T) {
	setupSingleMod := func(t *testing.T, goMod string) *workspace.Workspace {
		t.Helper()
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "go.mod"), goMod)
		ws, err := workspace.Load(dir, workspace.Spec{Mode: workspace.ModeAuto}, []string{"GOWORK=off"})
		if err != nil {
			t.Fatal(err)
		}
		return ws
	}

	t.Run("invalid GoVersion rejected", func(t *testing.T) {
		ws := setupSingleMod(t, "module example.com/app\n\ngo 1.27.0\n")
		_, err := Build(t.Context(), ws, &fakePlanRunner{}, Options{GoVersion: "not-a-go-ver"})
		igv, ok := errors.AsType[*InvalidGoVersionError](err)
		if !ok || igv.Version != "not-a-go-ver" {
			t.Fatalf("Build(invalid GoVersion) err = %v, want *InvalidGoVersionError", err)
		}
	})

	t.Run("lazy apidiff isolates breaking culprit when RunAPIDiff is false", func(t *testing.T) {
		ws := setupSingleMod(t, "module example.com/app\n\ngo 1.27.0\n\nrequire (\n\texample.com/good v1.0.0\n\texample.com/bad v1.0.0\n)\n")
		runner := &fakePlanRunner{
			upgrades: map[string]toolchain.ModuleInfo{
				"example.com/good": {Path: "example.com/good", Version: "v1.1.0"},
				"example.com/bad":  {Path: "example.com/bad", Version: "v1.1.0"},
			},
		}
		lazyCalled := false
		plan, err := Build(t.Context(), ws, runner, Options{
			Policy: policy.Config{
				Breaking: policy.BreakingSkip,
				BreakOn:  policy.BreakCompile,
			},
			RunAPIDiff: false,
			Compare: func(_ context.Context, opts apidiff.CompareOptions) (*apidiff.Result, error) {
				if opts.RunAPIDiff && !opts.CheckCompile {
					lazyCalled = true
					return &apidiff.Result{
						Modules: []apidiff.ModuleDiff{
							{Path: "example.com/bad", RemovedPackages: []string{"example.com/bad/old"}},
							{Path: "example.com/good"},
						},
					}, nil
				}
				if _, badUpgraded := opts.UpdatedModules["example.com/bad"]; badUpgraded {
					// Diagnostic text intentionally omits module names so Tier 2 apidiff must isolate "bad".
					return &apidiff.Result{
						CompileErrors: []apidiff.CompileError{
							{
								Package:     "example.com/app",
								Errors:      []string{"type mismatch"},
								SuspectDeps: []string{"example.com/bad", "example.com/good"},
							},
						},
					}, nil
				}
				return &apidiff.Result{}, nil
			},
		})
		if err != nil {
			t.Fatalf("Build error = %v", err)
		}
		if !lazyCalled {
			t.Fatal("expected lazy apidiff Compare to be invoked on compile error")
		}
		if len(plan.Updated) != 1 || plan.Updated[0].Path != "example.com/good" {
			t.Fatalf("Updated = %+v, want only example.com/good", plan.Updated)
		}
		if len(plan.Held) != 1 || plan.Held[0].Path != "example.com/bad" || plan.Held[0].Reason.Code != policy.HoldCompileBreak {
			t.Fatalf("Held = %+v, want example.com/bad with HoldCompileBreak", plan.Held)
		}
	})

	t.Run("inner upgrade round records policy holds for newly discovered dependencies", func(t *testing.T) {
		ws := setupSingleMod(t, "module example.com/app\n\ngo 1.27.0\n\nrequire example.com/a v1.0.0\n")
		tidied := false
		runner := &fakePlanRunner{
			upgrades: map[string]toolchain.ModuleInfo{
				"example.com/a":      {Path: "example.com/a", Version: "v1.1.0"},
				"example.com/newbad": {Path: "example.com/newbad", Version: "v1.2.0", GoVersion: "1.99.0"},
			},
			onTidy: func(moduleDir string) error {
				if tidied {
					return nil
				}
				tidied = true
				// Simulate tidy adding a newly discovered transitive require at v1.0.0.
				_, err := workspace.AddRequires(filepath.Join(moduleDir, workspace.GoModFile), map[string]string{
					"example.com/newbad": "v1.0.0",
				})
				return err
			},
		}
		plan, err := Build(t.Context(), ws, runner, Options{})
		if err != nil {
			t.Fatalf("Build error = %v", err)
		}
		if len(plan.Held) != 1 || plan.Held[0].Path != "example.com/newbad" || plan.Held[0].Reason.Code != policy.HoldGoVersion {
			t.Fatalf("expected newly discovered dep held by HoldGoVersion, got %+v", plan.Held)
		}
		for _, a := range plan.Added {
			if a.Path == "example.com/newbad" && a.Version != "v1.0.0" {
				t.Fatalf("held newly discovered dep was unexpectedly upgraded to %s", a.Version)
			}
		}
	})

	t.Run("BreakingSkip backtrack exhaustion returns BreakingError", func(t *testing.T) {
		ws := setupSingleMod(t, "module example.com/app\n\ngo 1.27.0\n\nrequire (\n\texample.com/b1 v1.0.0\n\texample.com/b2 v1.0.0\n)\n")
		runner := &fakePlanRunner{
			upgrades: map[string]toolchain.ModuleInfo{
				"example.com/b1": {Path: "example.com/b1", Version: "v1.1.0"},
				"example.com/b2": {Path: "example.com/b2", Version: "v1.1.0"},
			},
		}
		_, err := Build(t.Context(), ws, runner, Options{
			MaxBacktrackRounds: 1,
			Policy: policy.Config{
				Breaking: policy.BreakingSkip,
				BreakOn:  policy.BreakCompile,
			},
			Compare: func(_ context.Context, opts apidiff.CompareOptions) (*apidiff.Result, error) {
				if _, ok := opts.UpdatedModules["example.com/b1"]; ok {
					return &apidiff.Result{
						CompileErrors: []apidiff.CompileError{{Package: "example.com/app", Errors: []string{"b1.Run"}, SuspectDeps: []string{"example.com/b1"}}},
					}, nil
				}
				if _, ok := opts.UpdatedModules["example.com/b2"]; ok {
					return &apidiff.Result{
						CompileErrors: []apidiff.CompileError{{Package: "example.com/app", Errors: []string{"b2.Use"}, SuspectDeps: []string{"example.com/b2"}}},
					}, nil
				}
				return &apidiff.Result{}, nil
			},
		})
		berr, ok := errors.AsType[*BreakingError](err)
		if !ok || berr.Cause != BreakingBacktrackExhausted || berr.Attempts != 1 {
			t.Fatalf("Build error = %v, want *BreakingError{Cause: BreakingBacktrackExhausted, Attempts: 1}", err)
		}
	})

	t.Run("BreakingSkip unisolatable guard returns BreakingError", func(t *testing.T) {
		ws := setupSingleMod(t, "module example.com/app\n\ngo 1.27.0\n\nrequire example.com/a v1.0.0\n")
		runner := &fakePlanRunner{
			upgrades: map[string]toolchain.ModuleInfo{
				"example.com/a": {Path: "example.com/a", Version: "v1.1.0"},
			},
		}
		// Compare always blames a phantom unheld-able module "example.com/ghost" so len(held) stops growing on attempt 1.
		_, err := Build(t.Context(), ws, runner, Options{
			Policy: policy.Config{
				Breaking: policy.BreakingSkip,
				BreakOn:  policy.BreakCompile,
			},
			Compare: func(_ context.Context, _ apidiff.CompareOptions) (*apidiff.Result, error) {
				return &apidiff.Result{
					CompileErrors: []apidiff.CompileError{
						{Package: "example.com/app", Errors: []string{"ghost.Fail"}, SuspectDeps: []string{"example.com/ghost"}},
					},
				}, nil
			},
		})
		berr, ok := errors.AsType[*BreakingError](err)
		if !ok || berr.Cause != BreakingUnisolatable {
			t.Fatalf("Build error = %v, want *BreakingError{Cause: BreakingUnisolatable}", err)
		}
	})

	t.Run("unattributed compile error emits WarningUnattributedError under BreakingSkip", func(t *testing.T) {
		ws := setupSingleMod(t, "module example.com/app\n\ngo 1.27.0\n\nrequire example.com/a v1.0.0\n")
		runner := &fakePlanRunner{
			upgrades: map[string]toolchain.ModuleInfo{
				"example.com/a": {Path: "example.com/a", Version: "v1.1.0"},
			},
		}
		plan, err := Build(t.Context(), ws, runner, Options{
			Policy: policy.Config{
				Breaking: policy.BreakingSkip,
				BreakOn:  policy.BreakCompile,
			},
			Compare: func(_ context.Context, _ apidiff.CompareOptions) (*apidiff.Result, error) {
				return &apidiff.Result{
					CompileErrors: []apidiff.CompileError{{Package: "example.com/app", Errors: []string{"pre-existing syntax error"}}},
				}, nil
			},
		})
		if err != nil {
			t.Fatalf("Build error = %v", err)
		}
		if len(plan.Warnings) != 1 || plan.Warnings[0].Code != WarningUnattributedError {
			t.Fatalf("Warnings = %+v, want [WarningUnattributedError]", plan.Warnings)
		}
	})
}
