// Package vcstest provides reusable VCS test harnesses, embedded txtar
// fixtures, and the shared VCS contract test suite.
package vcstest

import (
	"embed"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/txtar"

	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/fossilvcs"
	"go.pact.im/x/goship/internal/vcs/gitvcs"
	"go.pact.im/x/goship/internal/vcs/hgvcs"
	"go.pact.im/x/goship/internal/vcs/jjvcs"
	"go.pact.im/x/goship/internal/vcs/memvcs"
)

//go:embed testdata/*.txtar
var testdataFS embed.FS

// Fixture holds an initialized VCS repository for testing.
type Fixture struct {
	VCS          vcs.VCS
	Dir          string
	CommitFile   func(t *testing.T, relPath, content string)
	CreateBranch func(t *testing.T, name string)
}

// Harness describes a VCS backend test harness.
type Harness struct {
	Name     string
	Binaries []string // external binaries required in PATH; empty for in-memory backends
	Setup    func(t *testing.T, fixture string) Fixture
}

// RealHarnesses returns harnesses for all real subprocess VCS backends.
func RealHarnesses() []Harness {
	return []Harness{
		GitHarness(),
		HgHarness(),
		FossilHarness(),
		JJHarness(),
	}
}

// SkipIfShort skips slow subprocess VCS tests when -short is passed.
func SkipIfShort(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping VCS subprocess test in -short mode")
	}
}

// RequireBinaries skips the test if any required binary is not found in PATH.
func RequireBinaries(t *testing.T, binaries ...string) {
	t.Helper()
	for _, bin := range binaries {
		if bin == "" {
			continue
		}
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s binary not found in PATH: %v", bin, err)
		}
	}
}

// ParseFixture parses an embedded txtar fixture by filename (e.g. "workspace.txtar").
func ParseFixture(t *testing.T, name string) *txtar.Archive {
	t.Helper()
	data, err := testdataFS.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read embedded fixture %q: %v", name, err)
	}
	return txtar.Parse(data)
}

// SeedFixture writes all files from an embedded txtar fixture into dstDir.
func SeedFixture(t *testing.T, name, dstDir string) {
	t.Helper()
	ar := ParseFixture(t, name)
	for _, f := range ar.Files {
		WriteFile(t, filepath.Join(dstDir, filepath.FromSlash(f.Name)), string(f.Data))
	}
}

// MemHarness returns a harness backed by memvcs.
func MemHarness() Harness {
	return Harness{
		Name: "mem",
		Setup: func(t *testing.T, fixture string) Fixture {
			t.Helper()
			ar := ParseFixture(t, fixture)
			files := make(map[string][]byte, len(ar.Files))
			for _, f := range ar.Files {
				files[f.Name] = f.Data
			}
			repo := memvcs.New(files)
			return Fixture{
				VCS: repo,
				CommitFile: func(_ *testing.T, relPath, content string) {
					repo.CommitFiles("update "+relPath, map[string][]byte{relPath: []byte(content)})
				},
			}
		},
	}
}

// GitHarness returns a harness backed by gitvcs.
func GitHarness() Harness {
	return Harness{
		Name:     "git",
		Binaries: []string{"git"},
		Setup: func(t *testing.T, fixture string) Fixture {
			t.Helper()
			dir := t.TempDir()
			RunCmd(t, dir, nil, "git", "init", "-b", "main")
			RunCmd(t, dir, nil, "git", "config", "user.name", "Test User")
			RunCmd(t, dir, nil, "git", "config", "user.email", "test@example.com")
			RunCmd(t, dir, nil, "git", "config", "commit.gpgsign", "false")
			RunCmd(t, dir, nil, "git", "config", "tag.gpgsign", "false")
			SeedFixture(t, fixture, dir)
			RunCmd(t, dir, nil, "git", "add", ".")
			RunCmd(t, dir, nil, "git", "commit", "-m", "initial commit")

			v, err := gitvcs.Open(t.Context(), dir, gitvcs.Config{})
			if err != nil {
				t.Fatalf("gitvcs.Open: %v", err)
			}
			return Fixture{
				VCS: v,
				Dir: dir,
				CommitFile: func(t *testing.T, relPath, content string) {
					t.Helper()
					WriteFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
					RunCmd(t, dir, nil, "git", "add", relPath)
					RunCmd(t, dir, nil, "git", "commit", "-m", "update "+relPath)
				},
				CreateBranch: func(t *testing.T, name string) {
					t.Helper()
					RunCmd(t, dir, nil, "git", "branch", name)
				},
			}
		},
	}
}

// HgHarness returns a harness backed by hgvcs.
func HgHarness() Harness {
	hgEnv := []string{"HGPLAIN=1"}
	return Harness{
		Name:     "hg",
		Binaries: []string{"hg"},
		Setup: func(t *testing.T, fixture string) Fixture {
			t.Helper()
			dir := t.TempDir()
			RunCmd(t, dir, hgEnv, "hg", "init")
			hgrc := "[ui]\nusername = Test User <test@example.com>\n"
			WriteFile(t, filepath.Join(dir, ".hg", "hgrc"), hgrc)
			SeedFixture(t, fixture, dir)
			RunCmd(t, dir, hgEnv, "hg", "add")
			RunCmd(t, dir, hgEnv, "hg", "commit", "-m", "initial commit")

			v, err := hgvcs.Open(t.Context(), dir, hgvcs.Config{})
			if err != nil {
				t.Fatalf("hgvcs.Open: %v", err)
			}
			return Fixture{
				VCS: v,
				Dir: dir,
				CommitFile: func(t *testing.T, relPath, content string) {
					t.Helper()
					WriteFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
					RunCmd(t, dir, hgEnv, "hg", "commit", "-m", "update "+relPath, relPath)
				},
			}
		},
	}
}

// FossilHarness returns a harness backed by fossilvcs.
func FossilHarness() Harness {
	return Harness{
		Name:     "fossil",
		Binaries: []string{"fossil"},
		Setup: func(t *testing.T, fixture string) Fixture {
			t.Helper()
			base := t.TempDir()
			repoDB := filepath.Join(base, "repo.fossil")
			dir := filepath.Join(base, "work")
			if err := os.MkdirAll(dir, vcs.DirPerm); err != nil {
				t.Fatal(err)
			}
			RunCmd(t, base, nil, "fossil", "init", "--admin-user", "tester", repoDB)
			RunCmd(t, dir, nil, "fossil", "open", repoDB)
			RunCmd(t, dir, nil, "fossil", "user", "default", "tester")
			SeedFixture(t, fixture, dir)
			RunCmd(t, dir, nil, "fossil", "add", ".")
			RunCmd(t, dir, nil, "fossil", "commit", "--no-warnings", "-m", "initial commit")

			v, err := fossilvcs.Open(t.Context(), dir, fossilvcs.Config{})
			if err != nil {
				t.Fatalf("fossilvcs.Open: %v", err)
			}
			return Fixture{
				VCS: v,
				Dir: dir,
				CommitFile: func(t *testing.T, relPath, content string) {
					t.Helper()
					RunCmd(t, dir, nil, "fossil", "update")
					WriteFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
					RunCmd(t, dir, nil,
						"fossil", "commit",
						"--no-warnings", "--hash", "--nosync",
						"-m", "update "+relPath, relPath,
					)
				},
			}
		},
	}
}

// JJHarness returns a harness backed by jjvcs.
func JJHarness() Harness {
	return Harness{
		Name:     "jj",
		Binaries: []string{"jj", "git"},
		Setup: func(t *testing.T, fixture string) Fixture {
			t.Helper()
			dir := t.TempDir()
			RunCmd(t, dir, nil, "jj", "git", "init", "--colocate")
			RunCmd(t, dir, nil, "jj", "config", "set", "--repo", "user.name", "Test User")
			RunCmd(t, dir, nil, "jj", "config", "set", "--repo", "user.email", "test@example.com")
			RunCmd(t, dir, nil, "git", "config", "user.name", "Test User")
			RunCmd(t, dir, nil, "git", "config", "user.email", "test@example.com")
			SeedFixture(t, fixture, dir)
			RunCmd(t, dir, nil, "jj", "commit", "-m", "initial commit")
			RunCmd(t, dir, nil, "jj", "bookmark", "create", "main", "-r", "@-")
			RunCmd(t, dir, nil, "jj", "edit", "main")

			v, err := jjvcs.Open(t.Context(), dir, jjvcs.Config{})
			if err != nil {
				t.Fatalf("jjvcs.Open: %v", err)
			}
			return Fixture{
				VCS: v,
				Dir: dir,
				CommitFile: func(t *testing.T, relPath, content string) {
					t.Helper()
					RunCmd(t, dir, nil, "jj", "new", "main")
					WriteFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
					RunCmd(t, dir, nil, "jj", "commit", "-m", "update "+relPath)
					RunCmd(t, dir, nil, "jj", "bookmark", "set", "main", "-r", "@-")
					RunCmd(t, dir, nil, "jj", "edit", "main")
				},
				CreateBranch: func(t *testing.T, name string) {
					t.Helper()
					RunCmd(t, dir, nil, "jj", "bookmark", "create", name, "-r", "main")
				},
			}
		},
	}
}

// TestContract runs the shared vcs.VCS contract suite against h.
func TestContract(t *testing.T, h Harness) {
	t.Helper()
	if len(h.Binaries) > 0 {
		SkipIfShort(t)
		RequireBinaries(t, h.Binaries...)
	}

	ctx := t.Context()
	fx := h.Setup(t, "workspace.txtar")
	v := fx.VCS

	if v.Name() != h.Name {
		t.Fatalf("Name() = %q, want %q", v.Name(), h.Name)
	}

	rev, err := v.ResolveRev(ctx, "")
	if err != nil {
		t.Fatalf("ResolveRev: %v", err)
	}
	if rev.ID == "" {
		t.Fatal("ResolveRev returned empty ID")
	}

	entries, err := v.ListFiles(ctx, rev.ID, "a")
	if err != nil {
		t.Fatalf("ListFiles: %v", err)
	}
	if !slices.ContainsFunc(entries, func(e vcs.FileEntry) bool { return e.Path == "a/go.mod" }) {
		t.Fatalf("ListFiles(a) missing a/go.mod: %+v", entries)
	}

	data, err := v.ReadFile(ctx, rev.ID, "a/go.mod")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !strings.Contains(string(data), "module example.com/a") {
		t.Fatalf("unexpected a/go.mod: %s", data)
	}

	if exp, ok := v.(vcs.Exporter); ok {
		exportDir := t.TempDir()
		if err := exp.Export(ctx, rev.ID, exportDir); err != nil {
			t.Fatalf("Export: %v", err)
		}
		if _, err := os.Stat(filepath.Join(exportDir, "a", "go.mod")); err != nil {
			t.Fatalf("exported a/go.mod missing: %v", err)
		}
	}

	// Verify session abort (Close without Publish) does not leak tags.
	sess, err := v.Begin(ctx, rev)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := sess.WriteFile("a/extra.txt", []byte("aborted\n")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := sess.Tag(ctx, "aborted/v0.0.1", vcs.TagOptions{Message: "aborted"}); err != nil {
		t.Fatalf("Tag: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	tags, err := v.Tags(ctx)
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}
	if slices.Contains(tags, "aborted/v0.0.1") {
		t.Fatalf("aborted tag leaked into repo: %v", tags)
	}

	// Verify ChangedFiles detects edits scoped to a subdirectory.
	fx.CommitFile(t, "b/b.go", "package b\n\nconst V = 2\n")
	rev2, err := v.ResolveRev(ctx, "")
	if err != nil {
		t.Fatalf("ResolveRev after edit: %v", err)
	}
	changedA, err := v.ChangedFiles(ctx, rev.ID, rev2.ID, "a")
	if err != nil {
		t.Fatalf("ChangedFiles(a): %v", err)
	}
	if len(changedA) != 0 {
		t.Fatalf("ChangedFiles(a) = %v, want empty", changedA)
	}
	changedB, err := v.ChangedFiles(ctx, rev.ID, rev2.ID, "b")
	if err != nil {
		t.Fatalf("ChangedFiles(b): %v", err)
	}
	if !slices.Contains(changedB, "b/b.go") {
		t.Fatalf("ChangedFiles(b) = %v, want b/b.go", changedB)
	}
}

// RunCmd executes name with args inside dir and fails t on error.
func RunCmd(t *testing.T, dir string, extraEnv []string, name string, args ...string) {
	t.Helper()
	_ = RunCmdOutput(t, dir, extraEnv, name, args...)
}

// RunCmdOutput executes name with args inside dir, returning trimmed combined
// output and failing t on error.
func RunCmdOutput(t *testing.T, dir string, extraEnv []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// AddGitSymlink stages a tracked Git symlink (mode 120000) directly in the
// index without requiring OS symlink privileges on Windows.
func AddGitSymlink(t *testing.T, dir string, extraEnv []string, relPath, target string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", "hash-object", "-w", "--stdin")
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.Stdin = strings.NewReader(target)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git hash-object: %v", err)
	}
	cacheInfo := "120000," + strings.TrimSpace(string(out)) + "," + relPath
	RunCmd(t, dir, extraEnv, "git", "update-index", "--add", "--cacheinfo", cacheInfo)
}

// WriteFile writes content to p, creating parent directories as needed.
func WriteFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), vcs.DirPerm); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), vcs.FilePerm); err != nil {
		t.Fatal(err)
	}
}
