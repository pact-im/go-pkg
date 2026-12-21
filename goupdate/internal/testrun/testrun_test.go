package testrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

type stubTestRunner struct {
	gotPatterns []string
	gotShort    bool
	gotRace     bool
	out         *toolchain.TestOutput
	err         error
}

func (s *stubTestRunner) QueryUpgrades(context.Context, string, string, []string) ([]toolchain.ModuleInfo, error) {
	return nil, nil
}

func (s *stubTestRunner) ListModules(context.Context, string, string) ([]toolchain.ModuleInfo, error) {
	return nil, nil
}

func (s *stubTestRunner) ListReachablePackages(context.Context, string, string, []string) ([]toolchain.PackageRef, error) {
	return nil, nil
}

func (s *stubTestRunner) ModTidy(context.Context, string) error          { return nil }
func (s *stubTestRunner) WorkSync(context.Context, string, string) error { return nil }

func (s *stubTestRunner) RunTests(_ context.Context, _, _ string, opts toolchain.TestOptions) (*toolchain.TestOutput, error) {
	s.gotPatterns = slices.Clone(opts.Patterns)
	s.gotShort = opts.Short
	s.gotRace = opts.Race
	return s.out, s.err
}

func TestParseMode(t *testing.T) {
	if m, err := ParseMode(""); err != nil || m != ModeNone {
		t.Fatalf("ParseMode('') = (%q, %v)", m, err)
	}
	if m, err := ParseMode("work"); err != nil || m != ModeWork {
		t.Fatalf("ParseMode(work) = (%q, %v)", m, err)
	}
	if m, err := ParseMode("all"); err != nil || m != ModeAll {
		t.Fatalf("ParseMode(all) = (%q, %v)", m, err)
	}
	if _, err := ParseMode("invalid"); err == nil {
		t.Fatal("expected error for invalid mode")
	}
}

func TestRunSummaryAndPatterns(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.27.0\n\nuse ./a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "go.mod"), []byte("module example.com/a\n\ngo 1.27.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(root, workspace.Spec{Mode: workspace.ModeWork}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// ModeNone returns (nil, nil) without calling runner.
	stub := &stubTestRunner{}
	if rep, err := Run(t.Context(), ws, stub, ModeNone, false, false); err != nil || rep != nil {
		t.Fatalf("Run(none) = (%+v, %v)", rep, err)
	}

	// ModeWork uses Go 1.27 "work" pattern and aggregates pass/fail/skip counts.
	stub.out = &toolchain.TestOutput{
		Failed:    true,
		Stderr:    []byte("build warning\n"),
		DecodeErr: errors.New("unexpected EOF"),
		RawTail:   []byte("garbage"),
		Events: []toolchain.TestEvent{
			{Action: "pass", Package: "example.com/a"},
			{Action: "skip", Package: "example.com/a/empty"},
			{Action: "fail", Package: "example.com/a/broken", Test: "TestX"},
			{Action: "fail", Package: "example.com/a/broken"},
		},
	}

	rep, err := Run(t.Context(), ws, stub, ModeWork, true, true)
	if err != nil {
		t.Fatalf("Run(work) error = %v", err)
	}
	if !slices.Equal(stub.gotPatterns, []string{"work"}) || !stub.gotShort || !stub.gotRace {
		t.Fatalf("runner got patterns=%v short=%v race=%v", stub.gotPatterns, stub.gotShort, stub.gotRace)
	}
	if !rep.Failed || rep.PassedPackages != 1 || rep.SkippedCount != 1 || !slices.Equal(rep.FailedPackages, []string{"example.com/a/broken"}) {
		t.Fatalf("unexpected report summary: %+v", rep)
	}
	if rep.DecodeError != "unexpected EOF" || rep.RawTail != "garbage" || rep.Stderr != "build warning\n" {
		t.Fatalf("unexpected diagnostic fields: %+v", rep)
	}
}
