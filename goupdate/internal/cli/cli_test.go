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

	"go.pact.im/x/goupdate/internal/planner"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/ui"
	"go.pact.im/x/goupdate/internal/workspace"
)

type cliFakeRunner struct {
	onTidy  func(moduleDir string) error
	onSync  func(dir, workFile string) error
	testOut *toolchain.TestOutput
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
	if f.testOut != nil {
		return f.testOut, nil
	}
	return &toolchain.TestOutput{}, nil
}

func TestCLIHelp(t *testing.T) {
	cases := [][]string{
		{"help"},
		{"help", "plan"},
		{"help", "run"},
		{"help", "sync"},
		{"plan", "-h"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if err := Run(t.Context(), args, &stdout, &stderr); err != nil {
				t.Fatalf("Run(%v) error = %v", args, err)
			}
			if !strings.Contains(stdout.String(), "Usage:") {
				t.Fatalf("Run(%v) stdout missing Usage:\n%s", args, stdout.String())
			}
		})
	}
}

func TestCLIUsageAndValidation(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/a\n\ngo 1.27.0\n")

	tests := []struct {
		name      string
		args      []string
		checkWrap func(err error) bool
	}{
		{name: "no args", args: nil},
		{name: "unknown command", args: []string{"bogus"}},
		{
			name: "sync unexpected positional arg",
			args: []string{"sync", "-C", root, "check"},
			checkWrap: func(err error) bool {
				ue, ok := errors.AsType[*UnexpectedArgsError](err)
				return ok && ue.Command == "sync" && len(ue.Args) == 1 && ue.Args[0] == "check"
			},
		},
		{
			name: "sync negative max-rounds",
			args: []string{"sync", "-C", root, "-max-rounds=-1"},
			checkWrap: func(err error) bool {
				fe, ok := errors.AsType[*InvalidFlagError](err)
				return ok && fe.Flag == "-max-rounds"
			},
		},
		{
			name: "sync invalid color",
			args: []string{"sync", "-C", root, "-color=rainbow"},
			checkWrap: func(err error) bool {
				ce, ok := errors.AsType[*ui.InvalidColorModeError](err)
				return ok && ce.Value == "rainbow"
			},
		},
		{
			name: "sync invalid workspace",
			args: []string{"sync", "-C", root, "-workspace=bogus"},
			checkWrap: func(err error) bool {
				se, ok := errors.AsType[*workspace.SpecError](err)
				return ok && se.Code == workspace.SpecInvalidMode
			},
		},
		{
			name: "plan invalid go version",
			args: []string{"plan", "-C", root, "-go=notaversion"},
			checkWrap: func(err error) bool {
				ge, ok := errors.AsType[*planner.InvalidGoVersionError](err)
				return ok && ge.Version == "notaversion"
			},
		},
		{
			name: "run invalid color",
			args: []string{"run", "-C", root, "-color=rainbow"},
			checkWrap: func(err error) bool {
				_, ok := errors.AsType[*ui.InvalidColorModeError](err)
				return ok
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := runWith(t.Context(), tc.args, &stdout, &stderr, &cliFakeRunner{}, []string{"GOWORK=off"})
			exitErr, ok := errors.AsType[ExitError](err)
			if !ok || exitErr.Code != ExitUsage {
				t.Fatalf("runWith(%v) = %v, want ExitError{Code: ExitUsage}", tc.args, err)
			}
			if tc.checkWrap != nil && !tc.checkWrap(err) {
				t.Fatalf("runWith(%v) wrapped unexpected error type: %T (%v)", tc.args, exitErr.Err, err)
			}
		})
	}
}

func TestCLISync(t *testing.T) {
	origMod := "module example.com/a\n\ngo 1.27.0\n"
	setup := func(t *testing.T) (string, []string) {
		t.Helper()
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "go.work"), "go 1.27.0\n\nuse ./a\n")
		writeFile(t, filepath.Join(root, "a", "go.mod"), origMod)
		return root, []string{"GOWORK=" + filepath.Join(root, "go.work")}
	}

	t.Run("clean check exits 0 with JSON", func(t *testing.T) {
		root, env := setup(t)
		var stdout, stderr bytes.Buffer
		if err := runWith(t.Context(), []string{"sync", "-C", root, "-check", "-format=json"}, &stdout, &stderr, &cliFakeRunner{}, env); err != nil {
			t.Fatalf("sync -check error = %v", err)
		}
		var rep ui.SyncReport
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("unmarshal sync JSON: %v", err)
		}
		if !rep.Clean || !rep.Check {
			t.Fatalf("unexpected sync report: %+v", rep)
		}
	})

	t.Run("dirty check exits 1 without modifying disk", func(t *testing.T) {
		root, env := setup(t)
		runner := &cliFakeRunner{
			onTidy: func(moduleDir string) error {
				return os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(origMod+"\n// tidied\n"), 0o644)
			},
		}
		var stdout, stderr bytes.Buffer
		err := runWith(t.Context(), []string{"sync", "-C", root, "-check", "-color=never"}, &stdout, &stderr, runner, env)
		if exitErr, ok := errors.AsType[ExitError](err); !ok || exitErr.Code != ExitFailed {
			t.Fatalf("dirty sync -check = %v, want ExitFailed", err)
		}
		if got, _ := os.ReadFile(filepath.Join(root, "a", "go.mod")); string(got) != origMod {
			t.Fatalf("sync -check mutated real go.mod on disk")
		}
	})

	t.Run("oscillation exits 1 with diff on stderr", func(t *testing.T) {
		root, env := setup(t)
		runner := &cliFakeRunner{
			onSync: func(dir, _ string) error {
				return os.WriteFile(filepath.Join(dir, "a", "go.mod"), []byte(origMod+"require example.com/osc v1.0.0\n"), 0o644)
			},
			onTidy: func(moduleDir string) error {
				return os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(origMod), 0o644)
			},
		}
		var stdout, stderr bytes.Buffer
		err := runWith(t.Context(), []string{"sync", "-C", root, "-color=never"}, &stdout, &stderr, runner, env)
		if exitErr, ok := errors.AsType[ExitError](err); !ok || exitErr.Code != ExitFailed {
			t.Fatalf("oscillating sync = %v, want ExitFailed", err)
		}
		if !strings.Contains(stderr.String(), "oscillation:") || !strings.Contains(stderr.String(), "example.com/osc") {
			t.Fatalf("stderr missing oscillation diff:\n%s", stderr.String())
		}
	})
}

func TestCLIPlanAndRun(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/a\n\ngo 1.27.0\n")

	t.Run("plan no-op JSON", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := runWith(t.Context(), []string{"plan", "-C", root, "-format=json"}, &stdout, &stderr, &cliFakeRunner{}, []string{"GOWORK=off"}); err != nil {
			t.Fatalf("plan error = %v", err)
		}
		var rep ui.Report
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatalf("unmarshal plan JSON: %v", err)
		}
		if rep.Command != ui.CommandPlan || rep.Applied || len(rep.Plan.Updated) != 0 {
			t.Fatalf("unexpected plan report: %+v", rep)
		}
	})

	t.Run("run writes HTML report with passing tests", func(t *testing.T) {
		reportPath := filepath.Join(root, "out", "report.html")
		var stdout, stderr bytes.Buffer
		if err := runWith(t.Context(), []string{"run", "-C", root, "-o", reportPath, "-test=work"}, &stdout, &stderr, &cliFakeRunner{}, []string{"GOWORK=off"}); err != nil {
			t.Fatalf("run error = %v", err)
		}
		htmlData, err := os.ReadFile(reportPath)
		if err != nil || !strings.Contains(string(htmlData), "Tests: passed") {
			t.Fatalf("report.html = (%q, %v), want Tests: passed", htmlData, err)
		}
	})

	t.Run("run with -fail-on-test writes report and exits 1", func(t *testing.T) {
		reportPath := filepath.Join(root, "out", "fail.html")
		outLine := "--- FAIL: TestBoom\n"
		runner := &cliFakeRunner{
			testOut: &toolchain.TestOutput{
				Failed: true,
				Events: []toolchain.TestEvent{{Action: toolchain.TestActionFail, Package: "example.com/a", Output: &outLine}},
			},
		}
		var stdout, stderr bytes.Buffer
		err := runWith(t.Context(), []string{"run", "-C", root, "-o", reportPath, "-test=work", "-fail-on-test"}, &stdout, &stderr, runner, []string{"GOWORK=off"})
		exitErr, ok := errors.AsType[ExitError](err)
		if !ok || exitErr.Code != ExitFailed {
			t.Fatalf("run(-fail-on-test) = %v, want ExitFailed", err)
		}
		if _, ok := errors.AsType[*TestsFailedError](err); !ok {
			t.Fatalf("run(-fail-on-test) wrapped %T, want *TestsFailedError", exitErr.Err)
		}
		htmlData, err := os.ReadFile(reportPath)
		if err != nil || !strings.Contains(string(htmlData), "Tests: failed") {
			t.Fatalf("fail.html = (%q, %v), want Tests: failed", htmlData, err)
		}
	})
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
