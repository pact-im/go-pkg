package apidiff

import (
	"context"
	"testing"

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
		name         string
		diff         ModuleDiff
		latest       string
		target       string
		wantBump     version.BumpKind
		wantWarnings int
	}{
		{
			name:         "v0 breaking suggests minor and warns on patch",
			diff:         breaking,
			latest:       "v0.1.0",
			target:       "v0.1.1",
			wantBump:     version.BumpMinor,
			wantWarnings: 1,
		},
		{
			name:         "v0 compatible suggests minor and passes on minor",
			diff:         compatible,
			latest:       "v0.1.0",
			target:       "v0.2.0",
			wantBump:     version.BumpMinor,
			wantWarnings: 0,
		},
		{
			name:         "v0 internal suggests patch",
			diff:         internalOnly,
			latest:       "v0.1.0",
			target:       "v0.1.1",
			wantBump:     version.BumpPatch,
			wantWarnings: 0,
		},
		{
			name:         "v1 breaking suggests major and warns on minor",
			diff:         breaking,
			latest:       "v1.2.0",
			target:       "v1.3.0",
			wantBump:     version.BumpMajor,
			wantWarnings: 1,
		},
		{
			name:         "v1 compatible suggests minor and warns on patch",
			diff:         compatible,
			latest:       "v1.2.0",
			target:       "v1.2.1",
			wantBump:     version.BumpMinor,
			wantWarnings: 1,
		},
		{
			name:         "v1 internal suggests patch and passes on patch",
			diff:         internalOnly,
			latest:       "v1.2.0",
			target:       "v1.2.1",
			wantBump:     version.BumpPatch,
			wantWarnings: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.diff.SuggestedBump(tc.latest); got != tc.wantBump {
				t.Fatalf("SuggestedBump(%q) = %q, want %q", tc.latest, got, tc.wantBump)
			}
			warns := tc.diff.CheckCompatibility(tc.latest, tc.target)
			if len(warns) != tc.wantWarnings {
				t.Fatalf("CheckCompatibility(%q, %q) = %v, want %d warnings", tc.latest, tc.target, warns, tc.wantWarnings)
			}
		})
	}
}

func TestCompareViaMemVCS(t *testing.T) {
	ctx := context.Background()
	repo := memvcs.New(map[string][]byte{
		"a/go.mod": []byte("module example.com/a\n\ngo 1.27.0\n"),
		"a/a.go":   []byte("package a\n\nfunc Foo() int { return 1 }\n"),
	})
	rev1, err := repo.ResolveRev(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	repo.AddTag("a/v1.0.0", rev1.ID)

	// Compatible addition: add Bar().
	rev2 := repo.CommitFiles("add Bar", map[string][]byte{
		"a/a.go": []byte("package a\n\nfunc Foo() int { return 1 }\nfunc Bar() string { return \"ok\" }\n"),
	})

	diff, err := Compare(ctx, repo, "a/v1.0.0", rev2, "a", []string{"a"})
	if err != nil {
		t.Fatalf("Compare compatible: %v", err)
	}
	if diff.HasIncompatible() || !diff.HasCompatible() {
		t.Fatalf("expected compatible-only diff, got %+v", diff)
	}
	if got := diff.SuggestedBump("v1.0.0"); got != version.BumpMinor {
		t.Fatalf("SuggestedBump = %q, want minor", got)
	}

	// Incompatible change: change Foo() signature.
	rev3 := repo.CommitFiles("break Foo", map[string][]byte{
		"a/a.go": []byte("package a\n\nfunc Foo() string { return \"1\" }\n"),
	})
	diffBreak, err := Compare(ctx, repo, "a/v1.0.0", rev3, "a", []string{"a"})
	if err != nil {
		t.Fatalf("Compare breaking: %v", err)
	}
	if !diffBreak.HasIncompatible() {
		t.Fatalf("expected incompatible diff, got %+v", diffBreak)
	}
	if got := diffBreak.SuggestedBump("v1.0.0"); got != version.BumpMajor {
		t.Fatalf("SuggestedBump = %q, want major", got)
	}
}
