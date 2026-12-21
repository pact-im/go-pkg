package testrun

import (
	"context"
	"errors"
	"slices"
	"testing"

	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

type stubTestRunner struct {
	calls []struct {
		dir      string
		workFile string
		opts     toolchain.TestOptions
	}
	outputs []*toolchain.TestOutput
	err     error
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

func (s *stubTestRunner) RunTests(_ context.Context, dir, workFile string, opts toolchain.TestOptions) (*toolchain.TestOutput, error) {
	idx := len(s.calls)
	s.calls = append(s.calls, struct {
		dir      string
		workFile string
		opts     toolchain.TestOptions
	}{dir: dir, workFile: workFile, opts: opts})
	if s.err != nil {
		return nil, s.err
	}
	if idx < len(s.outputs) {
		return s.outputs[idx], nil
	}
	return &toolchain.TestOutput{}, nil
}

func TestParseMode(t *testing.T) {
	tests := []struct {
		raw     string
		want    Mode
		wantErr bool
	}{
		{raw: "", want: ModeNone},
		{raw: "none", want: ModeNone},
		{raw: "work", want: ModeWork},
		{raw: "all", want: ModeAll},
		{raw: "invalid", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseMode(tc.raw)
			if tc.wantErr {
				im, ok := errors.AsType[*InvalidModeError](err)
				if !ok || im.Value != tc.raw {
					t.Fatalf("ParseMode(%q) err = %v, want *InvalidModeError{Value:%q}", tc.raw, err, tc.raw)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("ParseMode(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
			}
		})
	}
}

func TestBuildTestTargetsPure(t *testing.T) {
	tests := []struct {
		name string
		ws   *workspace.Workspace
		mode Mode
		want []testTarget
	}{
		{
			name: "go.work mode work",
			ws:   &workspace.Workspace{Root: "/repo", WorkFile: "/repo/go.work"},
			mode: ModeWork,
			want: []testTarget{{dir: "/repo", workFile: "/repo/go.work", patterns: []string{"work"}}},
		},
		{
			name: "go.work mode all",
			ws:   &workspace.Workspace{Root: "/repo", WorkFile: "/repo/go.work"},
			mode: ModeAll,
			want: []testTarget{{dir: "/repo", workFile: "/repo/go.work", patterns: []string{"all"}}},
		},
		{
			name: "multi-module walk mode work",
			ws: &workspace.Workspace{
				Root: "/repo",
				Modules: []*workspace.Module{
					{RelDir: "a", AbsDir: "/repo/a"},
					{RelDir: "b", AbsDir: "/repo/b"},
				},
			},
			mode: ModeWork,
			want: []testTarget{
				{dir: "/repo/a", patterns: []string{"./..."}},
				{dir: "/repo/b", patterns: []string{"./..."}},
			},
		},
		{
			name: "empty modules fallback",
			ws:   &workspace.Workspace{Root: "/repo"},
			mode: ModeAll,
			want: []testTarget{{dir: "/repo", patterns: []string{"all"}}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := buildTestTargets(tc.ws, tc.mode)
			if len(got) != len(tc.want) {
				t.Fatalf("len(targets) = %d, want %d (%+v)", len(got), len(tc.want), got)
			}
			for i := range got {
				if got[i].dir != tc.want[i].dir || got[i].workFile != tc.want[i].workFile || !slices.Equal(got[i].patterns, tc.want[i].patterns) {
					t.Fatalf("target[%d] = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestRun(t *testing.T) {
	t.Run("ModeNone is no-op", func(t *testing.T) {
		ws := &workspace.Workspace{Root: "/repo", WorkFile: "/repo/go.work"}
		stub := &stubTestRunner{}
		rep, err := Run(t.Context(), ws, stub, ModeNone, false, false)
		if err != nil || rep != nil || len(stub.calls) != 0 {
			t.Fatalf("Run(none) = (%+v, %v), calls=%d", rep, err, len(stub.calls))
		}
	})

	t.Run("aggregates multi-module results and diagnostics", func(t *testing.T) {
		ws := &workspace.Workspace{
			Root: "/repo",
			Modules: []*workspace.Module{
				{RelDir: "a", AbsDir: "/repo/a"},
				{RelDir: "b", AbsDir: "/repo/b"},
			},
		}
		stub := &stubTestRunner{
			outputs: []*toolchain.TestOutput{
				{
					Stderr: []byte("warn a"),
					Events: []toolchain.TestEvent{
						{Action: toolchain.TestActionPass, Package: "example.com/a"},
						{Action: toolchain.TestActionSkip, Package: "example.com/a/empty"},
					},
				},
				{
					Failed:    true,
					Stderr:    []byte("warn b"),
					DecodeErr: errors.New("unexpected EOF"),
					RawTail:   []byte("garbage"),
					Events: []toolchain.TestEvent{
						{Action: toolchain.TestActionFail, Package: "example.com/b", Test: "TestX"},
						{Action: toolchain.TestActionFail, Package: "example.com/b"},
					},
				},
			},
		}

		rep, err := Run(t.Context(), ws, stub, ModeWork, true, true)
		if err != nil {
			t.Fatalf("Run error = %v", err)
		}
		if len(stub.calls) != 2 || !stub.calls[0].opts.Short || !stub.calls[0].opts.Race {
			t.Fatalf("unexpected runner calls: %+v", stub.calls)
		}
		if !rep.Failed || rep.PassedPackages != 1 || rep.SkippedCount != 1 || !slices.Equal(rep.FailedPackages, []string{"example.com/b"}) {
			t.Fatalf("unexpected report summary: %+v", rep)
		}
		if rep.DecodeError != "unexpected EOF" || rep.RawTail != "garbage" || rep.Stderr != "warn a\nwarn b" {
			t.Fatalf("unexpected diagnostics: %+v", rep)
		}
	})
}
