package apidiff

import (
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/tools/go/packages"

	"go.pact.im/x/goupdate/internal/toolchain"
)

func TestBreakingModules(t *testing.T) {
	res := &Result{
		Modules: []ModuleDiff{
			{
				Path:            "example.com/good",
				OldVersion:      "v1.0.0",
				NewVersion:      "v1.1.0",
				ChangedPackages: []PackageDiff{{Path: "example.com/good", Compatible: []string{"FuncB: added"}}},
			},
			{
				Path:            "example.com/breakapi",
				OldVersion:      "v1.0.0",
				NewVersion:      "v1.1.0",
				ChangedPackages: []PackageDiff{{Path: "example.com/breakapi", Incompatible: []string{"OldFunc: removed"}}},
			},
			{
				Path:            "example.com/breakcompile",
				OldVersion:      "v1.0.0",
				NewVersion:      "v1.1.0",
				ChangedPackages: []PackageDiff{{Path: "example.com/breakcompile", Incompatible: []string{"Run: changed"}}},
			},
		},
		CompileErrors: []CompileError{
			{
				Package:     "example.com/app",
				Module:      "example.com/app",
				Errors:      []string{"main.go:10: not enough arguments in call to breakcompile.Run"},
				SuspectDeps: []string{"example.com/breakcompile", "example.com/good"},
			},
		},
	}

	tests := []struct {
		name           string
		includeAPIDiff bool
		want           []string
	}{
		{name: "compile only", includeAPIDiff: false, want: []string{"example.com/breakcompile"}},
		{name: "compile and apidiff", includeAPIDiff: true, want: []string{"example.com/breakapi", "example.com/breakcompile"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := res.BreakingModules(tc.includeAPIDiff); !slices.Equal(got, tc.want) {
				t.Fatalf("BreakingModules(%v) = %v, want %v", tc.includeAPIDiff, got, tc.want)
			}
		})
	}
}

func TestModuleDiffPredicates(t *testing.T) {
	tests := []struct {
		name          string
		diff          ModuleDiff
		wantUnchanged bool
		wantBreaking  bool
	}{
		{
			name:          "empty",
			diff:          ModuleDiff{Path: "example.com/a", OldVersion: "v1.0.0", NewVersion: "v1.0.1"},
			wantUnchanged: true,
		},
		{
			name: "compatible addition",
			diff: ModuleDiff{
				Path:            "example.com/b",
				AddedPackages:   []string{"example.com/b/sub"},
				ChangedPackages: []PackageDiff{{Path: "example.com/b", Compatible: []string{"X: added"}}},
			},
		},
		{
			name:         "removed package is breaking",
			diff:         ModuleDiff{Path: "example.com/c", RemovedPackages: []string{"example.com/c/old"}},
			wantBreaking: true,
		},
		{
			name:         "new broken package is breaking",
			diff:         ModuleDiff{Path: "example.com/d", NewBroken: []BrokenPackage{{Path: "example.com/d/p", Errors: []string{"err"}}}},
			wantBreaking: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.diff.Unchanged(); got != tc.wantUnchanged {
				t.Errorf("Unchanged() = %v, want %v", got, tc.wantUnchanged)
			}
			if got := tc.diff.HasBreaking(); got != tc.wantBreaking {
				t.Errorf("HasBreaking() = %v, want %v", got, tc.wantBreaking)
			}
		})
	}
}

func TestIsInternalPackage(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"internal", true},
		{"internal/foo", true},
		{"google.golang.org/grpc/internal", true},
		{"google.golang.org/grpc/internal/transport", true},
		{"google.golang.org/grpc", false},
		{"example.com/internalize/pkg", false},
		{"example.com/myinternal", false},
	}
	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			if got := isInternalPackage(tc.path); got != tc.want {
				t.Fatalf("isInternalPackage(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

func TestMentionsModule(t *testing.T) {
	tests := []struct {
		name    string
		errs    []string
		modPath string
		want    bool
	}{
		{name: "v2 strips suffix and matches package ident", errs: []string{"main.go:5: undefined: lipgloss.NewStyle"}, modPath: "charm.land/lipgloss/v2", want: true},
		{name: "v2 does not false-match literal v2.", errs: []string{"main.go:5: v2.0.0 incompatibility"}, modPath: "charm.land/lipgloss/v2", want: false},
		{name: "short base x rejects ctx.Done", errs: []string{"main.go:8: undefined: ctx.Done"}, modPath: "go.pact.im/x", want: false},
		{name: "short base x matches x.Foo", errs: []string{"main.go:8: undefined: x.Foo"}, modPath: "go.pact.im/x", want: true},
		{name: "full module path match", errs: []string{`cannot import "example.com/foo/v2"`}, modPath: "example.com/foo/v2", want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := mentionsModule(tc.errs, tc.modPath); got != tc.want {
				t.Fatalf("mentionsModule(%v, %q) = %v, want %v", tc.errs, tc.modPath, got, tc.want)
			}
		})
	}
}

func TestBuildLoadTargetsAndIsMissingPackage(t *testing.T) {
	workTargets := buildLoadTargets("/repo", "/repo/go.work", []string{"a", "b"})
	if len(workTargets) != 1 || workTargets[0].workFile != "/repo/go.work" || !slices.Equal(workTargets[0].patterns, []string{"work"}) {
		t.Fatalf("work targets = %+v", workTargets)
	}
	walkTargets := buildLoadTargets("/repo", "", []string{"a", "b"})
	if len(walkTargets) != 2 || walkTargets[0].dir != filepath.Join("/repo", "a") || walkTargets[1].dir != filepath.Join("/repo", "b") {
		t.Fatalf("walk targets = %+v", walkTargets)
	}

	missingTests := []struct {
		name string
		errs []packages.Error
		want bool
	}{
		{name: "no errors", want: false},
		{name: "missing module provides package", errs: []packages.Error{{Msg: "no required module provides package example.com/dep/old"}}, want: true},
		{name: "cannot find package", errs: []packages.Error{{Msg: "cannot find package example.com/dep/old"}}, want: true},
		{name: "type error is not missing", errs: []packages.Error{{Msg: "undefined: Foo"}}, want: false},
	}
	for _, tc := range missingTests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMissingPackage(&packages.Package{Errors: tc.errs}); got != tc.want {
				t.Fatalf("isMissingPackage = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDiffLoadedPackagesBrokenNotDuplicated(t *testing.T) {
	mod := &packages.Module{Path: "example.com/mod"}
	oldPkgs := []*packages.Package{
		{PkgPath: "example.com/mod/breaks", Module: mod, Types: types.NewPackage("example.com/mod/breaks", "breaks")},
		{PkgPath: "example.com/mod/fixes", Module: mod, Errors: []packages.Error{{Msg: "old broken"}}},
	}
	newPkgs := []*packages.Package{
		{PkgPath: "example.com/mod/breaks", Module: mod, Errors: []packages.Error{{Msg: "new broken"}}},
		{PkgPath: "example.com/mod/fixes", Module: mod, Types: types.NewPackage("example.com/mod/fixes", "fixes")},
	}
	diffs := DiffLoadedPackages(map[string]VersionPair{"example.com/mod": {Old: "v1.0.0", New: "v1.1.0"}}, oldPkgs, newPkgs)
	if len(diffs) != 1 {
		t.Fatalf("len(diffs) = %d, want 1", len(diffs))
	}
	md := diffs[0]
	if len(md.RemovedPackages) != 0 || len(md.AddedPackages) != 0 || len(md.NewBroken) != 1 || len(md.OldBroken) != 1 {
		t.Fatalf("unexpected ModuleDiff: %+v", md)
	}
}

func TestCompareEndToEnd(t *testing.T) {
	t.Run("direct break filters internal packages", func(t *testing.T) {
		base := t.TempDir()
		depV1 := filepath.Join(base, "dep-v1")
		writeFile(t, filepath.Join(depV1, "go.mod"), "module example.com/dep\n\ngo 1.27.0\n")
		writeFile(t, filepath.Join(depV1, "dep.go"), "package dep\n\nimport \"example.com/dep/internal/secret\"\n\nfunc Call() int { return secret.Val() }\n")
		writeFile(t, filepath.Join(depV1, "internal", "secret", "secret.go"), "package secret\n\nfunc Val() int { return 1 }\n")

		depV2 := filepath.Join(base, "dep-v2")
		writeFile(t, filepath.Join(depV2, "go.mod"), "module example.com/dep\n\ngo 1.27.0\n")
		writeFile(t, filepath.Join(depV2, "dep.go"), "package dep\n\nimport \"example.com/dep/internal/secret\"\n\nfunc Call(n int) int { return secret.Val(n) }\nfunc Extra() {}\n")
		writeFile(t, filepath.Join(depV2, "internal", "secret", "secret.go"), "package secret\n\nfunc Val(n int) int { return n }\n")

		realDir := filepath.Join(base, "real")
		writeFile(t, filepath.Join(realDir, "go.mod"), "module example.com/app\n\ngo 1.27.0\n\nrequire example.com/dep v1.0.0\n\nreplace example.com/dep => "+filepath.ToSlash(depV1)+"\n")
		writeFile(t, filepath.Join(realDir, "app.go"), "package app\n\nimport \"example.com/dep\"\n\nfunc Use() int { return dep.Call() }\n")

		shadowDir := filepath.Join(base, "shadow")
		writeFile(t, filepath.Join(shadowDir, "go.mod"), "module example.com/app\n\ngo 1.27.0\n\nrequire example.com/dep v1.1.0\n\nreplace example.com/dep => "+filepath.ToSlash(depV2)+"\n")
		writeFile(t, filepath.Join(shadowDir, "app.go"), "package app\n\nimport \"example.com/dep\"\n\nfunc Use() int { return dep.Call() }\n")

		res, err := Compare(t.Context(), CompareOptions{
			RealDir:          realDir,
			ShadowDir:        shadowDir,
			WorkspaceRelDirs: []string{"."},
			WorkspaceModules: map[string]bool{"example.com/app": true},
			UpdatedModules:   map[string]VersionPair{"example.com/dep": {Old: "v1.0.0", New: "v1.1.0"}},
			RunAPIDiff:       true,
			CheckCompile:     true,
			Runner:           toolchain.NewGoRunner(),
		})
		if err != nil {
			t.Fatalf("Compare error = %v", err)
		}
		md, ok := res.ModuleByPath("example.com/dep")
		if !ok || !md.HasBreaking() || len(md.ChangedPackages) != 1 {
			t.Fatalf("unexpected ModuleDiff: %+v", md)
		}
		if got := res.BreakingModules(false); !slices.Equal(got, []string{"example.com/dep"}) {
			t.Fatalf("BreakingModules(compile) = %v, want [example.com/dep]", got)
		}
	})

	t.Run("transitive dependency compile error detected via packages.Visit", func(t *testing.T) {
		base := t.TempDir()
		depBV1 := filepath.Join(base, "depb-v1")
		writeFile(t, filepath.Join(depBV1, "go.mod"), "module example.com/depb\n\ngo 1.27.0\n")
		writeFile(t, filepath.Join(depBV1, "b.go"), "package depb\n\nfunc Value() int { return 1 }\n")

		depBV2 := filepath.Join(base, "depb-v2")
		writeFile(t, filepath.Join(depBV2, "go.mod"), "module example.com/depb\n\ngo 1.27.0\n")
		writeFile(t, filepath.Join(depBV2, "b.go"), "package depb\n\nfunc Value(x int) int { return x }\n")

		depA := filepath.Join(base, "depa")
		writeFile(t, filepath.Join(depA, "go.mod"), "module example.com/depa\n\ngo 1.27.0\n\nrequire example.com/depb v1.0.0\n")
		writeFile(t, filepath.Join(depA, "a.go"), "package depa\n\nimport \"example.com/depb\"\n\nfunc Call() int { return depb.Value() }\n")

		realDir := filepath.Join(base, "real")
		writeFile(t, filepath.Join(realDir, "go.mod"), "module example.com/app\n\ngo 1.27.0\n\nrequire (\n\texample.com/depa v1.0.0\n\texample.com/depb v1.0.0\n)\n\nreplace (\n\texample.com/depa => "+filepath.ToSlash(depA)+"\n\texample.com/depb => "+filepath.ToSlash(depBV1)+"\n)\n")
		writeFile(t, filepath.Join(realDir, "app.go"), "package app\n\nimport \"example.com/depa\"\n\nfunc Run() int { return depa.Call() }\n")

		shadowDir := filepath.Join(base, "shadow")
		writeFile(t, filepath.Join(shadowDir, "go.mod"), "module example.com/app\n\ngo 1.27.0\n\nrequire (\n\texample.com/depa v1.0.0\n\texample.com/depb v1.1.0\n)\n\nreplace (\n\texample.com/depa => "+filepath.ToSlash(depA)+"\n\texample.com/depb => "+filepath.ToSlash(depBV2)+"\n)\n")
		writeFile(t, filepath.Join(shadowDir, "app.go"), "package app\n\nimport \"example.com/depa\"\n\nfunc Run() int { return depa.Call() }\n")

		res, err := Compare(t.Context(), CompareOptions{
			RealDir:          realDir,
			ShadowDir:        shadowDir,
			WorkspaceRelDirs: []string{"."},
			WorkspaceModules: map[string]bool{"example.com/app": true},
			UpdatedModules:   map[string]VersionPair{"example.com/depb": {Old: "v1.0.0", New: "v1.1.0"}},
			CheckCompile:     true,
			Runner:           toolchain.NewGoRunner(),
		})
		if err != nil {
			t.Fatalf("Compare error = %v", err)
		}
		if len(res.CompileErrors) == 0 || !slices.Equal(res.BreakingModules(false), []string{"example.com/depb"}) {
			t.Fatalf("expected depb to be blamed for transitive depa compile error: %+v", res)
		}
	})
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
