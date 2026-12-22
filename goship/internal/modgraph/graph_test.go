package modgraph

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestBuild(t *testing.T) {
	tests := []struct {
		name       string
		modules    []*Module
		wantLayers [][]string
		wantErrSub string
	}{
		{
			name: "layered diamond graph",
			modules: []*Module{
				{
					Path: "example.com/c",
					Dir:  "c",
					Requires: []Require{
						{Path: "example.com/a"},
						{Path: "example.com/b"},
					},
				},
				{
					Path:     "example.com/b",
					Dir:      "b",
					Requires: []Require{{Path: "example.com/a"}},
				},
				{Path: "example.com/a", Dir: "a"},
				{Path: "example.com/d", Dir: "d"},
				{
					Path:     "example.com/e",
					Dir:      "e",
					Requires: []Require{{Path: "example.com/d"}},
				},
			},
			wantLayers: [][]string{
				{"example.com/a", "example.com/d"},
				{"example.com/b", "example.com/e"},
				{"example.com/c"},
			},
		},
		{
			name: "cycle detected",
			modules: []*Module{
				{
					Path:     "example.com/a",
					Dir:      "a",
					Requires: []Require{{Path: "example.com/b"}},
				},
				{
					Path:     "example.com/b",
					Dir:      "b",
					Requires: []Require{{Path: "example.com/a"}},
				},
			},
			wantErrSub: "circular",
		},
		{
			name: "duplicate module path",
			modules: []*Module{
				{Path: "example.com/a", Dir: "a1"},
				{Path: "example.com/a", Dir: "a2"},
			},
			wantErrSub: "duplicate module path",
		},
		{
			name: "duplicate module dir",
			modules: []*Module{
				{Path: "example.com/a", Dir: "a"},
				{Path: "example.com/b", Dir: "a"},
			},
			wantErrSub: "duplicate module directory",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g, err := Build(tc.modules)
			if tc.wantErrSub != "" {
				if err == nil {
					t.Fatal("Build() = nil error, want error")
				}
				if !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("error = %q, want substring %q", err, tc.wantErrSub)
				}
				_, isCycle := errors.AsType[*CycleError](err)
				_, isDupMod := errors.AsType[*DuplicateModuleError](err)
				_, isDupDir := errors.AsType[*DuplicateDirError](err)
				if !isCycle && !isDupMod && !isDupDir {
					t.Fatalf("Build() error = %T (%v), want typed modgraph error", err, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Build() unexpected error: %v", err)
			}

			layers := g.Layers()
			if len(layers) != len(tc.wantLayers) {
				t.Fatalf("got %d layers, want %d", len(layers), len(tc.wantLayers))
			}
			for i, want := range tc.wantLayers {
				var got []string
				for _, m := range layers[i] {
					got = append(got, m.Path)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("layer %d = %v, want %v", i, got, want)
				}
			}
		})
	}
}

func TestTransitiveDependents(t *testing.T) {
	mods := []*Module{
		{Path: "example.com/a", Dir: "a"},
		{Path: "example.com/b", Dir: "b", Requires: []Require{{Path: "example.com/a"}}},
		{
			Path: "example.com/c",
			Dir:  "c",
			Requires: []Require{
				{Path: "example.com/a"},
				{Path: "example.com/b"},
			},
		},
		{Path: "example.com/d", Dir: "d"},
		{Path: "example.com/e", Dir: "e", Requires: []Require{{Path: "example.com/d"}}},
	}

	g, err := Build(mods)
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	tests := []struct {
		name  string
		seeds []string
		want  []string
	}{
		{
			name:  "root seed expands transitively",
			seeds: []string{"example.com/a"},
			want:  []string{"example.com/a", "example.com/b", "example.com/c"},
		},
		{
			name:  "middle seed excludes upstream",
			seeds: []string{"example.com/b"},
			want:  []string{"example.com/b", "example.com/c"},
		},
		{
			name:  "leaf seed only includes itself",
			seeds: []string{"example.com/e"},
			want:  []string{"example.com/e"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := slices.Sorted(maps.Keys(g.TransitiveDependents(tc.seeds)))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("TransitiveDependents(%v) = %v, want %v", tc.seeds, got, tc.want)
			}
		})
	}
}

func TestTransitiveDeps(t *testing.T) {
	mods := []*Module{
		{Path: "example.com/a", Dir: "a"},
		{Path: "example.com/b", Dir: "b", Requires: []Require{{Path: "example.com/a"}}},
		{Path: "example.com/c", Dir: "c", Requires: []Require{{Path: "example.com/b"}}},
		{Path: "example.com/d", Dir: "d"},
	}

	g, err := Build(mods)
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	got := slices.Sorted(maps.Keys(g.TransitiveDeps([]string{"example.com/c"})))
	want := []string{"example.com/a", "example.com/b", "example.com/c"}
	if !slices.Equal(got, want) {
		t.Fatalf("TransitiveDeps = %v, want %v", got, want)
	}
}
