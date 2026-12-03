package tests

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/fossilvcs"
	"go.pact.im/x/goship/internal/vcs/gitvcs"
	"go.pact.im/x/goship/internal/vcs/hgvcs"
	"go.pact.im/x/goship/internal/vcs/jjvcs"
)

type vcsHarness struct {
	name   string
	binary string
	setup  func(t *testing.T) (v vcs.VCS, editB func(t *testing.T))
}

func allHarnesses() []vcsHarness {
	return []vcsHarness{
		gitHarness(),
		hgHarness(),
		fossilHarness(),
		jjHarness(),
	}
}

func seedWorkspace(t *testing.T, dstDir string) {
	t.Helper()
	srcRoot := filepath.Join("testdata", "workspace")
	err := filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		rel = strings.TrimSuffix(rel, ".txt")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		writeFile(t, filepath.Join(dstDir, rel), string(data))
		return nil
	})
	if err != nil {
		t.Fatalf("copy testdata/workspace: %v", err)
	}
}

func gitHarness() vcsHarness {
	return vcsHarness{
		name:   "git",
		binary: "git",
		setup: func(t *testing.T) (vcs.VCS, func(*testing.T)) {
			dir := t.TempDir()
			runCmd(t, dir, nil, "git", "init", "-b", "main")
			runCmd(t, dir, nil, "git", "config", "user.name", "Test User")
			runCmd(t, dir, nil, "git", "config", "user.email", "test@example.com")
			runCmd(t, dir, nil, "git", "config", "commit.gpgsign", "false")
			runCmd(t, dir, nil, "git", "config", "tag.gpgsign", "false")
			seedWorkspace(t, dir)
			runCmd(t, dir, nil, "git", "add", ".")
			runCmd(t, dir, nil, "git", "commit", "-m", "initial commit")

			v, err := gitvcs.Open(context.Background(), dir, gitvcs.Config{})
			if err != nil {
				t.Fatalf("gitvcs.Open: %v", err)
			}
			editB := func(t *testing.T) {
				writeFile(t, filepath.Join(dir, "b", "b.go"), "package b\n\nconst V = 2\n")
				runCmd(t, dir, nil, "git", "add", "b/b.go")
				runCmd(t, dir, nil, "git", "commit", "-m", "update b")
			}
			return v, editB
		},
	}
}

func hgHarness() vcsHarness {
	hgEnv := []string{"HGPLAIN=1"}
	return vcsHarness{
		name:   "hg",
		binary: "hg",
		setup: func(t *testing.T) (vcs.VCS, func(*testing.T)) {
			dir := t.TempDir()
			runCmd(t, dir, hgEnv, "hg", "init")
			writeFile(t, filepath.Join(dir, ".hg", "hgrc"), "[ui]\nusername = Test User <test@example.com>\n")
			seedWorkspace(t, dir)
			runCmd(t, dir, hgEnv, "hg", "add")
			runCmd(t, dir, hgEnv, "hg", "commit", "-m", "initial commit")

			v, err := hgvcs.Open(context.Background(), dir, hgvcs.Config{})
			if err != nil {
				t.Fatalf("hgvcs.Open: %v", err)
			}
			editB := func(t *testing.T) {
				writeFile(t, filepath.Join(dir, "b", "b.go"), "package b\n\nconst V = 2\n")
				runCmd(t, dir, hgEnv, "hg", "commit", "-m", "update b", "b/b.go")
			}
			return v, editB
		},
	}
}

func fossilHarness() vcsHarness {
	return vcsHarness{
		name:   "fossil",
		binary: "fossil",
		setup: func(t *testing.T) (vcs.VCS, func(*testing.T)) {
			base := t.TempDir()
			repoDB := filepath.Join(base, "repo.fossil")
			dir := filepath.Join(base, "work")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			runCmd(t, base, nil, "fossil", "init", "--admin-user", "tester", repoDB)
			runCmd(t, dir, nil, "fossil", "open", repoDB)
			runCmd(t, dir, nil, "fossil", "user", "default", "tester")
			seedWorkspace(t, dir)
			runCmd(t, dir, nil, "fossil", "add", ".")
			runCmd(t, dir, nil, "fossil", "commit", "--no-warnings", "-m", "initial commit")

			v, err := fossilvcs.Open(context.Background(), dir, fossilvcs.Config{})
			if err != nil {
				t.Fatalf("fossilvcs.Open: %v", err)
			}
			editB := func(t *testing.T) {
				runCmd(t, dir, nil, "fossil", "update")
				writeFile(t, filepath.Join(dir, "b", "b.go"), "package b\n\nconst V = 2\n")
				runCmd(t, dir, nil, "fossil", "commit", "--no-warnings", "--hash", "--nosync", "-m", "update b", "b/b.go")
			}
			return v, editB
		},
	}
}

func jjHarness() vcsHarness {
	return vcsHarness{
		name:   "jj",
		binary: "jj",
		setup: func(t *testing.T) (vcs.VCS, func(*testing.T)) {
			dir := t.TempDir()
			runCmd(t, dir, nil, "jj", "git", "init", "--colocate")
			runCmd(t, dir, nil, "jj", "config", "set", "--repo", "user.name", "Test User")
			runCmd(t, dir, nil, "jj", "config", "set", "--repo", "user.email", "test@example.com")
			runCmd(t, dir, nil, "git", "config", "user.name", "Test User")
			runCmd(t, dir, nil, "git", "config", "user.email", "test@example.com")
			seedWorkspace(t, dir)
			runCmd(t, dir, nil, "jj", "commit", "-m", "initial commit")
			runCmd(t, dir, nil, "jj", "bookmark", "create", "main", "-r", "@-")
			runCmd(t, dir, nil, "jj", "edit", "main")

			v, err := jjvcs.Open(context.Background(), dir, jjvcs.Config{})
			if err != nil {
				t.Fatalf("jjvcs.Open: %v", err)
			}
			editB := func(t *testing.T) {
				runCmd(t, dir, nil, "jj", "new", "main")
				writeFile(t, filepath.Join(dir, "b", "b.go"), "package b\n\nconst V = 2\n")
				runCmd(t, dir, nil, "jj", "commit", "-m", "update b")
				runCmd(t, dir, nil, "jj", "bookmark", "set", "main", "-r", "@-")
				runCmd(t, dir, nil, "jj", "edit", "main")
			}
			return v, editB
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
