package workspace

import (
	"context"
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

	wantAll := []string{
		"example.com/_tools",
		"example.com/a",
		"example.com/sub/tests",
	}

	tests := []struct {
		name     string
		mode     Mode
		workFile string
		want     []string
		wantErr  bool
	}{
		{
			name: "auto uses go.work",
			mode: ModeAuto,
			want: wantAll,
		},
		{
			name: "work reads go.work",
			mode: ModeWork,
			want: wantAll,
		},
		{
			name: "walk skips vendor",
			mode: ModeWalk,
			want: wantAll,
		},
		{
			name:     "missing explicit work file fails",
			mode:     ModeAuto,
			workFile: "missing.work",
			wantErr:  true,
		},
		{
			name:    "unknown mode fails",
			mode:    Mode("invalid"),
			wantErr: true,
		},
	}

	ctx := context.Background()
	rev, err := mv.ResolveRev(ctx, "")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			l, err := New(tc.mode, tc.workFile)
			if err != nil {
				if !tc.wantErr {
					t.Fatalf("New(%q, %q) unexpected error: %v", tc.mode, tc.workFile, err)
				}
				return
			}
			mods, err := l.Load(ctx, mv, rev.ID)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Load() = %+v, want error", mods)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			var got []string
			for _, m := range mods {
				got = append(got, m.Path)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Load() = %v, want %v", got, tc.want)
			}
		})
	}
}
