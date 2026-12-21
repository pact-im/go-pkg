package cli

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/ui"
)

type cliFakeRunner struct {
	onTidy func(moduleDir string) error
	onSync func(dir, workFile string) error
}

func (f *cliFakeRunner) QueryUpgrades(context.Context, string, string, []string) ([]toolchain.ModuleInfo, error) {
	return nil, nil
}

func (f *cliFakeRunner) ListModules(context.Context, string, string) ([]toolchain.ModuleInfo, error) {
	return []toolchain.ModuleInfo{{Path: "example.com/a", Main: true}}, nil
}

func (f *cliFakeRunner) ListReachablePackages(context.Context, string, string, []string) ([]toolchain.PackageRef, error) {
	return nil, nil
}

func (f *cliFakeRunner) ModTidy(_ context.Context, moduleDir string) error {
	if f.onTidy != nil {
		return f.onTidy(moduleDir)
	}
	return nil
}

func (f *cliFakeRunner) WorkSync(_ context.Context, dir, workFile string) error {
	if f.onSync != nil {
		return f.onSync(dir, workFile)
	}
	return nil
}

func (f *cliFakeRunner) RunTests(context.Context, string, string, toolchain.TestOptions) (*toolchain.TestOutput, error) {
	return &toolchain.TestOutput{}, nil
}

func TestCLIHelpAndErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer

	// No args -> usage on stderr and exit 2.
	err := Run(t.Context(), nil, &stdout, &stderr)
	exitErr, ok := errors.AsType[ExitError](err)
	if !ok || exitErr.Code != 2 || !strings.Contains(stderr.String(), "Usage:") {
		t.Fatalf("Run(nil) = %v, stderr=%q", err, stderr.String())
	}

	// Unknown command -> exit 2.
	stdout.Reset()
	stderr.Reset()
	err = Run(t.Context(), []string{"bogus"}, &stdout, &stderr)
	if exitErr, ok := errors.AsType[ExitError](err); !ok || exitErr.Code != 2 {
		t.Fatalf("Run(bogus) = %v", err)
	}

	// Help commands succeed with exit 0 on stdout.
	for _, args := range [][]string{
		{"help"},
		{"help", "plan"},
		{"help", "run"},
		{"help", "sync"},
		{"plan", "-h"},
	} {
		stdout.Reset()
		stderr.Reset()
		if err := Run(t.Context(), args, &stdout, &stderr); err != nil {
			t.Fatalf("Run(%v) error = %v", args, err)
		}
		if !strings.Contains(stdout.String(), "Usage:") {
			t.Fatalf("Run(%v) stdout missing Usage:\n%s", args, stdout.String())
		}
	}
}

func TestCLISyncCheckAndOscillation(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.work"), "go 1.27.0\n\nuse ./a\n")
	origMod := "module example.com/a\n\ngo 1.27.0\n"
	writeFile(t, filepath.Join(root, "a", "go.mod"), origMod)

	// 1. Clean sync -check exits 0 and emits valid JSON.
	var stdout, stderr bytes.Buffer
	err := runWith(t.Context(), []string{"sync", "-C", root, "-check", "-format=json"}, &stdout, &stderr, &cliFakeRunner{}, []string{"GOWORK=" + filepath.Join(root, "go.work")})
	if err != nil {
		t.Fatalf("sync -check clean error = %v", err)
	}
	var rep ui.SyncReport
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal sync JSON: %v", err)
	}
	if !rep.Clean || !rep.Check {
		t.Fatalf("unexpected clean sync report: %+v", rep)
	}

	// 2. Dirty sync -check exits 1 WITHOUT modifying real disk!
	stdout.Reset()
	stderr.Reset()
	dirtyRunner := &cliFakeRunner{
		onTidy: func(moduleDir string) error {
			return os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(origMod+"\n// tidied\n"), 0o644)
		},
	}
	err = runWith(t.Context(), []string{"sync", "-C", root, "-check", "-color=never"}, &stdout, &stderr, dirtyRunner, []string{"GOWORK=" + filepath.Join(root, "go.work")})
	if exitErr, ok := errors.AsType[ExitError](err); !ok || exitErr.Code != 1 {
		t.Fatalf("dirty sync -check = %v, want ExitError{Code:1}", err)
	}
	if !strings.Contains(stdout.String(), "out of sync") {
		t.Fatalf("expected 'out of sync' in stdout:\n%s", stdout.String())
	}
	gotDisk, _ := os.ReadFile(filepath.Join(root, "a", "go.mod"))
	if string(gotDisk) != origMod {
		t.Fatalf("sync -check mutated real go.mod on disk!")
	}

	// 3. Oscillation renders exact diff to stderr and exits 1 without touching disk.
	stdout.Reset()
	stderr.Reset()
	oscRunner := &cliFakeRunner{
		onSync: func(dir, _ string) error {
			return os.WriteFile(filepath.Join(dir, "a", "go.mod"), []byte(origMod+"require example.com/osc v1.0.0\n"), 0o644)
		},
		onTidy: func(moduleDir string) error {
			return os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(origMod), 0o644)
		},
	}
	err = runWith(t.Context(), []string{"sync", "-C", root, "-color=never"}, &stdout, &stderr, oscRunner, []string{"GOWORK=" + filepath.Join(root, "go.work")})
	if exitErr, ok := errors.AsType[ExitError](err); !ok || exitErr.Code != 1 {
		t.Fatalf("oscillating sync = %v, want ExitError{Code:1}", err)
	}
	if !strings.Contains(stderr.String(), "oscillation:") || !strings.Contains(stderr.String(), "example.com/osc") {
		t.Fatalf("expected oscillation diff on stderr:\n%s", stderr.String())
	}
}

func TestCLIPlanNoOpJSON(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/a\n\ngo 1.27.0\n")

	var stdout, stderr bytes.Buffer
	err := runWith(t.Context(), []string{"plan", "-C", root, "-format=json"}, &stdout, &stderr, &cliFakeRunner{}, []string{"GOWORK=off"})
	if err != nil {
		t.Fatalf("plan error = %v", err)
	}
	var rep ui.Report
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal plan JSON: %v\n%s", err, stdout.String())
	}
	if rep.Command != "plan" || rep.Applied || len(rep.Plan.Updated) != 0 {
		t.Fatalf("unexpected no-op plan report: %+v", rep)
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
