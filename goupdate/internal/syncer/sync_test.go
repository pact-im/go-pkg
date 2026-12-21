package syncer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

type fakeRunner struct {
	mu        sync.Mutex
	onTidy    func(moduleDir string) error
	onTidyCtx func(ctx context.Context, moduleDir string) error
	onSync    func(dir, workFile string) error
	tidyLog   []string
	syncRuns  int
}

func (f *fakeRunner) QueryUpgrades(context.Context, string, string, []string) ([]toolchain.ModuleInfo, error) {
	return nil, nil
}

func (f *fakeRunner) ListModules(context.Context, string, string) ([]toolchain.ModuleInfo, error) {
	return nil, nil
}

func (f *fakeRunner) ListReachablePackages(context.Context, string, string, []string) ([]toolchain.PackageRef, error) {
	return nil, nil
}

func (f *fakeRunner) ModTidy(ctx context.Context, moduleDir string) error {
	f.mu.Lock()
	f.tidyLog = append(f.tidyLog, filepath.Clean(moduleDir))
	fn := f.onTidy
	ctxFn := f.onTidyCtx
	f.mu.Unlock()
	if ctxFn != nil {
		return ctxFn(ctx, moduleDir)
	}
	if fn != nil {
		return fn(moduleDir)
	}
	return nil
}

func (f *fakeRunner) WorkSync(_ context.Context, dir, workFile string) error {
	f.mu.Lock()
	f.syncRuns++
	fn := f.onSync
	f.mu.Unlock()
	if fn != nil {
		return fn(dir, workFile)
	}
	return nil
}

func (f *fakeRunner) RunTests(context.Context, string, string, toolchain.TestOptions) (*toolchain.TestOutput, error) {
	return nil, nil
}

func TestDiffLines(t *testing.T) {
	tests := []struct {
		name   string
		before string
		after  string
		want   []DiffLine
	}{
		{
			name:   "identical",
			before: "a\nb\n",
			after:  "a\nb\n",
			want:   nil,
		},
		{
			name:   "replace and append",
			before: "line1\nline2\nline3\n",
			after:  "line1\nline2b\nline3\nline4\n",
			want: []DiffLine{
				{Kind: DiffRemoved, Text: "line2"},
				{Kind: DiffAdded, Text: "line2b"},
				{Kind: DiffAdded, Text: "line4"},
			},
		},
		{
			name:   "crlf normalized",
			before: "a\r\nb\r\n",
			after:  "a\r\nc\r\n",
			want: []DiffLine{
				{Kind: DiffRemoved, Text: "b"},
				{Kind: DiffAdded, Text: "c"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := diffLines([]byte(tc.before), []byte(tc.after))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("diffLines = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestComputeOscillationsPure(t *testing.T) {
	tidySnap := &workspace.Snapshot{
		RelDirs: []string{"a", "b"},
		Modules: map[string]workspace.ModuleFiles{
			"a": {GoMod: []byte("module a\n"), HasGoSum: false},
			"b": {GoMod: []byte("module b\n"), HasGoSum: true, GoSum: []byte("h1\n")},
		},
	}
	syncSnap := &workspace.Snapshot{
		RelDirs: []string{"a", "b"},
		Modules: map[string]workspace.ModuleFiles{
			"a": {GoMod: []byte("module a\n"), HasGoSum: false},
			"b": {GoMod: []byte("module b\nrequire x v1.0.0\n"), HasGoSum: true, GoSum: []byte("h1\nh2\n")},
		},
	}
	got := computeOscillations(tidySnap, syncSnap)
	if len(got) != 1 || got[0].RelDir != "b" {
		t.Fatalf("computeOscillations = %+v", got)
	}
	wantMod := []DiffLine{{Kind: DiffAdded, Text: "require x v1.0.0"}}
	wantSum := []DiffLine{{Kind: DiffAdded, Text: "h2"}}
	if !slices.Equal(got[0].GoModDiff, wantMod) || !slices.Equal(got[0].GoSumDiff, wantSum) {
		t.Fatalf("unexpected diffs: %+v", got[0])
	}
}

func setupSyncWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.work"), "go 1.27.0\n\nuse (\n\t./a\n\t./a/sub\n\t./b\n)\n")
	writeFile(t, filepath.Join(root, "a", "go.mod"), "module example.com/a\n\ngo 1.27.0\n")
	writeFile(t, filepath.Join(root, "a", "sub", "go.mod"), "module example.com/a/sub\n\ngo 1.27.0\n\nrequire example.com/a v0.0.0\n\nreplace example.com/a => ../\n")
	writeFile(t, filepath.Join(root, "b", "go.mod"), "module example.com/b\n\ngo 1.27.0\n")

	ws, err := workspace.Load(root, workspace.Spec{Mode: workspace.ModeWork}, nil)
	if err != nil {
		t.Fatalf("workspace.Load: %v", err)
	}
	return ws
}

func TestConverge(t *testing.T) {
	t.Run("incremental and layered", func(t *testing.T) {
		ws := setupSyncWorkspace(t)
		aDir := ws.ByRelDir["a"].AbsDir
		subDir := ws.ByRelDir["a/sub"].AbsDir
		bDir := ws.ByRelDir["b"].AbsDir

		syncCount := 0
		runner := &fakeRunner{
			onSync: func(_, _ string) error {
				syncCount++
				if syncCount == 1 {
					return os.WriteFile(filepath.Join(aDir, "go.mod"), []byte("module example.com/a\n\ngo 1.27.0\n\nrequire example.com/x v1.1.0\n"), 0o644)
				}
				return nil
			},
			onTidy: func(moduleDir string) error {
				if filepath.Clean(moduleDir) == aDir && syncCount == 1 {
					return os.WriteFile(filepath.Join(aDir, "go.sum"), []byte("example.com/x v1.1.0 h1:abc=\n"), 0o644)
				}
				return nil
			},
		}

		res, err := Converge(t.Context(), ws, runner, Options{Concurrency: 1})
		if err != nil {
			t.Fatalf("Converge error = %v", err)
		}
		if res.Rounds != 2 || !slices.Equal(res.ChangedModules, []string{"a"}) {
			t.Fatalf("unexpected Result: %+v", res)
		}
		wantTidy := []string{aDir, bDir, subDir, aDir, subDir}
		if !slices.Equal(runner.tidyLog, wantTidy) {
			t.Fatalf("tidyLog = %v, want %v", runner.tidyLog, wantTidy)
		}
	})

	t.Run("direct period-1 oscillation", func(t *testing.T) {
		ws := setupSyncWorkspace(t)
		subDir := ws.ByRelDir["a/sub"].AbsDir
		tidyContent := "module example.com/a/sub\n\ngo 1.27.0\n\nrequire example.com/a v0.0.0\n\nreplace example.com/a => ../\n"
		syncContent := "module example.com/a/sub\n\ngo 1.27.0\n\nrequire (\n\texample.com/a v0.0.0\n\tgithub.com/stretchr/testify v1.12.1 // indirect\n)\n\nreplace example.com/a => ../\n"

		runner := &fakeRunner{
			onSync: func(_, _ string) error {
				return os.WriteFile(filepath.Join(subDir, "go.mod"), []byte(syncContent), 0o644)
			},
			onTidy: func(moduleDir string) error {
				if filepath.Clean(moduleDir) == subDir {
					return os.WriteFile(filepath.Join(subDir, "go.mod"), []byte(tidyContent), 0o644)
				}
				return nil
			},
		}

		_, err := Converge(t.Context(), ws, runner, Options{Concurrency: 1})
		osc, ok := errors.AsType[*OscillationError](err)
		if !ok || osc.CycleRounds != 1 || osc.Round != 1 || len(osc.Modules) != 1 || osc.Modules[0].RelDir != "a/sub" {
			t.Fatalf("unexpected oscillation error: %+v", err)
		}
		wantLine := DiffLine{Kind: DiffAdded, Text: "\tgithub.com/stretchr/testify v1.12.1 // indirect"}
		if !slices.Contains(osc.Modules[0].GoModDiff, wantLine) {
			t.Fatalf("oscillation diff missing expected line: %+v", osc.Modules[0].GoModDiff)
		}
	})

	t.Run("period-2 oscillation when sync returns directly to tidied state", func(t *testing.T) {
		ws := setupSyncWorkspace(t)
		bDir := ws.ByRelDir["b"].AbsDir
		state0 := "module example.com/b\n\ngo 1.27.0\n"
		state1 := "module example.com/b\n\ngo 1.27.0\n\nrequire example.com/x v1.0.0\n"

		round := 0
		runner := &fakeRunner{
			onSync: func(_, _ string) error {
				round++
				if round == 1 {
					return os.WriteFile(filepath.Join(bDir, "go.mod"), []byte(state1), 0o644)
				}
				return os.WriteFile(filepath.Join(bDir, "go.mod"), []byte(state0), 0o644)
			},
		}

		_, err := Converge(t.Context(), ws, runner, Options{Concurrency: 1})
		osc, ok := errors.AsType[*OscillationError](err)
		if !ok || osc.CycleRounds != 2 || len(osc.Modules) != 1 || osc.Modules[0].RelDir != "b" {
			t.Fatalf("unexpected period-2 oscillation: %+v", err)
		}
	})

	t.Run("single module skips work sync", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "go.mod"), "module example.com/solo\n\ngo 1.27.0\n")
		ws, err := workspace.Load(root, workspace.Spec{Mode: workspace.ModeAuto}, []string{"GOWORK=off"})
		if err != nil {
			t.Fatal(err)
		}
		runner := &fakeRunner{}
		res, err := Converge(t.Context(), ws, runner, Options{Concurrency: 1})
		if err != nil || res.Rounds != 1 || res.TidiedModules != 1 || runner.syncRuns != 0 {
			t.Fatalf("single-module Converge = (%+v, %v), syncRuns=%d", res, err, runner.syncRuns)
		}
	})

	t.Run("no convergence error after MaxRounds", func(t *testing.T) {
		ws := setupSyncWorkspace(t)
		bDir := ws.ByRelDir["b"].AbsDir
		step := 0
		runner := &fakeRunner{
			onSync: func(_, _ string) error {
				step++
				content := "module example.com/b\n\ngo 1.27.0\n// step " + string(rune('0'+step)) + "\n"
				return os.WriteFile(filepath.Join(bDir, "go.mod"), []byte(content), 0o644)
			},
		}
		_, err := Converge(t.Context(), ws, runner, Options{MaxRounds: 2, Concurrency: 1})
		nc, ok := errors.AsType[*NoConvergenceError](err)
		if !ok || nc.MaxRounds != 2 || !slices.Equal(nc.ChangedModules, []string{"b"}) {
			t.Fatalf("unexpected NoConvergenceError: %+v", err)
		}
	})
}

func TestTidySubsetRootCauseErrorPrecedence(t *testing.T) {
	ws := setupSyncWorkspace(t)
	aDir := ws.ByRelDir["a"].AbsDir
	bDir := ws.ByRelDir["b"].AbsDir

	sentinel := errors.New("real go mod tidy failure")
	aEntered := make(chan struct{})
	runner := &fakeRunner{
		onTidyCtx: func(ctx context.Context, moduleDir string) error {
			switch filepath.Clean(moduleDir) {
			case aDir:
				close(aEntered)
				<-ctx.Done()
				return ctx.Err()
			case bDir:
				<-aEntered
				return sentinel
			}
			return nil
		},
	}

	_, err := tidySubset(t.Context(), ws, map[string]bool{"a": true, "b": true}, runner, 2)
	if !errors.Is(err, sentinel) {
		t.Fatalf("tidySubset error = %v, want %v", err, sentinel)
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}
