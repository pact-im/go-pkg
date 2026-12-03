package tests

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/tools/txtar"

	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/fossilvcs"
	"go.pact.im/x/goship/internal/vcs/gitvcs"
	"go.pact.im/x/goship/internal/vcs/hgvcs"
	"go.pact.im/x/goship/internal/vcs/jjvcs"
)

type vcsHarness struct {
	name   string
	binary string
	setup  func(t *testing.T, fixture string) (v vcs.VCS, commitFile func(t *testing.T, relPath, content string))
}

func allHarnesses() []vcsHarness {
	return []vcsHarness{
		gitHarness(),
		hgHarness(),
		fossilHarness(),
		jjHarness(),
	}
}

func seedFixture(t *testing.T, fixture, dstDir string) {
	t.Helper()
	ar, err := txtar.ParseFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatalf("parse testdata/%s: %v", fixture, err)
	}
	for _, f := range ar.Files {
		writeFile(t, filepath.Join(dstDir, filepath.FromSlash(f.Name)), string(f.Data))
	}
}

func gitHarness() vcsHarness {
	return vcsHarness{
		name:   "git",
		binary: "git",
		setup: func(t *testing.T, fixture string) (vcs.VCS, func(*testing.T, string, string)) {
			dir := t.TempDir()
			runCmd(t, dir, nil, "git", "init", "-b", "main")
			runCmd(t, dir, nil, "git", "config", "user.name", "Test User")
			runCmd(t, dir, nil, "git", "config", "user.email", "test@example.com")
			runCmd(t, dir, nil, "git", "config", "commit.gpgsign", "false")
			runCmd(t, dir, nil, "git", "config", "tag.gpgsign", "false")
			seedFixture(t, fixture, dir)
			runCmd(t, dir, nil, "git", "add", ".")
			runCmd(t, dir, nil, "git", "commit", "-m", "initial commit")

			v, err := gitvcs.Open(context.Background(), dir, gitvcs.Config{})
			if err != nil {
				t.Fatalf("gitvcs.Open: %v", err)
			}
			commitFile := func(t *testing.T, relPath, content string) {
				writeFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
				runCmd(t, dir, nil, "git", "add", relPath)
				runCmd(t, dir, nil, "git", "commit", "-m", "update "+relPath)
			}
			return v, commitFile
		},
	}
}

func hgHarness() vcsHarness {
	hgEnv := []string{"HGPLAIN=1"}
	return vcsHarness{
		name:   "hg",
		binary: "hg",
		setup: func(t *testing.T, fixture string) (vcs.VCS, func(*testing.T, string, string)) {
			dir := t.TempDir()
			runCmd(t, dir, hgEnv, "hg", "init")
			writeFile(t, filepath.Join(dir, ".hg", "hgrc"), "[ui]\nusername = Test User <test@example.com>\n")
			seedFixture(t, fixture, dir)
			runCmd(t, dir, hgEnv, "hg", "add")
			runCmd(t, dir, hgEnv, "hg", "commit", "-m", "initial commit")

			v, err := hgvcs.Open(context.Background(), dir, hgvcs.Config{})
			if err != nil {
				t.Fatalf("hgvcs.Open: %v", err)
			}
			commitFile := func(t *testing.T, relPath, content string) {
				writeFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
				runCmd(t, dir, hgEnv, "hg", "commit", "-m", "update "+relPath, relPath)
			}
			return v, commitFile
		},
	}
}

func fossilHarness() vcsHarness {
	return vcsHarness{
		name:   "fossil",
		binary: "fossil",
		setup: func(t *testing.T, fixture string) (vcs.VCS, func(*testing.T, string, string)) {
			base := t.TempDir()
			repoDB := filepath.Join(base, "repo.fossil")
			dir := filepath.Join(base, "work")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			runCmd(t, base, nil, "fossil", "init", "--admin-user", "tester", repoDB)
			runCmd(t, dir, nil, "fossil", "open", repoDB)
			runCmd(t, dir, nil, "fossil", "user", "default", "tester")
			seedFixture(t, fixture, dir)
			runCmd(t, dir, nil, "fossil", "add", ".")
			runCmd(t, dir, nil, "fossil", "commit", "--no-warnings", "-m", "initial commit")

			v, err := fossilvcs.Open(context.Background(), dir, fossilvcs.Config{})
			if err != nil {
				t.Fatalf("fossilvcs.Open: %v", err)
			}
			commitFile := func(t *testing.T, relPath, content string) {
				runCmd(t, dir, nil, "fossil", "update")
				writeFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
				runCmd(t, dir, nil, "fossil", "commit", "--no-warnings", "--hash", "--nosync", "-m", "update "+relPath, relPath)
			}
			return v, commitFile
		},
	}
}

func jjHarness() vcsHarness {
	return vcsHarness{
		name:   "jj",
		binary: "jj",
		setup: func(t *testing.T, fixture string) (vcs.VCS, func(*testing.T, string, string)) {
			dir := t.TempDir()
			runCmd(t, dir, nil, "jj", "git", "init", "--colocate")
			runCmd(t, dir, nil, "jj", "config", "set", "--repo", "user.name", "Test User")
			runCmd(t, dir, nil, "jj", "config", "set", "--repo", "user.email", "test@example.com")
			runCmd(t, dir, nil, "git", "config", "user.name", "Test User")
			runCmd(t, dir, nil, "git", "config", "user.email", "test@example.com")
			seedFixture(t, fixture, dir)
			runCmd(t, dir, nil, "jj", "commit", "-m", "initial commit")
			runCmd(t, dir, nil, "jj", "bookmark", "create", "main", "-r", "@-")
			runCmd(t, dir, nil, "jj", "edit", "main")

			v, err := jjvcs.Open(context.Background(), dir, jjvcs.Config{})
			if err != nil {
				t.Fatalf("jjvcs.Open: %v", err)
			}
			commitFile := func(t *testing.T, relPath, content string) {
				runCmd(t, dir, nil, "jj", "new", "main")
				writeFile(t, filepath.Join(dir, filepath.FromSlash(relPath)), content)
				runCmd(t, dir, nil, "jj", "commit", "-m", "update "+relPath)
				runCmd(t, dir, nil, "jj", "bookmark", "set", "main", "-r", "@-")
				runCmd(t, dir, nil, "jj", "edit", "main")
			}
			return v, commitFile
		},
	}
}

func runCmd(t *testing.T, dir string, extraEnv []string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v failed: %v\n%s", name, args, err, out)
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
