package modgraph

import (
	"errors"
	"path"
	"slices"
	"testing"
)

func TestFilter(t *testing.T) {
	mods := []*Module{
		{Path: "example.com/_tools", Dir: "_tools"},
		{Path: "example.com/a", Dir: "a"},
		{Path: "example.com/b", Dir: "b"},
		{
			Path: "example.com/sub/tests",
			Dir:  "sub/tests",
			Requires: []Require{
				{Path: "example.com/a", Version: "v0.0.0-00010101000000-000000000000"},
			},
		},
	}

	tests := []struct {
		name        string
		opts        FilterOptions
		wantKept    []string
		wantSkipped map[string]SkipReason
		checkErr    func(t *testing.T, err error)
	}{
		{
			name: "exclude glob and fake version",
			opts: FilterOptions{
				Exclude:         []string{"_tools", "**/_tools"},
				ExcludeVersions: []string{"v0.0.0-00010101000000-000000000000"},
			},
			wantKept: []string{"example.com/a", "example.com/b"},
			wantSkipped: map[string]SkipReason{
				"example.com/_tools": {Kind: SkipExcluded},
				"example.com/sub/tests": {
					Kind:       SkipExcludedVersion,
					Version:    "v0.0.0-00010101000000-000000000000",
					Dependency: "example.com/a",
				},
			},
		},
		{
			name: "include glob",
			opts: FilterOptions{
				Include: []string{"example.com/a"},
			},
			wantKept: []string{"example.com/a"},
			wantSkipped: map[string]SkipReason{
				"example.com/_tools":    {Kind: SkipNotIncluded},
				"example.com/b":         {Kind: SkipNotIncluded},
				"example.com/sub/tests": {Kind: SkipNotIncluded},
			},
		},
		{
			name: "explicit target by dir",
			opts: FilterOptions{
				Targets: []string{"./b"},
			},
			wantKept: []string{"example.com/b"},
			wantSkipped: map[string]SkipReason{
				"example.com/_tools":    {Kind: SkipNotTargeted},
				"example.com/a":         {Kind: SkipNotTargeted},
				"example.com/sub/tests": {Kind: SkipNotTargeted},
			},
		},
		{
			name: "unknown target fails with TargetNotFoundError",
			opts: FilterOptions{
				Targets: []string{"./nonexistent"},
			},
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				targetErr, ok := errors.AsType[*TargetNotFoundError](err)
				if !ok || targetErr.Target != "nonexistent" {
					t.Fatalf("error = %v, want *TargetNotFoundError{Target: nonexistent}", err)
				}
			},
		},
		{
			name: "invalid glob fails with InvalidGlobError",
			opts: FilterOptions{
				Exclude: []string{"[unclosed"},
			},
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				if _, ok := errors.AsType[*InvalidGlobError](err); !ok || !errors.Is(err, path.ErrBadPattern) {
					t.Fatalf("error = %v, want *InvalidGlobError wrapping path.ErrBadPattern", err)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kept, skipped, err := Filter(mods, tc.opts)
			if tc.checkErr != nil {
				if err == nil {
					t.Fatalf("Filter() = %+v, want error", kept)
				}
				tc.checkErr(t, err)
				return
			}
			if err != nil {
				t.Fatalf("Filter() unexpected error: %v", err)
			}
			var got []string
			for _, m := range kept {
				got = append(got, m.Path)
			}
			if !slices.Equal(got, tc.wantKept) {
				t.Fatalf("kept = %v, want %v", got, tc.wantKept)
			}
			if len(skipped) != len(tc.wantSkipped) {
				t.Fatalf("skipped = %+v, want %+v", skipped, tc.wantSkipped)
			}
			for _, s := range skipped {
				if want, ok := tc.wantSkipped[s.Module.Path]; !ok || s.Reason != want {
					t.Fatalf("skipped[%s] = %+v, want %+v", s.Module.Path, s.Reason, want)
				}
			}
		})
	}
}
