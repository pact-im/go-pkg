package modsum

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"
	"golang.org/x/tools/txtar"

	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/vcstest"
)

func TestComputeFSAndRewriteModule(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": &fstest.MapFile{Data: []byte("module example.com/a\n\ngo 1.27.0\n")},
		"a/a.go":   &fstest.MapFile{Data: []byte("package a\n")},
		"a/nested/go.mod": &fstest.MapFile{
			Data: []byte("module example.com/a/nested\n\ngo 1.27.0\n"),
		},
		"a/nested/nested.go": &fstest.MapFile{Data: []byte("package nested\n")},
	}
	tracked := []vcs.FileEntry{
		{Path: "a/go.mod", Mode: fs.FileMode(0o644)},
		{Path: "a/a.go", Mode: fs.FileMode(0o644)},
		{Path: "a/nested/go.mod", Mode: fs.FileMode(0o644)},
		{Path: "a/nested/nested.go", Mode: fs.FileMode(0o644)},
	}

	cs, err := ComputeFS(fsys, "a", "example.com/a", "v0.1.0", tracked)
	if err != nil {
		t.Fatalf("ComputeFS failed: %v", err)
	}
	if !strings.HasPrefix(cs.ZipHash, "h1:") || !strings.HasPrefix(cs.ModHash, "h1:") {
		t.Fatalf("unexpected checksums: %+v", cs)
	}

	// Verify nested submodule files do not affect module a’s zip hash.
	fsys["a/nested/nested.go"] = &fstest.MapFile{Data: []byte("package nested\n// edited\n")}
	cs2, err := ComputeFS(fsys, "a", "example.com/a", "v0.1.0", tracked)
	if err != nil {
		t.Fatalf("ComputeFS second call failed: %v", err)
	}
	if cs2.ZipHash != cs.ZipHash {
		t.Fatalf("nested submodule leaked into zip hash: %s != %s", cs2.ZipHash, cs.ZipHash)
	}

	tests := []struct {
		name          string
		initialMod    string
		initialSum    string
		wantModChange bool
		wantSumChange bool
		wantModSub    string
		wantSumSub    []string
		wantSumAbsent []string
	}{
		{
			name: "updates require and prunes old checksums",
			initialMod: "module example.com/b\n\ngo 1.27.0\n\nrequire (\n" +
				"\texample.com/a v0.0.1\n" +
				"\texample.com/other v1.0.0 // indirect\n" +
				")\n",
			initialSum: "example.com/a v0.0.1 h1:oldzip=\n" +
				"example.com/a v0.0.1/go.mod h1:oldmod=\n" +
				"example.com/other v1.0.0 h1:keepme=\n",
			wantModChange: true,
			wantSumChange: true,
			wantModSub:    "example.com/a v0.1.0",
			wantSumSub: []string{
				"example.com/a v0.1.0 " + cs.ZipHash,
				"example.com/a v0.1.0/go.mod " + cs.ModHash,
				"example.com/other v1.0.0 h1:keepme=",
			},
			wantSumAbsent: []string{"v0.0.1"},
		},
		{
			name: "creates go.sum when absent",
			initialMod: "module example.com/c\n\ngo 1.27.0\n\n" +
				"require example.com/a v0.0.1\n",
			wantModChange: true,
			wantSumChange: true,
			wantModSub:    "example.com/a v0.1.0",
			wantSumSub: []string{
				"example.com/a v0.1.0 " + cs.ZipHash,
				"example.com/a v0.1.0/go.mod " + cs.ModHash,
			},
		},
		{
			name: "no-op when module does not require updated dep",
			initialMod: "module example.com/d\n\ngo 1.27.0\n\n" +
				"require example.com/other v1.0.0\n",
			initialSum:    "example.com/other v1.0.0 h1:keepme=\n",
			wantModChange: false,
			wantSumChange: false,
			wantModSub:    "example.com/other v1.0.0",
			wantSumSub:    []string{"example.com/other v1.0.0 h1:keepme="},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := RewriteModule(
				"go.mod",
				[]byte(tc.initialMod),
				[]byte(tc.initialSum),
				map[string]Checksums{"example.com/a": cs},
				nil,
			)
			if err != nil {
				t.Fatalf("RewriteModule failed: %v", err)
			}
			if res.ModChanged != tc.wantModChange || res.SumChanged != tc.wantSumChange {
				t.Fatalf(
					"changed = (mod:%v, sum:%v), want (%v, %v)",
					res.ModChanged, res.SumChanged,
					tc.wantModChange, tc.wantSumChange,
				)
			}
			if !strings.Contains(string(res.GoMod), tc.wantModSub) {
				t.Fatalf("go.mod missing %q:\n%s", tc.wantModSub, res.GoMod)
			}
			sumStr := string(res.GoSum)
			for _, sub := range tc.wantSumSub {
				if !strings.Contains(sumStr, sub) {
					t.Fatalf("go.sum missing %q:\n%s", sub, sumStr)
				}
			}
			for _, sub := range tc.wantSumAbsent {
				if strings.Contains(sumStr, sub) {
					t.Fatalf("go.sum unexpectedly contains %q:\n%s", sub, sumStr)
				}
			}
		})
	}
}

func TestComputeFSMatchesCreateFromVCSWithRootLicense(t *testing.T) {
	vcstest.SkipIfShort(t)
	vcstest.RequireBinaries(t, "git")

	ar, err := txtar.ParseFile(filepath.Join("testdata", "repo.txtar"))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}

	dir := t.TempDir()
	tracked := make([]vcs.FileEntry, 0, len(ar.Files))
	for _, f := range ar.Files {
		dst := filepath.Join(dir, filepath.FromSlash(f.Name))
		vcstest.WriteFile(t, dst, string(f.Data))
		tracked = append(tracked, vcs.FileEntry{Path: f.Name, Mode: 0o644})
	}

	gitEnv := []string{
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	}
	vcstest.RunCmd(t, dir, gitEnv, "git", "init")
	vcstest.RunCmd(t, dir, gitEnv, "git", "add", ".")
	vcstest.AddGitSymlink(t, dir, gitEnv, "sub/link.go", "sub.go")
	tracked = append(tracked, vcs.FileEntry{Path: "sub/link.go", Mode: fs.ModeSymlink | 0o777})
	vcstest.RunCmd(t, dir, gitEnv, "git", "commit", "-m", "initial")

	for _, tc := range []struct {
		name    string
		subdir  string
		modPath string
		ver     string
	}{
		{name: "root", subdir: "", modPath: "example.com/root", ver: "v1.0.0"},
		{name: "v2", subdir: "v2", modPath: "example.com/root/v2", ver: "v2.0.0"},
		{name: "sub", subdir: "sub", modPath: "example.com/sub", ver: "v0.1.0"},
		{name: "own", subdir: "own", modPath: "example.com/own", ver: "v0.1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wantZip bytes.Buffer
			mv := module.Version{Path: tc.modPath, Version: tc.ver}
			if err := modzip.CreateFromVCS(&wantZip, mv, dir, "HEAD", tc.subdir); err != nil {
				t.Fatalf("CreateFromVCS: %v", err)
			}
			wantHash, err := hashZipBytes(wantZip.Bytes())
			if err != nil {
				t.Fatalf("hashZipBytes: %v", err)
			}

			modDir := tc.subdir
			if modDir == "" {
				modDir = "."
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatalf("OpenRoot: %v", err)
			}
			defer func() { _ = root.Close() }()

			got, err := ComputeFS(root.FS(), modDir, tc.modPath, tc.ver, tracked)
			if err != nil {
				t.Fatalf("ComputeFS: %v", err)
			}
			if got.ZipHash != wantHash {
				t.Fatalf("ZipHash = %s, want %s", got.ZipHash, wantHash)
			}
		})
	}
}

func TestRewriteModuleSortsGoSumBySemver(t *testing.T) {
	initialMod := "module example.com/b\n\ngo 1.27.0\n\nrequire example.com/a v0.0.1\n"
	initialSum := strings.Join([]string{
		"example.com/a v0.0.1 h1:oldzip=",
		"example.com/a v0.0.1/go.mod h1:oldmod=",
		"github.com/stretchr/testify v1.12.1 h1:zip12=",
		"github.com/stretchr/testify v1.12.1/go.mod h1:mod12=",
		"github.com/stretchr/testify v1.3.0/go.mod h1:mod3=",
		"github.com/stretchr/testify v1.7.0/go.mod h1:mod7=",
		"",
	}, "\n")

	res, err := RewriteModule(
		"go.mod",
		[]byte(initialMod),
		[]byte(initialSum),
		map[string]Checksums{
			"example.com/a": {
				Module:  "example.com/a",
				Version: "v0.1.0",
				ZipHash: "h1:newzip=",
				ModHash: "h1:newmod=",
			},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("RewriteModule: %v", err)
	}

	wantSum := strings.Join([]string{
		"example.com/a v0.1.0 h1:newzip=",
		"example.com/a v0.1.0/go.mod h1:newmod=",
		"github.com/stretchr/testify v1.3.0/go.mod h1:mod3=",
		"github.com/stretchr/testify v1.7.0/go.mod h1:mod7=",
		"github.com/stretchr/testify v1.12.1 h1:zip12=",
		"github.com/stretchr/testify v1.12.1/go.mod h1:mod12=",
		"",
	}, "\n")
	if string(res.GoSum) != wantSum {
		t.Fatalf("go.sum mismatch:\ngot:\n%s\nwant:\n%s", res.GoSum, wantSum)
	}
}

func TestRewriteModuleTransitiveGoSum(t *testing.T) {
	directCS := Checksums{
		Module:  "example.com/process",
		Version: "v0.0.30",
		ZipHash: "h1:proc30zip=",
		ModHash: "h1:proc30mod=",
	}
	transCS := Checksums{
		Module:  "example.com/netchan",
		Version: "v0.0.30",
		ZipHash: "h1:net30zip=",
		ModHash: "h1:net30mod=",
	}

	baseMod := "module example.com/app\n\ngo 1.27.0\n\nrequire example.com/process v0.0.29\n"

	tests := []struct {
		name          string
		initialMod    string
		initialSum    string
		wantModChange bool
		wantSumChange bool
		wantSum       string
	}{
		{
			name:       "updates transitive zip and go.mod entries",
			initialMod: baseMod,
			initialSum: strings.Join([]string{
				"example.com/netchan v0.0.29 h1:net29zip=",
				"example.com/netchan v0.0.29/go.mod h1:net29mod=",
				"example.com/process v0.0.29 h1:proc29zip=",
				"example.com/process v0.0.29/go.mod h1:proc29mod=",
				"",
			}, "\n"),
			wantModChange: true,
			wantSumChange: true,
			wantSum: strings.Join([]string{
				"example.com/netchan v0.0.30 h1:net30zip=",
				"example.com/netchan v0.0.30/go.mod h1:net30mod=",
				"example.com/process v0.0.30 h1:proc30zip=",
				"example.com/process v0.0.30/go.mod h1:proc30mod=",
				"",
			}, "\n"),
		},
		{
			name:       "preserves mod-only transitive entry without adding zip",
			initialMod: baseMod,
			initialSum: strings.Join([]string{
				"example.com/netchan v0.0.29/go.mod h1:net29mod=",
				"example.com/process v0.0.29 h1:proc29zip=",
				"example.com/process v0.0.29/go.mod h1:proc29mod=",
				"",
			}, "\n"),
			wantModChange: true,
			wantSumChange: true,
			wantSum: strings.Join([]string{
				"example.com/netchan v0.0.30/go.mod h1:net30mod=",
				"example.com/process v0.0.30 h1:proc30zip=",
				"example.com/process v0.0.30/go.mod h1:proc30mod=",
				"",
			}, "\n"),
		},
		{
			name:       "does not insert absent transitive module",
			initialMod: baseMod,
			initialSum: strings.Join([]string{
				"example.com/process v0.0.29 h1:proc29zip=",
				"example.com/process v0.0.29/go.mod h1:proc29mod=",
				"",
			}, "\n"),
			wantModChange: true,
			wantSumChange: true,
			wantSum: strings.Join([]string{
				"example.com/process v0.0.30 h1:proc30zip=",
				"example.com/process v0.0.30/go.mod h1:proc30mod=",
				"",
			}, "\n"),
		},
		{
			name:       "updates only highest existing transitive version",
			initialMod: baseMod,
			initialSum: strings.Join([]string{
				"example.com/netchan v0.0.25/go.mod h1:net25mod=",
				"example.com/netchan v0.0.29 h1:net29zip=",
				"example.com/netchan v0.0.29/go.mod h1:net29mod=",
				"example.com/process v0.0.29 h1:proc29zip=",
				"example.com/process v0.0.29/go.mod h1:proc29mod=",
				"",
			}, "\n"),
			wantModChange: true,
			wantSumChange: true,
			wantSum: strings.Join([]string{
				"example.com/netchan v0.0.25/go.mod h1:net25mod=",
				"example.com/netchan v0.0.30 h1:net30zip=",
				"example.com/netchan v0.0.30/go.mod h1:net30mod=",
				"example.com/process v0.0.30 h1:proc30zip=",
				"example.com/process v0.0.30/go.mod h1:proc30mod=",
				"",
			}, "\n"),
		},
		{
			name:       "skips locally replaced transitive module",
			initialMod: baseMod + "\nreplace example.com/netchan => ../netchan\n",
			initialSum: strings.Join([]string{
				"example.com/netchan v0.0.29 h1:net29zip=",
				"example.com/netchan v0.0.29/go.mod h1:net29mod=",
				"example.com/process v0.0.29 h1:proc29zip=",
				"example.com/process v0.0.29/go.mod h1:proc29mod=",
				"",
			}, "\n"),
			wantModChange: true,
			wantSumChange: true,
			wantSum: strings.Join([]string{
				"example.com/netchan v0.0.29 h1:net29zip=",
				"example.com/netchan v0.0.29/go.mod h1:net29mod=",
				"example.com/process v0.0.30 h1:proc30zip=",
				"example.com/process v0.0.30/go.mod h1:proc30mod=",
				"",
			}, "\n"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := RewriteModule(
				"go.mod",
				[]byte(tc.initialMod),
				[]byte(tc.initialSum),
				map[string]Checksums{"example.com/process": directCS},
				map[string]Checksums{"example.com/netchan": transCS},
			)
			if err != nil {
				t.Fatalf("RewriteModule: %v", err)
			}
			if res.ModChanged != tc.wantModChange || res.SumChanged != tc.wantSumChange {
				t.Fatalf("changed = (mod:%v, sum:%v), want (%v, %v)", res.ModChanged, res.SumChanged, tc.wantModChange, tc.wantSumChange)
			}
			if string(res.GoSum) != tc.wantSum {
				t.Fatalf("go.sum mismatch:\ngot:\n%s\nwant:\n%s", res.GoSum, tc.wantSum)
			}
		})
	}
}
