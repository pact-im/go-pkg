package apidiff

import (
	"path/filepath"
	"testing"

	"golang.org/x/tools/txtar"

	"go.pact.im/x/goship/internal/vcs/memvcs"
	"go.pact.im/x/goship/internal/version"
)

func TestSuggestedBumpAndCheckCompatibility(t *testing.T) {
	breaking := ModuleDiff{
		Packages: []PackageDiff{{
			Path:         "example.com/a",
			Incompatible: []string{"Foo: removed"},
		}},
	}
	compatible := ModuleDiff{
		Packages: []PackageDiff{{
			Path:       "example.com/a",
			Compatible: []string{"Bar: added"},
		}},
	}
	internalOnly := ModuleDiff{}

	tests := []struct {
		name       string
		diff       ModuleDiff
		latest     string
		target     string
		wantBump   version.BumpKind
		wantIssues []CompatibilityIssue
	}{
		{
			name:     "v0.0.z breaking stays patch with no warnings",
			diff:     breaking,
			latest:   "v0.0.26",
			target:   "v0.0.27",
			wantBump: version.BumpPatch,
		},
		{
			name:     "v0.0.z compatible stays patch with no warnings",
			diff:     compatible,
			latest:   "v0.0.26",
			target:   "v0.0.27",
			wantBump: version.BumpPatch,
		},
		{
			name:     "v0.y.z breaking suggests minor and warns on patch",
			diff:     breaking,
			latest:   "v0.1.0",
			target:   "v0.1.1",
			wantBump: version.BumpMinor,
			wantIssues: []CompatibilityIssue{{
				Kind:         IssueIncompatibleRequiresMinor,
				From:         "v0.1.0",
				To:           "v0.1.1",
				RequiredBump: version.BumpMinor,
			}},
		},
		{
			name:     "v0.y.z compatible suggests patch and passes on patch",
			diff:     compatible,
			latest:   "v0.1.0",
			target:   "v0.1.1",
			wantBump: version.BumpPatch,
		},
		{
			name:     "v0.y.z internal suggests patch",
			diff:     internalOnly,
			latest:   "v0.1.0",
			target:   "v0.1.1",
			wantBump: version.BumpPatch,
		},
		{
			name:     "v1 breaking suggests major and warns on minor",
			diff:     breaking,
			latest:   "v1.2.0",
			target:   "v1.3.0",
			wantBump: version.BumpMajor,
			wantIssues: []CompatibilityIssue{{
				Kind:         IssueIncompatibleRequiresMajor,
				From:         "v1.2.0",
				To:           "v1.3.0",
				RequiredBump: version.BumpMajor,
			}},
		},
		{
			name:     "v1 compatible suggests minor and warns on patch",
			diff:     compatible,
			latest:   "v1.2.0",
			target:   "v1.2.1",
			wantBump: version.BumpMinor,
			wantIssues: []CompatibilityIssue{{
				Kind:         IssueCompatibleRequiresMinor,
				From:         "v1.2.0",
				To:           "v1.2.1",
				RequiredBump: version.BumpMinor,
			}},
		},
		{
			name:     "v1 internal suggests patch and passes on patch",
			diff:     internalOnly,
			latest:   "v1.2.0",
			target:   "v1.2.1",
			wantBump: version.BumpPatch,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.diff.SuggestedBump(tc.latest); got != tc.wantBump {
				t.Fatalf("SuggestedBump(%q) = %q, want %q", tc.latest, got, tc.wantBump)
			}
			issues := tc.diff.CheckCompatibility(tc.latest, tc.target)
			if len(issues) != len(tc.wantIssues) {
				t.Fatalf("CheckCompatibility(%q, %q) = %+v, want %+v", tc.latest, tc.target, issues, tc.wantIssues)
			}
			for i, want := range tc.wantIssues {
				if issues[i] != want {
					t.Fatalf("issue[%d] = %+v, want %+v", i, issues[i], want)
				}
				if issues[i].String() == "" {
					t.Fatalf("issue[%d].String() is empty", i)
				}
			}
		})
	}
}

func TestCompareViaMemVCS(t *testing.T) {
	ctx := t.Context()
	ar, err := txtar.ParseFile(filepath.Join("testdata", "base.txtar"))
	if err != nil {
		t.Fatalf("parse base fixture: %v", err)
	}
	baseFiles := make(map[string][]byte, len(ar.Files))
	for _, f := range ar.Files {
		baseFiles[f.Name] = f.Data
	}

	tests := []struct {
		name             string
		update           map[string][]byte
		wantCompatible   bool
		wantIncompatible bool
		wantBump         version.BumpKind
	}{
		{
			name: "compatible addition",
			update: map[string][]byte{
				"a/a.go": []byte("package a\n\nfunc Foo() int { return 1 }\nfunc Bar() string { return \"ok\" }\n"),
			},
			wantCompatible: true,
			wantBump:       version.BumpMinor,
		},
		{
			name: "breaking signature change",
			update: map[string][]byte{
				"a/a.go": []byte("package a\n\nfunc Foo() string { return \"1\" }\n"),
			},
			wantIncompatible: true,
			wantBump:         version.BumpMajor,
		},
		{
			name: "internal implementation change",
			update: map[string][]byte{
				"a/a.go": []byte("package a\n\nfunc Foo() int { return 2 }\n"),
			},
			wantBump: version.BumpPatch,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := memvcs.New(baseFiles)
			rev1, err := repo.ResolveRev(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			repo.AddTag("a/v1.0.0", rev1.ID)

			rev2 := repo.CommitFiles(tc.name, tc.update)
			diff, err := Compare(ctx, repo, "a/v1.0.0", rev2, "a", []string{"a"})
			if err != nil {
				t.Fatalf("Compare: %v", err)
			}
			if diff.HasCompatible() != tc.wantCompatible || diff.HasIncompatible() != tc.wantIncompatible {
				t.Fatalf(
					"diff compatible=%v incompatible=%v, want %v/%v (%+v)",
					diff.HasCompatible(), diff.HasIncompatible(),
					tc.wantCompatible, tc.wantIncompatible, diff,
				)
			}
			if got := diff.SuggestedBump("v1.0.0"); got != tc.wantBump {
				t.Fatalf("SuggestedBump = %q, want %q", got, tc.wantBump)
			}
		})
	}
}
