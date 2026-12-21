package apidiff

import (
	"slices"
	"testing"
)

func TestBreakingModulesAttribution(t *testing.T) {
	res := &Result{
		Modules: []ModuleDiff{
			{
				Path:       "example.com/good",
				OldVersion: "v1.0.0",
				NewVersion: "v1.1.0",
				ChangedPackages: []PackageDiff{
					{Path: "example.com/good", Compatible: []string{"FuncB: added"}},
				},
			},
			{
				Path:       "example.com/breakapi",
				OldVersion: "v1.0.0",
				NewVersion: "v1.1.0",
				ChangedPackages: []PackageDiff{
					{Path: "example.com/breakapi", Incompatible: []string{"OldFunc: removed"}},
				},
			},
			{
				Path:       "example.com/breakcompile",
				OldVersion: "v1.0.0",
				NewVersion: "v1.1.0",
				ChangedPackages: []PackageDiff{
					{Path: "example.com/breakcompile", Incompatible: []string{"Run: changed from func() to func(int)"}},
				},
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

	// Compile-only mode must refine suspects via apidiff/error text so "good" is
	// NOT blamed and "breakapi" (unused symbol) is NOT blamed.
	compileCulprits := res.BreakingModules(false)
	if !slices.Equal(compileCulprits, []string{"example.com/breakcompile"}) {
		t.Fatalf("BreakingModules(compile) = %v, want [example.com/breakcompile]", compileCulprits)
	}

	// APIDiff mode blames both breakapi and breakcompile, still excluding good.
	apiCulprits := res.BreakingModules(true)
	if !slices.Equal(apiCulprits, []string{"example.com/breakapi", "example.com/breakcompile"}) {
		t.Fatalf("BreakingModules(apidiff) = %v, want [example.com/breakapi example.com/breakcompile]", apiCulprits)
	}
}

func TestModuleDiffPredicates(t *testing.T) {
	empty := ModuleDiff{Path: "example.com/a", OldVersion: "v1.0.0", NewVersion: "v1.0.1"}
	if !empty.Unchanged() || empty.HasBreaking() {
		t.Fatalf("empty diff: Unchanged=%v HasBreaking=%v", empty.Unchanged(), empty.HasBreaking())
	}

	compat := ModuleDiff{
		Path:            "example.com/b",
		AddedPackages:   []string{"example.com/b/sub"},
		ChangedPackages: []PackageDiff{{Path: "example.com/b", Compatible: []string{"X: added"}}},
	}
	if compat.Unchanged() || compat.HasBreaking() {
		t.Fatalf("compat diff: Unchanged=%v HasBreaking=%v", compat.Unchanged(), compat.HasBreaking())
	}

	removedPkg := ModuleDiff{
		Path:            "example.com/c",
		RemovedPackages: []string{"example.com/c/old"},
	}
	if !removedPkg.HasBreaking() {
		t.Fatal("removed package must be treated as breaking")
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
		if got := isInternalPackage(tc.path); got != tc.want {
			t.Errorf("isInternalPackage(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
