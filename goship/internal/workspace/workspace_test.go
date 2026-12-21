package workspace

import (
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/tools/txtar"

	"go.pact.im/x/goship/internal/vcs/memvcs"
)

func TestLoadModes(t *testing.T) {
	ar, err := txtar.ParseFile(filepath.Join("testdata", "modes.txtar"))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	files := make(map[string][]byte, len(ar.Files))
	for _, f := range ar.Files {
		files[f.Name] = f.Data
	}
	mv := memvcs.New(files)

	filesNoWork := make(map[string][]byte, len(files))
	for k, v := range files {
		if k != DefaultWorkFile {
			filesNoWork[k] = v
		}
	}
	mvNoWork := memvcs.New(filesNoWork)

	wantAll := []string{
		"example.com/_tools",
		"example.com/a",
		"example.com/sub/tests",
	}

	tests := []struct {
		name       string
		repo       *memvcs.Repo
		spec       string
		want       []string
		wantInfo   Info
		wantString string
		wantErr    bool
	}{
		{
			name:       "auto uses go.work",
			repo:       mv,
			spec:       "auto",
			want:       wantAll,
			wantInfo:   Info{Mode: ModeWork, File: DefaultWorkFile},
			wantString: "work:go.work",
		},
		{
			name:       "auto falls back to walk without go.work",
			repo:       mvNoWork,
			spec:       "",
			want:       wantAll,
			wantInfo:   Info{Mode: ModeWalk},
			wantString: "walk",
		},
		{
			name:       "work reads go.work",
			repo:       mv,
			spec:       "work",
			want:       wantAll,
			wantInfo:   Info{Mode: ModeWork, File: DefaultWorkFile},
			wantString: "work:go.work",
		},
		{
			name:       "walk skips vendor",
			repo:       mv,
			spec:       "walk",
			want:       wantAll,
			wantInfo:   Info{Mode: ModeWalk},
			wantString: "walk",
		},
		{
			name:       "modules loads explicit dirs",
			repo:       mv,
			spec:       "modules:./a,sub/tests",
			want:       []string{"example.com/a", "example.com/sub/tests"},
			wantInfo:   Info{Mode: ModeModules, Dirs: []string{"a", "sub/tests"}},
			wantString: "modules",
		},
		{
			name:    "missing explicit work file fails",
			repo:    mv,
			spec:    "work:missing.work",
			wantErr: true,
		},
		{
			name:    "auto rejects argument",
			repo:    mv,
			spec:    "auto:go.work",
			wantErr: true,
		},
		{
			name:    "walk rejects argument",
			repo:    mv,
			spec:    "walk:extra",
			wantErr: true,
		},
		{
			name:    "work rejects empty file after colon",
			repo:    mv,
			spec:    "work:",
			wantErr: true,
		},
		{
			name:    "modules requires dirs",
			repo:    mv,
			spec:    "modules",
			wantErr: true,
		},
		{
			name:    "modules rejects non-local dir",
			repo:    mv,
			spec:    "modules:../outside",
			wantErr: true,
		},
		{
			name:    "unknown mode fails",
			repo:    mv,
			spec:    "invalid",
			wantErr: true,
		},
	}

	ctx := t.Context()

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rev, err := tc.repo.ResolveRev(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			l, err := Parse(tc.spec)
			if err != nil {
				if !tc.wantErr {
					t.Fatalf("Parse(%q) unexpected error: %v", tc.spec, err)
				}
				return
			}
			res, err := l.Load(ctx, tc.repo, rev.ID)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Load() = %+v, want error", res)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			var got []string
			for _, m := range res.Modules {
				got = append(got, m.Path)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Load() modules = %v, want %v", got, tc.want)
			}
			if res.Info.Mode != tc.wantInfo.Mode ||
				res.Info.File != tc.wantInfo.File ||
				!slices.Equal(res.Info.Dirs, tc.wantInfo.Dirs) {
				t.Fatalf("Load() info = %+v, want %+v", res.Info, tc.wantInfo)
			}
			if res.Info.String() != tc.wantString {
				t.Fatalf("Info.String() = %q, want %q", res.Info.String(), tc.wantString)
			}
		})
	}
}

func TestReadModuleLocalReplace(t *testing.T) {
	mv := memvcs.New(map[string][]byte{
		"a/go.mod": []byte("module example.com/a\n\ngo 1.27.0\n"),
		"a/tests/go.mod": []byte(`module example.com/a/tests

go 1.27.0

require (
	example.com/a v0.0.0-00010101000000-000000000000
	example.com/ext v1.0.0
)

replace example.com/a => ../
`),
	})
	rev, err := mv.ResolveRev(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	res, err := (&WalkLoader{}).Load(t.Context(), mv, rev.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for _, m := range res.Modules {
		if m.Path != "example.com/a/tests" {
			continue
		}
		got := make(map[string]bool, len(m.Requires))
		for _, req := range m.Requires {
			got[req.Path] = req.LocalReplaced
		}
		if !got["example.com/a"] {
			t.Fatalf("expected example.com/a LocalReplaced=true, got %+v", m.Requires)
		}
		if got["example.com/ext"] {
			t.Fatalf("expected example.com/ext LocalReplaced=false, got %+v", m.Requires)
		}
		return
	}
	t.Fatal("example.com/a/tests module not found")
}
