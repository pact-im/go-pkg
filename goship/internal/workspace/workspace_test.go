package workspace

import (
	"context"
	"slices"
	"testing"

	"go.pact.im/x/goship/internal/vcs/memvcs"
)

func TestLoadModes(t *testing.T) {
	mv := memvcs.New(map[string][]byte{
		"go.work":       []byte("go 1.27.0\nuse (\n\t./a\n\t./_tools\n\t./sub/tests\n)\n"),
		"a/go.mod":      []byte("module example.com/a\ngo 1.27.0\n"),
		"_tools/go.mod": []byte("module example.com/_tools\ngo 1.27.0\n"),
		"sub/tests/go.mod": []byte(
			"module example.com/sub/tests\n" +
				"go 1.27.0\n" +
				"require example.com/a v0.0.0-00010101000000-000000000000\n",
		),
		"vendor/x/go.mod": []byte("module example.com/vendor/x\ngo 1.27.0\n"),
	})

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
