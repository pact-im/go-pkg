package modgraph

import (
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
		wantSkipped int
		wantErr     bool
	}{
		{
			name: "exclude glob and fake version",
			opts: FilterOptions{
				Exclude:         []string{"_tools", "**/_tools"},
				ExcludeVersions: []string{"v0.0.0-00010101000000-000000000000"},
			},
			wantKept:    []string{"example.com/a", "example.com/b"},
			wantSkipped: 2,
		},
		{
			name: "include glob",
			opts: FilterOptions{
				Include: []string{"example.com/a"},
			},
			wantKept:    []string{"example.com/a"},
			wantSkipped: 3,
		},
		{
			name: "explicit target by dir",
			opts: FilterOptions{
				Targets: []string{"./b"},
			},
			wantKept:    []string{"example.com/b"},
			wantSkipped: 3,
		},
		{
			name: "unknown target fails",
			opts: FilterOptions{
				Targets: []string{"./nonexistent"},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kept, skipped, err := Filter(mods, tc.opts)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Filter() = %+v, want error", kept)
				}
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
			if len(skipped) != tc.wantSkipped {
				t.Fatalf("skipped = %d, want %d", len(skipped), tc.wantSkipped)
			}
		})
	}
}
